package agentprefs

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/platform/platformtest"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/proto"
)

// fakeOwner is the BotMux Owner Union ID as the display settings see it: it records each call in order.
type fakeOwner struct {
	mu      sync.Mutex
	id      proto.BotmuxOwnerUnionID
	readErr error
	calls   []string // "read", "save <id>", "sync"
}

func (o *fakeOwner) Read(context.Context) (proto.BotmuxOwnerUnionID, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.calls = append(o.calls, "read")
	return o.id, o.readErr
}

func (o *fakeOwner) Save(_ context.Context, id proto.BotmuxOwnerUnionID) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.calls = append(o.calls, "save "+string(id))
	o.id = id
	return nil
}

func (o *fakeOwner) SyncToNodes(context.Context) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.calls = append(o.calls, "sync")
}

// took is the calls so far, and forgets them.
func (o *fakeOwner) took() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	out := o.calls
	o.calls = nil
	return out
}

// fakeHost is a Host on platformtest's fake base, with a fleet switch of its own; it counts the Live Activity's tells.
type fakeHost struct {
	*platformtest.FakeBase
	fleet bool
	owner *fakeOwner

	mu        sync.Mutex
	lives     int
	refreshes int
}

func (h *fakeHost) FleetOn() bool      { return h.fleet }
func (h *fakeHost) BotmuxOwner() Owner { return h.owner }
func (h *fakeHost) UnreadChanged(list bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if list {
		h.refreshes++
	} else {
		h.lives++
	}
}

func (h *fakeHost) livesTold() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.lives
}

// ifUnsetStore is a MemStore that also answers the atomic write only_if_unset needs; fail fails that write.
type ifUnsetStore struct {
	*platformtest.MemStore
	fail error
}

func (st *ifUnsetStore) PutSettingIfUnset(ctx context.Context, key string, v any) error {
	if st.fail != nil {
		return st.fail
	}
	if _, ok := st.Raw(key); ok {
		return nil
	}
	return st.PutSetting(ctx, key, v)
}

// newPrefs is a component on a fake host whose store is st (nil: no database), its routes served.
func newPrefs(t *testing.T, st interface{ Raw(string) ([]byte, bool) }) (*Component, *fakeHost) {
	t.Helper()
	h := &fakeHost{FakeBase: platformtest.NewBase(t), owner: &fakeOwner{}}
	switch st := st.(type) {
	case nil:
		h.SetStore(nil)
	case *platformtest.MemStore:
		h.SetStore(st)
	case *ifUnsetStore:
		h.SetStore(st)
	default:
		t.Fatalf("newPrefs: unexpected store %T", st)
	}
	c := New(h)
	c.Routes()
	return c, h
}

const displayPath = "/api/v1/agents/display-settings"

// call serves method on the display settings' route as a device of role ("full" or "answer") would send it.
func call(t *testing.T, h *fakeHost, method, body, role string) (int, assistantwire.AgentsDisplay, string) {
	t.Helper()
	fn := h.Route(method + " " + displayPath)
	if fn == nil {
		t.Fatalf("no %s route", method)
	}
	r := httptest.NewRequest(method, displayPath, strings.NewReader(body))
	r.Header.Set(assistantwire.RoleHeader, role)
	w := httptest.NewRecorder()
	fn(w, r)
	var got assistantwire.AgentsDisplay
	_ = json.Unmarshal(w.Body.Bytes(), &got)
	return w.Code, got, w.Body.String()
}

// raw is what st holds under key, as JSON text ("" when nothing was written).
func raw(st interface{ Raw(string) ([]byte, bool) }, key string) string {
	b, _ := st.Raw(key)
	return string(b)
}

func TestDisplaySettingsRoutesAreServed(t *testing.T) {
	_, h := newPrefs(t, &platformtest.MemStore{})
	want := []string{
		"POST /api/v1/sessions/{mid}/{sid}/unread-promote",
		"POST /api/v1/sessions/{mid}/{sid}/unread-delivery",
		"GET " + displayPath, "PUT " + displayPath,
	}
	if got := h.Patterns(); !reflect.DeepEqual(got, want) {
		t.Fatalf("patterns %v, want %v", got, want)
	}
}

// Without a database both routes answer 503, and nothing is asked of the BotMux Owner Union ID or the Live Activity.
func TestAgentsDisplayUnavailable(t *testing.T) {
	_, h := newPrefs(t, nil)
	for _, method := range []string{"GET", "PUT"} {
		if code, _, body := call(t, h, method, `{"show_botmux":false}`, "full"); code != http.StatusServiceUnavailable ||
			!strings.Contains(body, "Agents display settings need a database") {
			t.Fatalf("%s: %d %s", method, code, body)
		}
	}
	if got := h.owner.took(); got != nil {
		t.Fatalf("owner calls %v", got)
	}
	if h.livesTold() != 0 {
		t.Fatal("the Live Activity was told")
	}
}

