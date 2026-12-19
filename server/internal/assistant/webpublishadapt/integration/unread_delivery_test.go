package integration_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/sessionlist"
)

type deliveryHub struct {
	promoteTestHub
	mu     sync.Mutex
	latest []byte
}

func (h *deliveryHub) Tell(event string, payload any) error {
	if event != assistantwire.EventFleetSessions {
		return nil
	}
	raw, err := json.Marshal(payload)
	if err == nil {
		h.mu.Lock()
		h.latest = raw
		h.mu.Unlock()
	}
	return err
}

func TestUnreadDeliveryRepublishesListAndCounts(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	const machine = "desk"
	const path = "/api/v1/sessions/desk/result/"
	const at = "2026-01-03T02:04:05.123456789Z"
	stamp, err := time.Parse(time.RFC3339Nano, at)
	if err != nil {
		t.Fatal(err)
	}
	row := proto.Session{MachineID: machine, SessionID: "result", Title: "Routine report", Status: proto.StatusDone,
		State: proto.StateUnread, Rev: 9, UpdatedAt: stamp, LastText: "Summary completed.",
		Hierarchy: &proto.SessionHierarchy{RuntimeFollowup: true}}
	other := row
	other.SessionID = "unconfirmed"
	devs := &promoteTestDevices{desktopDiscoveryDevices: desktopDiscoveryDevices{machine: machine, sessions: []proto.Session{row, other}}}
	hub := &deliveryHub{}
	st := &memSettingsStore{}
	s := assistant.New(assistant.Options{Hub: hub, Devices: devs, Store: func() assistant.Store { return st }})
	t.Cleanup(s.Close)
	t.Cleanup(cancel)
	s.FleetUp(ctx)
	request := func(method, route, body string) {
		t.Helper()
		req := httptest.NewRequest(method, route, strings.NewReader(body))
		req.Header.Set(assistantwire.RoleHeader, "full")
		w := httptest.NewRecorder()
		s.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("%s = %d %s", route, w.Code, w.Body.String())
		}
	}
	check := func(folded int) {
		t.Helper()
		hub.mu.Lock()
		raw := hub.latest
		hub.mu.Unlock()
		var pub assistantwire.FleetSessions
		if err := json.Unmarshal(raw, &pub); err != nil || len(pub.Sessions) != 2 {
			t.Fatalf("published list = %s, %v", raw, err)
		}
		var items []sessionlist.Item
		for i := range pub.Sessions {
			r := &pub.Sessions[i]
			if r.BackgroundUnread() != (folded == 1 && r.SessionID == "result") || r.IsAgentIntroduced() || r.IsSubagent || !r.SeenAt.IsZero() || r.Archived || r.State != proto.StateUnread {
				t.Fatalf("unexpected canonical row for folded=%d: %s", folded, raw)
			}
			data, err := json.Marshal(r)
			if err != nil {
				t.Fatal(err)
			}
			items = append(items, sessionlist.IndexedRow(machine, sessionlist.ListID(machine, r.SessionID), r, false, "", "", "", proto.SessionChildren{}, data, sessionlist.Item{}))
		}
		var index sessionlist.Index
		index.Replace(machine, items)
		opts := sessionlist.Options{Limit: 10, State: proto.StateUnread, ProjectUnread: true}
		counts, err := index.Counts(opts)
		if err != nil || counts.State[proto.StateUnread] != 2 || counts.AgentIntroducedUnread != folded || counts.BackgroundUnread != folded {
			t.Fatalf("counts = %+v, %v", counts, err)
		}
		for _, filter := range []sessionlist.Options{
			{Limit: 10, State: proto.StateUnread, ProjectUnread: true, AgentIntroduced: "0"},
			{Limit: 10, State: proto.StateUnread, ProjectUnread: true, BackgroundUnread: "0"},
		} {
			page, err := index.Query(filter)
			if err != nil || len(page.Sessions) != 2-folded {
				t.Fatalf("filtered list = %+v, %v", page, err)
			}
		}
		expanded, err := index.Query(opts)
		if err != nil || len(expanded.Sessions) != 2 {
			t.Fatalf("expanded list = %+v, %v", expanded, err)
		}
		for _, data := range expanded.Sessions {
			var legacy proto.Session
			if err := json.Unmarshal(data.(json.RawMessage), &legacy); err != nil {
				t.Fatal(err)
			}
			if legacy.AgentIntroduced() != (folded == 1 && legacy.SessionID == "result") || legacy.IsSubagent {
				t.Fatalf("incorrect legacy display row for %q", legacy.SessionID)
			}
		}
	}
	request("PUT", "/api/v1/agents/display-settings", `{"hide_background_unread":true}`)
	check(0)
	request("POST", path+"unread-delivery", `{"rev":9,"delivered":true,"updated_at":"`+at+`"}`)
	check(1)
	request("PUT", "/api/v1/agents/display-settings", `{"hide_background_unread":false}`)
	check(0)
	request("PUT", "/api/v1/agents/display-settings", `{"hide_background_unread":true}`)
	check(1)
	request("POST", path+"unread-promote", `{"promoted":true}`)
	check(0)
}
