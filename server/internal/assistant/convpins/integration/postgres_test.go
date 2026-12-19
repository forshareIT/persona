package integration_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/nwverse/persona/server/internal/assistant"
	"github.com/nwverse/persona/server/internal/assistant/convpins"
	g "github.com/nwverse/persona/server/internal/assistant/convtags/grouptest"
	"github.com/nwverse/persona/server/internal/assistant/dbpools/pooltest"
	"github.com/nwverse/persona/server/internal/assistant/logicalrow"
	"github.com/nwverse/persona/server/internal/assistant/repositorystore"
	"github.com/nwverse/persona/server/internal/assistant/settings"
	w "github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/conversationlog/logwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/modapi"
	"github.com/nwverse/persona/server/internal/proto"
)

func postgres(t *testing.T) (*repositorystore.Store, *pgx.Conn, string) {
	t.Helper()
	database, observer, url := pooltest.OpenObserved(t, pooltest.Migrated(t, db.ManagerSet, true))
	store := repositorystore.New(database)
	seed(t, store, assistant.Settings{PinnedDirectionsMigrated: true})
	return store, observer, url
}

func observed(t *testing.T, observer *pgx.Conn) [3]g.Row {
	t.Helper()
	var rows [3]g.Row
	err := observer.QueryRow(t.Context(), `SELECT coalesce(profile.value::text,''),coalesce(profile.revision,0),coalesce(archive.value::text,''),coalesce(archive.revision,0),coalesce(deleted.value::text,''),coalesce(deleted.revision,0)
	FROM (VALUES(1)) AS seed(id) LEFT JOIN settings profile ON profile.key=$1 LEFT JOIN settings archive ON archive.key=$2 LEFT JOIN settings deleted ON deleted.key=$3`, settings.ProfileKey, convpins.ArchiveKey, db.ConversationDeletionsKey).Scan(&rows[0].JSON, &rows[0].Rev, &rows[1].JSON, &rows[1].Rev, &rows[2].JSON, &rows[2].Rev)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func TestPostgresPinOrdinaryClaudeInventory(t *testing.T) {
	const managerID = "m-010203"
	store, _, _ := postgres(t)
	host := g.Inventory("mac", g.Main, g.Other, second)
	origins := map[string]any{}
	for i, status := range []string{proto.StatusDone, proto.StatusOffline} {
		row := &host.Rows[i+1]
		// The manager sets Assistant on the public row. The device inventory has the headless Claude row.
		row.Assistant = false
		row.Cwd = "/home/u/.persona/assistant-" + managerID
		row.Status = status
		row.Launcher = "claude"
		row.StartedByPersona = true
		origins[row.SessionID] = map[string]string{"machine_id": host.Machine, "origin": assistant.OriginUser, "by": "start"}
	}
	g.Put(t, store, "assistant.origins", origins)
	service := assistant.New(assistant.Options{ID: managerID, Store: func() assistant.Store { return store }, Hub: g.ObservedHub{Hub: host}, Devices: host.Fleet(), Modules: []modapi.Module{}})
	for _, row := range host.Rows[1:] {
		request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, g.Root+"/conversations/"+row.SessionID+"/pin", nil)
		request.Header.Set(w.RoleHeader, "full")
		request.Header.Set(w.ManagerHeader, managerID)
		result := httptest.NewRecorder()
		service.ServeHTTP(result, request)
		if result.Code != http.StatusOK {
			t.Fatalf("pin %s conversation: got %d %s, want 200", row.Status, result.Code, result.Body)
		}
		var receipt w.ConversationPinReceipt
		if err := json.Unmarshal(result.Body.Bytes(), &receipt); err != nil || string(receipt.ConversationID) != row.SessionID || !receipt.Pinned || !receipt.Changed {
			t.Fatalf("pin %s conversation: unexpected receipt %s", row.Status, result.Body)
		}
	}
	wantPins(t, profile(t, store), second, g.Other)
}