// The externally visible contract: the default answer, a full device's write and the answer after it, whole.
func TestAgentsDisplayRouteContract(t *testing.T) {
	st := &platformtest.MemStore{}
	_, h := newPrefs(t, st)
	code, _, body := call(t, h, "GET", "", "answer")
	if code != 200 {
		t.Fatalf("authenticated display read = %d, want 200: %s", code, body)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"show_botmux": true, "configured": false, "use_herdr_tab_name": false,
		"sort_by_activity": false, "show_filter": false, "keep_seen_unread": false, "botmux_owner_union_id": "",
		"grouping": "", "sort": "", "row_style": "", "hide_agent_introduced_unread": false, "hide_background_unread": false,
		"hide_routine_task_unread": false, "unread_quiet_origins": []any{}, "unread_quiet_prefixes": []any{}, "unread_settle_hours": float64(0)}
	if !reflect.DeepEqual(out, want) {
		t.Fatalf("unset = %v, want %v", out, want)
	}
	if code, _, body = call(t, h, "PUT", `{"show_botmux":false}`, "full"); code != 200 {
		t.Fatalf("full display write = %d: %s", code, body)
	}
	if got := raw(st, agentsShowBotmuxKey); got != "false" {
		t.Fatalf("stored %q", got)
	}
	_, _, body = call(t, h, "GET", "", "answer")
	_ = json.Unmarshal([]byte(body), &out)
	want["show_botmux"], want["configured"] = false, true
	if !reflect.DeepEqual(out, want) {
		t.Fatalf("saved = %v, want %v", out, want)
	}
}

// Only a full device may write; a body that does not send exactly one setting (only_if_unset only with show_botmux),
// or sends a word the list does not know, is a 400 and writes nothing.
func TestDisplaySettingsRefusals(t *testing.T) {
	st := &ifUnsetStore{MemStore: &platformtest.MemStore{}}
	_, h := newPrefs(t, st)
	for _, body := range []string{`{"show_botmux":false}`, `{"keep_seen_unread":true}`, `{"botmux_owner_union_id":"on_a"}`} {
		if code, _, got := call(t, h, "PUT", body, "answer"); code != http.StatusForbidden ||
			!strings.Contains(got, "only full access may change Agents display settings") {
			t.Fatalf("answer-only %s: %d %s", body, code, got)
		}
	}
	const one = "send one of show_botmux, use_herdr_tab_name, sort_by_activity, show_filter, keep_seen_unread, " +
		"hide_agent_introduced_unread, hide_background_unread, hide_routine_task_unread, unread_quiet_origins, unread_quiet_prefixes, unread_settle_hours, botmux_owner_union_id, grouping, sort or row_style, with only_if_unset allowed " +
		"for show_botmux"
	for _, body := range []string{`{}`, `{"show_botmux":null}`, `{"show_botmux":true,"show_filter":true}`,
		`{"grouping":"repo","sort":"updated"}`, `{"keep_seen_unread":true,"only_if_unset":true}`,
		`{"only_if_unset":true}`} {
		if code, _, got := call(t, h, "PUT", body, "full"); code != http.StatusBadRequest || !strings.Contains(got, one) {
			t.Fatalf("%s: %d %s", body, code, got)
		}
	}
	for _, body := range []string{`nope`, `{"show_botmux":"false"}`} {
		if code, _, got := call(t, h, "PUT", body, "full"); code != http.StatusBadRequest {
			t.Fatalf("%s: %d %s", body, code, got)
		}
	}
	for _, body := range []string{`{"grouping":"kanban"}`, `{"sort":"random"}`, `{"row_style":"mosaic"}`,
		`{"botmux_owner_union_id":"ou_abc"}`} {
		if code, _, got := call(t, h, "PUT", body, "full"); code != http.StatusBadRequest {
			t.Fatalf("%s: %d %s", body, code, got)
		}
	}
	if got := st.RawPrefix(""); len(got) != 0 {
		t.Fatalf("a refused write was saved: %v", got)
	}
	if got := h.owner.took(); got != nil {
		t.Fatalf("a refused write reached the owner: %v", got)
	}
}

