package agentprefs

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/agentviewwire"
	"github.com/nwverse/persona/server/internal/assistant/platform/platformtest"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/proto"
)

const deliveryBody = `{"delivered":true,"rev":17,"updated_at":"2026-01-03T02:04:05.123456789Z"}`

func deliveryRow() proto.Session {
	s := proto.Session{MachineID: "desk", SessionID: "report", Rev: 17, Status: proto.StatusDone, State: proto.StateUnread,
		UpdatedAt: time.Date(2026, 1, 3, 2, 4, 5, 123456789, time.UTC), LastText: "Checks complete."}
	s.SetView(&agentviewwire.AgentView{Phase: agentviewwire.AgentPhaseDone})
	return s
}

func deliveryFixture(t *testing.T, st *toggleErrStore) (*Component, *fakeHost) {
	t.Helper()
	h := &fakeHost{FakeBase: platformtest.NewBase(t), owner: &fakeOwner{}}
	h.SetStore(st)
	h.SetSessions("desk", deliveryRow())
	c := New(h, WithCanonicalMachine(func(mid string) string {
		if mid == "alias" {
			return "desk"
		}
		return mid
	}))
	c.Routes()
	c.LoadBackgroundUnread(t.Context())
	return c, h
}

func postDelivery(t *testing.T, h *fakeHost, body, role, ext string, want int) bool {
	t.Helper()
	fn := h.Route("POST /api/v1/sessions/{mid}/{sid}/unread-delivery")
	if fn == nil {
		t.Fatal("missing unread-delivery route")
	}
	req := httptest.NewRequest("POST", "/api/v1/sessions/alias/report/unread-delivery", strings.NewReader(body))
	req.SetPathValue("mid", "alias")
	req.SetPathValue("sid", "report")
	req.Header.Set(assistantwire.RoleHeader, role)
	req.Header.Set(assistantwire.ExtensionHeader, ext)
	w := httptest.NewRecorder()
	fn(w, req)
	if w.Code != want {
		t.Fatalf("delivery response = %d %s, want %d", w.Code, w.Body.String(), want)
	}
	if want != http.StatusOK {
		return false
	}
	var got struct {
		OK        bool      `json:"ok"`
		MachineID string    `json:"machine_id"`
		SessionID string    `json:"session_id"`
		Rev       int64     `json:"rev"`
		UpdatedAt time.Time `json:"updated_at"`
		Delivered *bool     `json:"delivered"`
		Changed   *bool     `json:"changed"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !got.OK || got.MachineID != "desk" || got.SessionID != "report" || got.Rev != 17 || !got.UpdatedAt.Equal(deliveryRow().UpdatedAt) ||
		got.Delivered == nil || *got.Delivered != strings.Contains(body, "true") || got.Changed == nil {
		t.Fatalf("unexpected response %s", w.Body.String())
	}
	return *got.Changed
}

func TestUnreadDeliveryReceipt(t *testing.T) {
	st := &toggleErrStore{MemStore: &platformtest.MemStore{}}
	c, h := deliveryFixture(t, st)
	project := func(c *Component, mid string, row proto.Session, want bool) {
		t.Helper()
		list := []proto.Session{row}
		c.ProjectQuietUnread(mid, list, time.Now(), func(string) (time.Time, bool) { return time.Time{}, true }, nil)
		s := list[0]
		if s.BackgroundUnread() != want || c.IsFolded(mid, row.SessionID) != want || s.IsAgentIntroduced() || s.IsSubagent ||
			s.State != proto.StateUnread || !s.SeenAt.IsZero() || s.Archived {
			t.Fatalf("unexpected projection for %s/%s rev %d, want folded=%v", mid, row.SessionID, row.Rev, want)
		}
	}
	row := deliveryRow()
	if !postDelivery(t, h, deliveryBody, "full", "", 200) || postDelivery(t, h, deliveryBody, "full", "", 200) || h.refreshes != 1 || st.puts != 1 {
		t.Fatal("replay must be a no-op")
	}
	project(c, "desk", row, false)
	if err := st.PutSetting(t.Context(), agentsHideBackgroundUnreadKey, true); err != nil {
		t.Fatal(err)
	}
	c, h = deliveryFixture(t, st)
	project(c, "alias", row, true)
	st.FailPuts(errors.New("write unavailable"))
	postDelivery(t, h, strings.Replace(deliveryBody, "true", "false", 1), "full", "", 503)
	project(c, "desk", row, true)
	st.FailPuts(nil)
	project(c, "other", row, false)
	later := row
	later.Rev++
	project(c, "desk", later, false)
	later = row
	later.UpdatedAt = row.UpdatedAt.Add(time.Nanosecond)
	project(c, "desk", later, false)
	c.SetPins(assistantwire.Pins{Sessions: []string{"desk/report"}})
	project(c, "desk", row, false)
	c.SetPins(assistantwire.Pins{})
	project(c, "desk", row, true)
	if code, _, _ := postPromote(t, h, "desk", "report", `{"promoted":true}`, "full"); code != 200 {
		t.Fatalf("promote = %d", code)
	}
	project(c, "desk", row, false)
	if code, _, _ := postPromote(t, h, "desk", "report", `{"promoted":false}`, "full"); code != 200 {
		t.Fatalf("clear promote = %d", code)
	}
	project(c, "desk", row, true)
	clear := strings.Replace(deliveryBody, "true", "false", 1)
	postDelivery(t, h, strings.Replace(clear, "17", "16", 1), "full", "", 409)
	project(c, "desk", row, true)
	if !postDelivery(t, h, clear, "full", "", 200) || postDelivery(t, h, clear, "full", "", 200) {
		t.Fatal("expected one removal")
	}
	project(c, "desk", row, false)
	c, _ = deliveryFixture(t, st)
	project(c, "desk", row, false)
}

func TestUnreadDeliveryValidation(t *testing.T) {
	st := &toggleErrStore{MemStore: &platformtest.MemStore{}}
	_, h := deliveryFixture(t, st)
	for _, role := range []string{"answer", "extension"} {
		postDelivery(t, h, deliveryBody, role, "", 403)
	}
	postDelivery(t, h, deliveryBody, "full", "adapter", 403)
	for _, body := range []string{"", "{}", "null", deliveryBody + "{}", strings.Replace(deliveryBody, "true", "null", 1),
		strings.Replace(deliveryBody, "17", "0", 1), strings.Replace(deliveryBody, "17", "-1", 1), strings.Replace(deliveryBody, "updated_at", "when", 1),
		strings.Replace(deliveryBody, "2026-01-03", "bad", 1), strings.Replace(deliveryBody, `"delivered":true,`, "", 1)} {
		postDelivery(t, h, body, "full", "", 400)
	}
	postDelivery(t, h, strings.Repeat(" ", 4096)+deliveryBody, "full", "", 413)
	postDelivery(t, h, strings.Replace(deliveryBody, "17", "16", 1), "full", "", 409)
	postDelivery(t, h, strings.Replace(deliveryBody, "789Z", "788Z", 1), "full", "", 409)
	row := deliveryRow()
	row.Status = proto.StatusWorking
	h.SetSessions("desk", row)
	postDelivery(t, h, deliveryBody, "full", "", 409)
	row.Archived = true
	h.SetSessions("desk", row)
	postDelivery(t, h, deliveryBody, "full", "", 404)
	if h.refreshes != 0 || st.puts != 0 {
		t.Fatal("invalid receipts changed state")
	}
	st.setReadErr(errors.New("snapshot unavailable"))
	_, cold := deliveryFixture(t, st)
	postDelivery(t, cold, deliveryBody, "full", "", 503)
	if st.puts != 0 {
		t.Fatal("unavailable store overwritten")
	}
}