func TestPostgresArchiveRollback(t *testing.T) {
	for _, target := range []string{settings.ProfileKey, convpins.ArchiveKey} {
		t.Run(target, func(t *testing.T) {
			store, observer, _ := postgres(t)
			service, _ := manager(store)
			new(g.Trace).Do(t, service, "POST", direction+"/make", "", 200)
			before := observed(t, observer)
			if _, err := observer.Exec(t.Context(), `ALTER TABLE settings ADD CONSTRAINT reject_write CHECK (key <> '`+target+`' OR value ? 'pinned_conversations')`); err != nil {
				t.Fatal(err)
			}
			trace := new(g.Trace)
			trace.Do(t, service, "POST", chat+"/archive", "", 500)
			trace.WantEvents(t, 0)
			if observed(t, observer) != before {
				t.Fatal("rejected archive changed committed rows")
			}
			wantPins(t, view(t, service, "full", true, true), g.Other)
			if _, err := observer.Exec(t.Context(), `ALTER TABLE settings DROP CONSTRAINT reject_write`); err != nil {
				t.Fatal(err)
			}
			new(g.Trace).Do(t, service, "POST", chat+"/archive", "", 200)
			after := observed(t, observer)
			if after[0].Rev != before[0].Rev+1 || after[1].Rev != before[1].Rev+1 || after[2] != before[2] {
				t.Fatal("archive did not commit both rows exactly once")
			}
			wantPins(t, profile(t, store))
			wantActiveDirection(t, service, g.Other, false)
			wantStoredDirectionIDs(t, store)
			new(g.Trace).Refusal(t, service, "POST", pin, "")
			new(g.Trace).Do(t, service, "POST", chat+"/unarchive", "", 200)
			wantPins(t, profile(t, store))
		})
	}
}

type intercepted struct {
	*repositorystore.Store
	before    func()
	loseReply bool
}

func (store *intercepted) CompareSettingsRevisions(ctx context.Context, expected map[string]int64, values map[string]any) (map[string]int64, bool, error) {
	if _, write := values[settings.ProfileKey]; write && store.before != nil {
		store.before()
	}
	revisions, saved, err := store.Store.CompareSettingsRevisions(ctx, expected, values)
	if _, write := values[settings.ProfileKey]; write && saved && store.loseReply {
		return nil, false, errors.New("commit reply lost")
	}
	return revisions, saved, err
}

func TestPostgresCompetingManagers(t *testing.T) {
	for _, test := range []struct{ name, loser, winner string }{{"profile", pin, otherPin}, {"archive", pin, chat + "/archive"}, {"promote", direction + "/make", chat + "/archive"}, {"convert", convert, otherPin}} {
		t.Run(test.name, func(t *testing.T) {
			store, observer, url := postgres(t)
			peer, _, _ := pooltest.OpenObserved(t, url)
			winner, _ := manager(repositorystore.New(peer))
			if test.loser == convert {
				new(g.Trace).Do(t, winner, "POST", direction+"/make", "", 200)
			}
			var committed [3]g.Row
			loser, _ := manager(&intercepted{Store: store, before: func() {
				new(g.Trace).Do(t, winner, "POST", test.winner, "", 200)
				committed = observed(t, observer)
			}})
			new(g.Trace).Refusal(t, loser, "POST", test.loser, "")
			if committed[0].Rev == 0 || observed(t, observer) != committed {
				t.Fatal("losing request overwrote the winner")
			}
			if test.loser == convert {
				wantPins(t, view(t, loser, "full", true, true), second, g.Other)
			} else if test.winner == otherPin {
				wantPins(t, view(t, loser, "full", true, true), second)
			}
			if test.loser == convert && !slices.Contains(profile(t, store).Leaders, g.Other) {
				t.Fatal("losing conversion ended the direction")
			}
		})
	}
}

func TestPostgresFirstTombstoneBlocksPin(t *testing.T) {
	store, observer, url := postgres(t)
	service, _ := manager(store)
	before := observed(t, observer)
	if before[2].Rev != 0 {
		t.Fatal("deletion ledger already exists")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	writer, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close(context.Background())
	transaction, err := writer.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer transaction.Rollback(context.Background())
	key := g.JSON(t, []string{"mac", g.Other})
	tombstones := g.JSON(t, map[string]any{key: map[string]any{"machine_id": "mac", "session_id": g.Other, "at": time.Now().UTC()}})
	if _, err := transaction.Exec(ctx, `INSERT INTO settings(key,value,updated_at) VALUES ($1,$2,now())`, db.ConversationDeletionsKey, tombstones); err != nil {
		t.Fatal(err)
	}
	trace := new(g.Trace)
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- g.HTTP(trace.Context(ctx), service, "full", "POST", pin, "") }()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		var blocked bool
		if err := observer.QueryRow(ctx, `SELECT EXISTS(SELECT FROM pg_stat_activity WHERE datname=current_database() AND $1=ANY(pg_blocking_pids(pid)))`, int32(writer.PgConn().PID())).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		if blocked {
			break
		}
		select {
		case result := <-done:
			t.Fatalf("did not wait for first insert: %d %s", result.Code, result.Body)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-tick.C:
		}
	}
	if err := transaction.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case result := <-done:
		if result.Code != 409 {
			t.Fatalf("stale request: %d %s", result.Code, result.Body)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	trace.WantEvents(t, 0)
	after := observed(t, observer)
	if after[0] != before[0] || after[1] != before[1] || after[2].Rev == 0 {
		t.Fatal("tombstone lost or pin committed")
	}
	restarted, _ := manager(store)
	new(g.Trace).Do(t, restarted, "POST", pin, "", 410)
	wantPins(t, view(t, restarted, "full", true, true))
}