// Each setting is saved under its own key and read back; a sort is saved with the older switch it implies, the sort
// first, and the switch alone saves the sort it stands for.
func TestDisplaySettingsAreSavedUnderTheirKeys(t *testing.T) {
	st := &ifUnsetStore{MemStore: &platformtest.MemStore{}}
	_, h := newPrefs(t, st)
	for _, tc := range []struct {
		body  string
		saved map[string]string
	}{
		{`{"use_herdr_tab_name":true}`, map[string]string{agentsUseHerdrTabNameKey: "true"}},
		{`{"show_filter":true}`, map[string]string{agentsShowFilterKey: "true"}},
		{`{"keep_seen_unread":true}`, map[string]string{agentsKeepSeenUnreadKey: "true"}},
		{`{"grouping":"space"}`, map[string]string{agentsGroupingKey: `"space"`}},
		{`{"row_style":"cards"}`, map[string]string{agentsRowStyleKey: `"cards"`}},
		{`{"sort":"updated"}`, map[string]string{agentsSortKey: `"updated"`, agentsSortByActivityKey: "true"}},
		{`{"sort_by_activity":false}`, map[string]string{agentsSortKey: `"priority"`, agentsSortByActivityKey: "false"}},
		{`{"show_botmux":false}`, map[string]string{agentsShowBotmuxKey: "false"}},
	} {
		if code, _, body := call(t, h, "PUT", tc.body, "full"); code != 200 {
			t.Fatalf("%s: %d %s", tc.body, code, body)
		}
		for key, want := range tc.saved {
			if got := raw(st, key); got != want {
				t.Fatalf("%s: %s = %q, want %q", tc.body, key, got, want)
			}
		}
	}
	code, got, body := call(t, h, "GET", "", "answer")
	want := assistantwire.AgentsDisplay{ShowBotmux: false, Configured: true, UseHerdrTabName: true, ShowFilter: true,
		KeepSeenUnread: true, Grouping: "space", Sort: "priority", RowStyle: "cards",
		UnreadQuietOrigins: []string{}, UnreadQuietPrefixes: []string{}}
	if code != 200 || !reflect.DeepEqual(got, want) {
		t.Fatalf("read back: %d %+v (%s), want %+v", code, got, body, want)
	}
	if h.livesTold() != 0 {
		t.Fatal("only the quiet mode tells the Live Activity")
	}
}

// only_if_unset saves show_botmux only when nothing was saved (the Web's one-time migration), and needs the store's
// atomic write: without it, or when it fails, the answer is 503 and nothing changes.
func TestDisplaySettingsShowBotmuxMigration(t *testing.T) {
	plain := &platformtest.MemStore{}
	_, h := newPrefs(t, plain)
	if code, _, body := call(t, h, "PUT", `{"show_botmux":false,"only_if_unset":true}`, "full"); code != 503 ||
		!strings.Contains(body, "atomic settings migration unavailable") {
		t.Fatalf("no atomic write: %d %s", code, body)
	}
	st := &ifUnsetStore{MemStore: &platformtest.MemStore{}, fail: errors.New("offline")}
	_, h = newPrefs(t, st)
	if code, _, body := call(t, h, "PUT", `{"show_botmux":false,"only_if_unset":true}`, "full"); code != 503 ||
		!strings.Contains(body, "offline") {
		t.Fatalf("failed write: %d %s", code, body)
	}
	if code, got, _ := call(t, h, "GET", "", "full"); code != 200 || got.Configured || !got.ShowBotmux {
		t.Fatalf("failed save persisted: %d %+v", code, got)
	}
	st.fail = nil
	if code, got, _ := call(t, h, "PUT", `{"show_botmux":false,"only_if_unset":true}`, "full"); code != 200 || got.ShowBotmux || !got.Configured {
		t.Fatalf("migration: %d %+v", code, got)
	}
	if code, got, _ := call(t, h, "PUT", `{"show_botmux":true}`, "full"); code != 200 || !got.ShowBotmux {
		t.Fatalf("explicit: %d %+v", code, got)
	}
	if code, got, _ := call(t, h, "PUT", `{"show_botmux":false,"only_if_unset":true}`, "full"); code != 200 || !got.ShowBotmux {
		t.Fatalf("explicit lost: %d %+v", code, got)
	}
	if got := raw(st, agentsShowBotmuxKey); got != "true" {
		t.Fatalf("stored %q", got)
	}
}

// manager.json's sort_by_activity and show_filter are the initial values until a choice is saved; a configured
// sort_by_activity stands for a sort, a saved one wins.
func TestDisplaySettingsFollowManagerJSONUntilSaved(t *testing.T) {
	on := true
	st := &platformtest.MemStore{}
	c, h := newPrefs(t, st)
	h.SetHello(assistantwire.Hello{Agents: assistantwire.AgentsConfig{SortByActivity: &on, ShowFilter: &on}})
	got, err := c.ReadDisplay(context.Background())
	want := assistantwire.AgentsDisplay{ShowBotmux: true, SortByActivity: true, ShowFilter: true, Sort: "updated",
		UnreadQuietOrigins: []string{}, UnreadQuietPrefixes: []string{}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("configured: %+v %v, want %+v", got, err, want)
	}
	if code, got, _ := call(t, h, "PUT", `{"sort_by_activity":false}`, "full"); code != 200 || got.SortByActivity ||
		got.Sort != "priority" || !got.ShowFilter {
		t.Fatalf("explicit off lost to the config: %d %+v", code, got)
	}
}

// A saved word this version does not know reads as unset, and a saved sort decides the switch.
func TestDisplaySettingsReadUnknownWordsAsUnset(t *testing.T) {
	st := &platformtest.MemStore{}
	c, _ := newPrefs(t, st)
	st.SetRaw(agentsGroupingKey, []byte(`"kanban"`))
	st.SetRaw(agentsSortKey, []byte(`"random"`))
	st.SetRaw(agentsRowStyleKey, []byte(`"mosaic"`))
	st.SetRaw(agentsSortByActivityKey, []byte(`true`))
	got, err := c.ReadDisplay(context.Background())
	want := assistantwire.AgentsDisplay{ShowBotmux: true, SortByActivity: true, Sort: "updated",
		UnreadQuietOrigins: []string{}, UnreadQuietPrefixes: []string{}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("unknown words: %+v %v, want %+v", got, err, want)
	}
	st.SetRaw(agentsSortKey, []byte(`"structural"`))
	if got, err := c.ReadDisplay(context.Background()); err != nil || got.Sort != "structural" || got.SortByActivity {
		t.Fatalf("a saved sort decides the switch: %+v %v", got, err)
	}
}

// What an earlier version saved is read back: the keys are written out as users' stores already hold them, not taken
// from the constants, so a key whose text changed, and with it every saved choice, fails here.
func TestDisplaySettingsReadWhatEarlierVersionsSaved(t *testing.T) {
	st := &platformtest.MemStore{}
	c, _ := newPrefs(t, st)
	for key, v := range map[string]string{
		"agents.show_botmux": `false`, "agents.use_herdr_tab_name": `true`, "agents.sort_by_activity": `true`,
		"agents.show_filter": `true`, "agents.keep_seen_unread": `true`, "agents.hide_agent_introduced_unread": `true`,
		"agents.grouping": `"space"`, "agents.row_style": `"cards"`,
	} {
		st.SetRaw(key, []byte(v))
	}
	got, err := c.ReadDisplay(context.Background())
	want := assistantwire.AgentsDisplay{ShowBotmux: false, Configured: true, UseHerdrTabName: true, SortByActivity: true,
		ShowFilter: true, KeepSeenUnread: true, HideAgentIntroducedUnread: true, Grouping: "space", Sort: "updated",
		RowStyle: "cards", UnreadQuietOrigins: []string{}, UnreadQuietPrefixes: []string{}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("saved choices: %+v %v, want %+v", got, err, want)
	}
	st.SetRaw("agents.sort", []byte(`"structural"`))
	want.Sort, want.SortByActivity = "structural", false
	if got, err := c.ReadDisplay(context.Background()); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("saved sort: %+v %v, want %+v", got, err, want)
	}
}

// The BotMux Owner Union ID is read with the settings, saved trimmed and handed to the computers after it was saved;
// a refused id reaches none of it, and a read that fails fails the answer.
func TestDisplaySettingsKeepTheBotmuxOwner(t *testing.T) {
	st := &platformtest.MemStore{}
	_, h := newPrefs(t, st)
	if code, got, _ := call(t, h, "PUT", `{"botmux_owner_union_id":"  on_abc123  "}`, "full"); code != 200 || got.BotmuxOwnerUnionID != "on_abc123" {
		t.Fatalf("save: %d %+v", code, got)
	}
	if got, want := h.owner.took(), []string{"save on_abc123", "sync", "read"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("owner calls %v, want %v", got, want)
	}
	if code, _, _ := call(t, h, "PUT", `{"botmux_owner_union_id":"on_a b"}`, "full"); code != 400 {
		t.Fatalf("refused id: %d", code)
	}
	if code, _, _ := call(t, h, "PUT", `{"show_botmux":true}`, "full"); code != 200 {
		t.Fatalf("another setting: %d", code)
	}
	if got, want := h.owner.took(), []string{"read"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("owner calls %v, want %v", got, want)
	}
	h.owner.readErr = errors.New("owner unreadable")
	if code, _, body := call(t, h, "GET", "", "full"); code != 503 || !strings.Contains(body, "owner unreadable") {
		t.Fatalf("unreadable owner: %d %s", code, body)
	}
}

// The quiet mode for Agent-introduced Unread is saved, cached by the write, and tells the Live Activity once per
// change; a read refreshes the cache from the store.
func TestDisplaySettingsQuietModeForAgentIntroducedUnread(t *testing.T) {
	st := &platformtest.MemStore{}
	c, h := newPrefs(t, st)
	if code, got, _ := call(t, h, "GET", "", "answer"); code != 200 || got.HideAgentIntroducedUnread || c.hideAgentIntro.Load()&3 != 1 {
		t.Fatalf("default: %d %+v cache %d", code, got, c.hideAgentIntro.Load()&3)
	}
	for i, on := range []bool{true, false} {
		body := `{"hide_agent_introduced_unread":false}`
		if on {
			body = `{"hide_agent_introduced_unread":true}`
		}
		if code, got, _ := call(t, h, "PUT", body, "full"); code != 200 || got.HideAgentIntroducedUnread != on ||
			c.HideAgentIntroducedUnread(context.Background()) != on {
			t.Fatalf("PUT %v: %d %+v", on, code, got)
		}
		if h.livesTold() != i+1 {
			t.Fatalf("PUT %v: the Live Activity was told %d times", on, h.livesTold())
		}
	}
	st.SetRaw(agentsHideAgentIntroducedUnreadKey, []byte(`true`))
	if got, err := c.ReadDisplay(context.Background()); err != nil || !got.HideAgentIntroducedUnread || !c.HideAgentIntroducedUnread(context.Background()) {
		t.Fatalf("a read refreshes the cache: %+v %v", got, err)
	}
}