func TestPostgresApprovalRevalidatesIdentity(t *testing.T) {
	for _, mutation := range []string{"approved", "archive", "leaders"} {
		t.Run(mutation, func(t *testing.T) {
			store, observer, url := postgres(t)
			host := &node{Node: g.Inventory("mac", g.Main, g.Other, second)}
			service := assistant.New(assistant.Options{Store: func() assistant.Store { return store }, Hub: g.ObservedHub{Hub: host}, Devices: host.Fleet(), Modules: []modapi.Module{}})
			edit(t, service, "POST", pin, true)
			edit(t, service, "POST", otherPin, true)
			peer, _, _ := pooltest.OpenObserved(t, url)
			other, _ := manager(repositorystore.New(peer))
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			done := make(chan proto.ToolResult, 1)
			go func() {
				// Supervisor setting changes (assistant.leaders) require the owner card even on an untainted guided turn.
				done <- service.Tool(ctx, assistant.ToolCall{Name: "persona_settings", MachineID: "mac", SessionID: g.Main, Arguments: json.RawMessage(`{"action":"set","key":"assistant.leaders","value":["` + g.Other + `"]}`)})
			}()
			var card proto.Interaction
			select {
			case card = <-host.Cards:
			case result := <-done:
				t.Fatalf("no approval: %+v", result)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			switch mutation {
			case "archive":
				new(g.Trace).Do(t, other, "POST", chat+"/archive", "", 200)
			case "leaders":
				new(g.Trace).Do(t, other, "POST", g.Root+"/directions/"+second+"/make", "", 200)
			}
			before := observed(t, observer)
			allow := true
			answer, err := json.Marshal(proto.Resolution{Allow: &allow})
			if err != nil {
				t.Fatal(err)
			}
			res, err := service.Action(ctx, assistant.Action{Op: "answer", InteractionID: card.ID, Answer: answer})
			if wantEnded := mutation != "approved"; (err != nil) != wantEnded || (wantEnded && res.OK) {
				t.Fatalf("answer mutation=%q res=%+v err=%v", mutation, res, err)
			}
			select {
			case result := <-done:
				if result.IsError || len(result.Content) == 0 || strings.Contains(result.Content[0].Text, "Nothing was applied") != (mutation != "approved") {
					t.Fatalf("unexpected approval: %+v", result)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if mutation != "approved" {
				if observed(t, observer) != before {
					t.Fatal("stale approval wrote the profile")
				}
				return
			}
			actual := profile(t, store)
			wantPins(t, actual, second, g.Other)
			if !slices.Equal(actual.Leaders, []string{g.Other}) {
				t.Fatal(actual.Leaders)
			}
		})
	}
}

func TestPostgresRestartAndNoopRevisions(t *testing.T) {
	store, observer, url := postgres(t)
	service, _ := manager(store)
	edit(t, service, "POST", pin, true)
	before := observed(t, observer)
	database, _, _ := pooltest.OpenObserved(t, url)
	restarted, _ := manager(repositorystore.New(database))
	wantPins(t, view(t, restarted, "full", true, true), g.Other)
	edit(t, restarted, "POST", pin, false)
	edit(t, restarted, "DELETE", otherPin, false)
	if observed(t, observer) != before {
		t.Fatal("duplicate pin or unpin advanced a revision")
	}
	new(g.Trace).Do(t, restarted, "POST", direction+"/make", "", 200)
	edit(t, restarted, "POST", convert, true)
	converted := observed(t, observer)
	edit(t, restarted, "POST", convert, false)
	if observed(t, observer) != converted {
		t.Fatal("conversion retry changed revisions")
	}
}

func TestPostgresUnknownCommitRefresh(t *testing.T) {
	store, observer, _ := postgres(t)
	service, _ := manager(&intercepted{Store: store, loseReply: true})
	wantPins(t, view(t, service, "full", true, true))
	before := observed(t, observer)
	trace := new(g.Trace)
	trace.Do(t, service, "POST", pin, "", 503)
	trace.WantEvents(t, 0)
	after := observed(t, observer)
	if after[0].Rev != before[0].Rev+1 {
		t.Fatal("commit did not reach PostgreSQL")
	}
	wantPins(t, view(t, service, "full", true, true), g.Other)
	edit(t, service, "POST", pin, false)
	if observed(t, observer) != after {
		t.Fatal("recovery replayed the commit")
	}
}

func TestPostgresOutsideDirectionCannotConvert(t *testing.T) {
	store, observer, _ := postgres(t)
	if err := store.CreateOutsideDirection(t.Context(), g.Other, db.OutsideDirection{}, map[string]any{
		settings.ProfileKey:    assistant.Settings{Main: g.Main, MachineID: "mac", Leaders: []string{g.Other}},
		settings.DirectionsKey: map[string]any{g.Other: map[string]any{"name": "Outside"}},
	}); err != nil {
		t.Fatal(err)
	}
	service, _ := manager(store)
	before := observed(t, observer)
	new(g.Trace).Refusal(t, service, "POST", convert, "")
	if observed(t, observer) != before {
		t.Fatal("external direction was changed")
	}
}

type logicalStore struct {
	*repositorystore.Store
	rows []db.LogicalConversation
}

func (store *logicalStore) LogicalConversations(context.Context) ([]db.LogicalConversation, error) {
	return store.rows, nil
}

type aliases struct{ assistant.Devices }

func (devices aliases) Canonical(id string) string {
	if id == "old-mac" {
		return "mac"
	}
	return devices.Devices.Canonical(id)
}

func TestPostgresExplicitKeepSurvivesSegmentChangeAndExtraLimit(t *testing.T) {
	backend, _, _ := postgres(t)
	store := &logicalStore{Store: backend}
	segment := func(machine, id, session, state string, ordinal int) logwire.Segment {
		var row logwire.Segment
		row.MachineID, row.ID, row.SessionID, row.State, row.Ordinal = machine, id, session, state, ordinal
		return row
	}
	store.rows = append(store.rows, db.LogicalConversation{MachineID: "old-mac", SessionID: g.Other, Segments: []logwire.Segment{
		segment("old-mac", "first", g.Other, "retired", 1), segment("old-mac", "next", "active-segment", "active", 2),
	}})
	for index := range logicalrow.MaxExtraLogicalKeep + 10 {
		id := fmt.Sprintf("extra-%03d", index)
		store.rows = append(store.rows, db.LogicalConversation{MachineID: "mac", SessionID: id, UpdatedAt: time.Unix(int64(index+1), 0), Segments: []logwire.Segment{segment("mac", id, id, "active", 1)}})
	}
	seed(t, store, assistant.Settings{PinnedConversations: []w.ConversationPin{{MachineID: "mac", ConversationID: g.Other}}})
	host := &node{Node: g.Inventory("mac", g.Main, second, "active-segment")}
	service := assistant.New(assistant.Options{Store: func() assistant.Store { return store }, Hub: g.ObservedHub{Hub: host}, Devices: aliases{host.Fleet()}, Modules: []modapi.Module{}})
	service.Resync(t.Context())
	host.mu.Lock()
	defer host.mu.Unlock()
	if host.profile == nil || !slices.Contains(host.profile.Keep, w.SessionRef{MachineID: "mac", SessionID: "active-segment"}) {
		t.Fatalf("missing active pinned segment: %+v", host.profile)
	}
	extras := 0
	for _, ref := range host.profile.Keep {
		if strings.HasPrefix(ref.SessionID, "extra-") {
			extras++
		}
	}
	if extras != logicalrow.MaxExtraLogicalKeep {
		t.Fatalf("explicit pin displaced an extra: %d", extras)
	}
}

func TestPostgresDirectionsMigrateOnce(t *testing.T) {
	store, observer, url := postgres(t)
	ids := []string{g.Other, "outside", "archived", "deleted", "remote", "pin-0", g.Main, "supervisor", "invalid/id"}
	initial := fullProfile(ids...)
	initial.BackgroundSupervisor = "supervisor"
	initial.Main, initial.MachineID = g.Main, "mac"
	if err := store.CreateOutsideDirection(t.Context(), "outside", db.OutsideDirection{}, map[string]any{
		settings.ProfileKey:    initial,
		settings.DirectionsKey: map[string]any{"outside": map[string]any{"name": "Outside"}, "remote": map[string]any{"machine_id": "other"}},
	}); err != nil {
		t.Fatal(err)
	}
	g.Put(t, store, convpins.ArchiveKey, map[string]any{"archived": map[string]string{"machine_id": "mac"}})
	g.Put(t, store, db.ConversationDeletionsKey, map[string]any{g.JSON(t, []string{"mac", "deleted"}): map[string]string{"machine_id": "mac", "session_id": "deleted"}})
	before := observed(t, observer)
	service, _ := manager(store)
	got := view(t, service, "full", true, true)
	want := append(slices.Clone(initial.PinnedConversations), w.ConversationPin{ConversationID: g.Other, MachineID: "mac"}, w.ConversationPin{ConversationID: "remote", MachineID: "other"})
	after := observed(t, observer)
	saved := profile(t, store)
	wantStoredDirectionIDs(t, store, ids...)
	if !slices.Equal(got.PinnedConversations, want) || !slices.Equal(saved.PinnedConversations, want) || !saved.PinnedDirectionsMigrated || after[0].Rev != before[0].Rev+1 {
		t.Fatalf("migration lost order, rewrote leaders or failed to persist in one edit: %+v, migrated=%t", got.PinnedConversations, saved.PinnedDirectionsMigrated)
	}
	answer := new(g.Trace).Do(t, service, "POST", otherPin, "", 409)
	if !strings.Contains(answer.Body.String(), "conversation_pin_limit") {
		t.Fatal(answer.Body)
	}
	edit(t, service, "DELETE", pin, true)
	for _, method := range []string{"PUT", "PATCH"} {
		new(g.Trace).Do(t, service, method, g.Root, `{"pinned_directions_migrated":false,"pinned_conversations":[],"notes":"stale"}`, 200)
	}
	before = observed(t, observer)
	peer, _, _ := pooltest.OpenObserved(t, url)
	restarted, _ := manager(repositorystore.New(peer))
	got = view(t, restarted, "full", true, true)
	wantStoredDirectionIDs(t, store, ids...)
	if !slices.Equal(got.PinnedConversations, slices.Delete(want, convpins.Limit, convpins.Limit+1)) || observed(t, observer) != before || !profile(t, store).PinnedDirectionsMigrated {
		t.Fatal("restart repeated migration or changed supervision")
	}
	edit(t, restarted, "POST", g.Root+"/directions/remote/end-and-pin", true)
	wantStoredDirectionIDs(t, store, slices.DeleteFunc(ids, func(id string) bool { return id == "remote" })...)
}

func TestPostgresPinEditsKeepDirectionTasks(t *testing.T) {
	store, _, _ := postgres(t)
	ctx, now := t.Context(), time.Now().UTC()
	service, _ := manager(store)
	new(g.Trace).Do(t, service, "POST", direction+"/make", "", 200)
	edit(t, service, "DELETE", pin, true)
	if err := store.CreateTodo(ctx, db.TodoRow{ID: "task", Title: "Make a plan", ItemType: db.ItemTypeTask, Origin: g.Other, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := store.PutTodoSupervision(ctx, db.TodoSupervisionRow{TodoID: "task", Supervisor: g.Other, SupervisorSource: "manual", DoneWhen: []string{"Plan ready"}, Reviews: json.RawMessage(`[]`), UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"POST", "DELETE"} {
		edit(t, service, method, pin, true)
		supervision, err := store.ListTodoSupervision(ctx)
		wantActiveDirection(t, service, g.Other, true)
		wantStoredDirectionIDs(t, store, g.Other)
		if err != nil || len(supervision) != 1 || supervision[0].Supervisor != g.Other {
			t.Fatalf("%s changed supervision: %+v, %v", method, supervision, err)
		}
	}
}

func TestPostgresMigrationConflictsWithArchive(t *testing.T) {
	store, observer, url := postgres(t)
	seed(t, store, assistant.Settings{Leaders: []string{g.Other, second}})
	peer, _, _ := pooltest.OpenObserved(t, url)
	other := repositorystore.New(peer)
	before := observed(t, observer)
	service, _ := manager(&intercepted{Store: store, before: func() {
		g.Put(t, other, convpins.ArchiveKey, map[string]any{g.Other: map[string]string{"machine_id": "mac"}})
	}})
	request := httptest.NewRequest("GET", g.Root, nil)
	request.Header.Set(w.RoleHeader, "full")
	request.Header.Set(w.ConversationPinsHeader, "1")
	response := httptest.NewRecorder()
	service.ServeHTTP(response, request)
	if response.Code != 503 || observed(t, observer)[0] != before[0] {
		t.Fatal("migration committed against stale archive evidence")
	}
	restarted, _ := manager(store)
	wantPins(t, view(t, restarted, "full", true, true), second)
}