// The cache: a component without a store answers off and caches nothing (a nil store must not poison it); one with
// a store reads it once and then answers from the cache; on a manager that is not the default one with no store, the
// default manager's answer counts, and is read again after hideAgentIntroSharedTTL.
func TestHideAgentIntroducedUnreadCache(t *testing.T) {
	ctx := context.Background()
	bare, _ := newPrefs(t, nil)
	if bare.HideAgentIntroducedUnread(ctx) || bare.hideAgentIntro.Load()&3 != 0 {
		t.Fatal("nil store poisoned cache")
	}

	st := &platformtest.MemStore{}
	c, _ := newPrefs(t, st)
	st.SetRaw(agentsHideAgentIntroducedUnreadKey, []byte(`true`))
	if !c.HideAgentIntroducedUnread(ctx) || c.hideAgentIntro.Load()&3 != 2 {
		t.Fatal("the store's choice")
	}
	st.SetRaw(agentsHideAgentIntroducedUnreadKey, []byte(`false`))
	if !c.HideAgentIntroducedUnread(ctx) {
		t.Fatal("a cached answer is read again")
	}
	c.setHideAgentIntroducedUnreadCached(false)
	if c.HideAgentIntroducedUnread(ctx) {
		t.Fatal("the cache was not set")
	}

	shared, h := newPrefs(t, nil)
	h.fleet = true
	var asked []string
	answer := map[string]any{"hide_agent_introduced_unread": true}
	h.HandleAppCalls(func(_ context.Context, app, method string, _ any) (any, error) {
		asked = append(asked, app+" "+method)
		return answer, nil
	})
	if !shared.HideAgentIntroducedUnread(ctx) || !shared.HideAgentIntroducedUnread(ctx) {
		t.Fatal("the default manager's choice")
	}
	ask := assistantwire.AppSettings + " " + assistantwire.AgentsDisplayGet
	if want := []string{ask}; !reflect.DeepEqual(asked, want) {
		t.Fatalf("asked %v, want %v", asked, want)
	}
	shared.hideAgentIntroAt.Store(time.Now().Add(-hideAgentIntroSharedTTL - time.Second).UnixNano())
	answer = map[string]any{"hide_agent_introduced_unread": false}
	if shared.HideAgentIntroducedUnread(ctx) {
		t.Fatal("an expired answer was kept")
	}
	if want := []string{ask, ask}; !reflect.DeepEqual(asked, want) {
		t.Fatalf("asked %v, want %v", asked, want)
	}
	shared.hideAgentIntroAt.Store(time.Now().Add(-hideAgentIntroSharedTTL - time.Second).UnixNano())
	answer = map[string]any{}
	if shared.HideAgentIntroducedUnread(ctx) {
		t.Fatal("no answer and no store keep the cache")
	}
}

// The herdr tab names: this manager's store, unless the assistant runs a fleet and the default manager answers a
// choice within the call's time.
func TestUseHerdrTabName(t *testing.T) {
	ctx := context.Background()
	bare, _ := newPrefs(t, nil)
	if bare.UseHerdrTabName(ctx) {
		t.Fatal("no store, no fleet: off")
	}
	st := &platformtest.MemStore{}
	c, h := newPrefs(t, st)
	if c.UseHerdrTabName(ctx) {
		t.Fatal("opt-in")
	}
	st.SetRaw(agentsUseHerdrTabNameKey, []byte(`true`))
	if !c.UseHerdrTabName(ctx) {
		t.Fatal("the store's choice")
	}
	h.fleet = true
	var deadlines []bool
	answer := map[string]any{"use_herdr_tab_name": false}
	var fail error
	h.HandleAppCalls(func(ctx context.Context, app, method string, _ any) (any, error) {
		if app != assistantwire.AppSettings || method != assistantwire.AgentsDisplayGet {
			t.Errorf("app call %s %s", app, method)
		}
		d, ok := ctx.Deadline()
		deadlines = append(deadlines, ok && time.Until(d) <= 2*time.Second)
		return answer, fail
	})
	if c.UseHerdrTabName(ctx) {
		t.Fatal("the default manager's choice wins")
	}
	st.SetRaw(agentsUseHerdrTabNameKey, []byte(`false`))
	answer = map[string]any{"use_herdr_tab_name": true}
	if !c.UseHerdrTabName(ctx) {
		t.Fatal("the default manager's choice wins over the store's off")
	}
	st.SetRaw(agentsUseHerdrTabNameKey, []byte(`true`))
	answer = map[string]any{}
	if !c.UseHerdrTabName(ctx) {
		t.Fatal("no shared choice: the store's")
	}
	fail = errors.New("the default manager is away")
	if !c.UseHerdrTabName(ctx) {
		t.Fatal("unreadable shared choice: the store's")
	}
	if want := []bool{true, true, true, true}; !reflect.DeepEqual(deadlines, want) {
		t.Fatalf("each call within 2 s: %v", deadlines)
	}
}

func TestSelectiveUnreadDoesNotWriteBroadPreference(t *testing.T) {
	st := &platformtest.MemStore{}
	c, h := newPrefs(t, st)
	for _, bad := range []string{`{"hide_background_unread":null}`, `{"hide_background_unread":"true"}`,
		`{"hide_background_unread":true,"hide_agent_introduced_unread":true}`} {
		if code, _, _ := call(t, h, "PUT", bad, "full"); code != 400 {
			t.Fatalf("invalid write %s: %d", bad, code)
		}
	}
	if code, _, _ := call(t, h, "PUT", `{"hide_background_unread":true}`, "answer"); code != 403 {
		t.Fatal(code)
	}
	for _, broad := range []string{"", "false", "true"} {
		if broad != "" {
			st.SetRaw(agentsHideAgentIntroducedUnreadKey, []byte(broad))
		}
		for _, value := range []string{"true", "false"} {
			if code, _, _ := call(t, h, "PUT", `{"hide_background_unread":`+value+`}`, "full"); code != 200 {
				t.Fatal(code)
			}
			code, got, _ := call(t, h, "GET", "", "full")
			if code != 200 || got.HideBackgroundUnread != (value == "true") || c.HideBackgroundUnread() != got.HideBackgroundUnread || got.HideAgentIntroducedUnread != (broad == "true") ||
				raw(st, agentsHideAgentIntroducedUnreadKey) != broad || h.livesTold() != 0 {
				t.Fatalf("broad=%q value=%s: %+v", broad, value, got)
			}
		}
	}
}

func TestBackgroundUnreadStartupAndRefresh(t *testing.T) {
	st := &platformtest.MemStore{}
	st.SetRaw(agentsHideBackgroundUnreadKey, []byte("true"))
	c, h := newPrefs(t, st)
	c.LoadBackgroundUnread(context.Background())
	if !c.HideBackgroundUnread() {
		t.Fatal("saved preference missing on startup")
	}
	for _, value := range []string{"true", "false", "false"} {
		if code, _, _ := call(t, h, "PUT", `{"hide_background_unread":`+value+`}`, "full"); code != 200 {
			t.Fatal(code)
		}
	}
	if h.refreshes != 1 || c.HideBackgroundUnread() {
		t.Fatalf("republished %d times", h.refreshes)
	}
}

func TestSharedBackgroundUnreadWithLocalStore(t *testing.T) {
	ctx := context.Background()
	st := &platformtest.MemStore{}
	st.SetRaw(agentsHideAgentIntroducedUnreadKey, []byte("true"))
	c, h := newPrefs(t, st)
	h.fleet = true
	on, calls := true, 0
	h.HandleAppCalls(func(_ context.Context, app, method string, _ any) (any, error) {
		if app != assistantwire.AppSettings || method != assistantwire.AgentsDisplayGet {
			t.Fatalf("unexpected call %s %s", app, method)
		}
		calls++
		return map[string]bool{"hide_agent_introduced_unread": true, "hide_background_unread": on}, nil
	})
	c.LoadBackgroundUnread(ctx)
	for _, tc := range []struct {
		value     bool
		refreshes int
	}{{true, 1}, {true, 1}, {false, 2}, {true, 3}} {
		on = tc.value
		c.hideAgentIntroAt.Store(time.Now().Add(-hideAgentIntroSharedTTL - time.Second).UnixNano())
		if _, err := c.ReadDisplay(ctx); err != nil { // local reads cannot extend the hub TTL
			t.Fatal(err)
		}
		before := calls
		for range 2 {
			if !c.HideAgentIntroducedUnread(ctx) || c.HideBackgroundUnread() != on || h.refreshes != tc.refreshes {
				t.Fatalf("shared %v: got %v, refreshes %d, calls %d", on, c.HideBackgroundUnread(), h.refreshes, calls)
			}
		}
		if calls != before+1 || raw(st, agentsHideBackgroundUnreadKey) != "" || raw(st, agentsHideAgentIntroducedUnreadKey) != "true" {
			t.Fatalf("unexpected repeat call or secondary store write, calls %d", calls)
		}
		c.LoadBackgroundUnread(ctx) // fleet reconnect
		if c.HideBackgroundUnread() != on {
			t.Fatal("reconnect replaced shared choice with local default")
		}
	}
	// Keep the shared setting on a transient failure. An explicit owner
	// response, in contrast, restores this manager's local fallback.
	for _, owner := range []bool{false, true} {
		h.HandleAppCalls(func(context.Context, string, string, any) (any, error) {
			if !owner {
				return nil, errors.New("unavailable")
			}
			return map[string]bool{}, nil
		})
		c.hideAgentIntroAt.Store(0)
		if !c.HideAgentIntroducedUnread(ctx) || c.HideBackgroundUnread() == owner {
			t.Fatalf("owner=%t: wrong fallback after refresh", owner)
		}
	}
}

func TestSharedQuietSurvivesLocalDisplayRead(t *testing.T) {
	ctx := context.Background()
	for _, local := range []string{"true", "false"} {
		st := &platformtest.MemStore{}
		st.SetRaw(agentsHideAgentIntroducedUnreadKey, []byte(local))
		c, h := newPrefs(t, st)
		h.fleet = true
		shared := local == "false"
		calls := 0
		h.HandleAppCalls(func(context.Context, string, string, any) (any, error) {
			calls++
			return map[string]bool{"hide_agent_introduced_unread": shared, "hide_background_unread": true}, nil
		})
		if c.HideAgentIntroducedUnread(ctx) != shared {
			t.Fatal("missing initial shared choice")
		}
		// Highlights reads the secondary manager's own display settings.
		if _, err := c.ReadDisplay(ctx); err != nil {
			t.Fatal(err)
		}
		if got := c.HideAgentIntroducedUnread(ctx); got != shared || !c.HideBackgroundUnread() || calls != 1 {
			t.Errorf("local %s, shared %t, got %t after display read, calls %d", local, shared, got, calls)
		}
		if raw(st, agentsHideAgentIntroducedUnreadKey) != local || raw(st, agentsHideBackgroundUnreadKey) != "" {
			t.Fatal("shared settings leaked into the local store")
		}
	}
}

func TestConfigurableUnreadQuietRulesValidationPersistenceAndSharing(t *testing.T) {
	ctx := context.Background()
	st := &platformtest.MemStore{}
	c, h := newPrefs(t, st)

	// Invalid writes return 400 without writing to the store.
	for _, bad := range []string{
		`{"hide_routine_task_unread":null}`,
		`{"unread_quiet_origins":null}`,
		`{"unread_quiet_origins":["task"]}`,
		`{"unread_quiet_prefixes":null}`,
		`{"unread_quiet_prefixes":[""]}`,
		`{"unread_quiet_prefixes":["bad\nline"]}`,
		`{"unread_settle_hours":null}`,
		`{"unread_settle_hours":-1}`,
		`{"unread_settle_hours":721}`,
		`{"hide_routine_task_unread":true,"unread_settle_hours":24}`,
	} {
		if code, _, body := call(t, h, "PUT", bad, "full"); code != http.StatusBadRequest {
			t.Fatalf("bad %s = %d %s, want 400", bad, code, body)
		}
	}
	if code, _, _ := call(t, h, "PUT", `{"hide_routine_task_unread":true}`, "answer"); code != http.StatusForbidden {
		t.Fatalf("answer role = %d, want 403", code)
	}

	// Valid single-field updates persist, normalize, refresh lists, and leave broad flag untouched.
	for _, body := range []string{
		`{"hide_routine_task_unread":true}`,
		`{"unread_quiet_origins":["lark_agent","extension","lark_agent"]}`,
		`{"unread_quiet_prefixes":[" /cmd · ","@bot ·"]}`,
		`{"unread_settle_hours":72}`,
	} {
		if code, _, resp := call(t, h, "PUT", body, "full"); code != http.StatusOK {
			t.Fatalf("put %s = %d %s", body, code, resp)
		}
	}
	if h.refreshes != 4 || h.livesTold() != 0 {
		t.Fatalf("refreshes=%d lives=%d, want 4, 0", h.refreshes, h.livesTold())
	}
	pol := c.UnreadQuietPolicy()
	if !pol.HideRoutineTaskUnread || !reflect.DeepEqual(pol.QuietOrigins, []string{"lark_agent", "extension"}) ||
		!reflect.DeepEqual(pol.QuietPrefixes, []string{"/cmd ·", "@bot ·"}) || pol.SettleHours != 72 {
		t.Fatalf("policy = %+v", pol)
	}

	// Reload on a fresh Component warms all fields.
	c2, _ := newPrefs(t, st)
	c2.LoadBackgroundUnread(ctx)
	if !c2.UnreadQuietPolicy().Equal(pol) {
		t.Fatalf("reloaded policy = %+v, want %+v", c2.UnreadQuietPolicy(), pol)
	}

	// Secondary manager receives all quiet fields via shared AgentsDisplayGet without writing to its local store.
	stSec := &platformtest.MemStore{}
	sec, hSec := newPrefs(t, stSec)
	hSec.fleet = true
	hSec.HandleAppCalls(func(_ context.Context, app, method string, _ any) (any, error) {
		if app != assistantwire.AppSettings || method != assistantwire.AgentsDisplayGet {
			t.Fatalf("unexpected call %s %s", app, method)
		}
		return map[string]any{
			"hide_agent_introduced_unread": true,
			"hide_background_unread":       true,
			"hide_routine_task_unread":     true,
			"unread_quiet_origins":         []string{"lark_agent"},
			"unread_quiet_prefixes":        []string{"/cmd ·"},
			"unread_settle_hours":          48,
		}, nil
	})
	if !sec.HideAgentIntroducedUnread(ctx) {
		t.Fatal("expected shared hide_agent_introduced_unread=true")
	}
	gotSec := sec.UnreadQuietPolicy()
	if !gotSec.HideBackgroundUnread || !gotSec.HideRoutineTaskUnread ||
		!reflect.DeepEqual(gotSec.QuietOrigins, []string{"lark_agent"}) ||
		!reflect.DeepEqual(gotSec.QuietPrefixes, []string{"/cmd ·"}) ||
		gotSec.SettleHours != 48 || hSec.refreshes != 1 {
		t.Fatalf("secondary policy = %+v (refreshes=%d)", gotSec, hSec.refreshes)
	}
	if raw(stSec, agentsHideRoutineTaskUnreadKey) != "" || raw(stSec, agentsUnreadQuietOriginsKey) != "" {
		t.Fatal("shared policy leaked to secondary local store")
	}

	// Cold saveQuietSetting (before LoadBackgroundUnread) must hydrate sibling quiet settings from store
	// and still fire UnreadChanged(true) even when writing the same value already in the store.
	cold, coldHost := newPrefs(t, st)
	if code, _, body := call(t, coldHost, "PUT", `{"unread_settle_hours":72}`, "full"); code != http.StatusOK {
		t.Fatalf("cold PUT settle_hours = %d %s", code, body)
	}
	if coldHost.refreshes != 1 {
		t.Fatalf("cold PUT with unchanged value did not trigger UnreadChanged: refreshes=%d, want 1", coldHost.refreshes)
	}
	if got := cold.UnreadQuietPolicy(); !got.HideRoutineTaskUnread || len(got.QuietOrigins) != 2 || len(got.QuietPrefixes) != 2 || got.SettleHours != 72 {
		t.Fatalf("cold saveQuietSetting wiped sibling policy fields: %+v", got)
	}
	// Cold saveQuietSetting must fail cleanly without installing partial live policy when hydration fails.
	failSt := &toggleErrStore{MemStore: st, readErr: errors.New("read failed")}
	coldFail, coldFailHost := newPrefsWithStore(t, failSt)
	if code, _, _ := call(t, coldFailHost, "PUT", `{"unread_settle_hours":24}`, "full"); code != http.StatusServiceUnavailable {
		t.Fatalf("cold PUT with failed hydration = %d, want 503", code)
	}
	if coldFail.localPolicy.Load() != nil {
		t.Fatalf("failed cold hydration mutated localPolicy: %+v", coldFail.localPolicy.Load())
	}
}

func TestSecondarySharedRefreshDiscardsStaleGeneration(t *testing.T) {
	ctx := context.Background()
	st := &platformtest.MemStore{}
	st.SetRaw(agentsKeepSeenUnreadKey, []byte("false"))
	c, h := newPrefs(t, st)
	h.fleet = true

	gen0 := c.hideAgentIntro.Load()
	onTrue := true
	pol24 := c.UnreadQuietPolicy()
	pol24.SettleHours = 24
	if _, applied := c.applySharedSnapshot(gen0, &pol24, false, &onTrue, &onTrue, nil); !applied {
		t.Fatal("expected initial shared snapshot to apply")
	}
	if !c.KeepSeenUnread() {
		t.Fatal("expected shared keep_seen_unread=true")
	}

	// Stale snapshot captured at gen0 must be discarded once generation advanced.
	pol72 := c.UnreadQuietPolicy()
	pol72.SettleHours = 72
	onFalse := false
	if _, applied := c.applySharedSnapshot(gen0, &pol72, false, &onFalse, &onFalse, nil); applied {
		t.Fatal("stale generation snapshot was applied over newer state")
	}
	if got := c.UnreadQuietPolicy().SettleHours; got != 24 {
		t.Fatalf("stale snapshot overwrote sharedPolicy: SettleHours=%d, want 24", got)
	}
	if !c.HideAgentIntroducedUnread(ctx) {
		t.Fatal("stale snapshot overwrote hideAgentIntro")
	}

	// Owner fallback (clearShared=true) must clear sharedKeepSeen and restore local keep_seen_unread=false.
	gen1 := c.hideAgentIntro.Load()
	if _, applied := c.applySharedSnapshot(gen1, nil, true, &onFalse, nil, &onFalse); !applied {
		t.Fatal("owner fallback should apply on matching generation")
	}
	if c.KeepSeenUnread() {
		t.Fatal("owner fallback left former secondary shared keep_seen_unread=true stuck")
	}
}
