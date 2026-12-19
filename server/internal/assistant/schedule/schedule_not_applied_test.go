package schedule

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/approval"
	"github.com/nwverse/persona/server/internal/assistant/platform"
	"github.com/nwverse/persona/server/internal/assistant/platform/platformtest"
	"github.com/nwverse/persona/server/internal/proto"
)

type modelWriteFaultStore struct {
	platform.Store
	mu             sync.Mutex
	taskPuts       int
	failTaskPutAt  int
	failModelWrite error
	onModelRead    func()
}

func (s *modelWriteFaultStore) Setting(ctx context.Context, key string, out any) (bool, error) {
	s.mu.Lock()
	onRead := s.onModelRead
	if onRead != nil && strings.Contains(key, "task.") {
		s.onModelRead = nil
	} else {
		onRead = nil
	}
	s.mu.Unlock()
	if onRead != nil {
		onRead()
	}
	return s.Store.Setting(ctx, key, out)
}

func (s *modelWriteFaultStore) PutSetting(ctx context.Context, key string, value any) error {
	s.mu.Lock()
	failModel := s.failModelWrite
	failTaskPutAt := s.failTaskPutAt
	if key == TasksKey {
		s.taskPuts++
		if failTaskPutAt > 0 && s.taskPuts >= failTaskPutAt {
			s.mu.Unlock()
			return errors.New("rollback delete write failed")
		}
	}
	s.mu.Unlock()
	if failModel != nil && strings.Contains(key, "task.") {
		return failModel
	}
	return s.Store.PutSetting(ctx, key, value)
}

type cardApplyHost struct {
	*hostSK
	allowCalls int
}

func (h *cardApplyHost) ValidateScheduleTodo(context.Context, string, *string) error   { return nil }
func (h *cardApplyHost) SelfSpace(context.Context, string) (string, bool)              { return "", true }
func (h *cardApplyHost) IsInternalScheduleCaller(context.Context, string, string) bool { return false }
func (h *cardApplyHost) SettingCardWait() time.Duration                                { return time.Minute }
func (h *cardApplyHost) WaitPreparedCard(ctx context.Context, _ proto.Interaction, op approval.Operation) (approval.Outcome, error) {
	h.allowCalls++
	allow := true
	text, err := op.Apply(ctx, proto.Resolution{Allow: &allow})
	return approval.Outcome{Text: text}, err
}

func newNotAppliedTestComponent(t *testing.T, st *modelWriteFaultStore, initial ...Task) (*Component, *cardApplyHost) {
	t.Helper()
	f := newFakeHubST().withMachine()
	f.settings = &settingsL4{Timezone: "Asia/Shanghai"}
	c := newServiceOnSK(t, f, st)
	setTasks(c, initial...)
	st.mu.Lock()
	st.taskPuts = 0
	st.mu.Unlock()
	h := &cardApplyHost{hostSK: &hostSK{}}
	c.host.(*hostST).serviceHostStub = serviceHostStub{h}
	return c, h
}

func TestCommitNewDoesNotClaimNotAppliedWhenPersisted(t *testing.T) {
	t.Run("ErrTaskSelectionsOwner keeps task persisted without ErrNotApplied", func(t *testing.T) {
		st := &modelWriteFaultStore{Store: &platformtest.MemStore{}}
		c, h := newNotAppliedTestComponent(t, st)
		st.onModelRead = func() {
			c.sched.Mu.Lock()
			for i := range c.sched.Tasks {
				c.sched.Tasks[i].PromptSelections = true
			}
			c.sched.Mu.Unlock()
		}
		_, err := c.ToolScheduleFollowup(t.Context(), "server", "", json.RawMessage(`{"title":"Check","prompt":"Check status","every":"60m","new_conversation":true,"launcher":"claude"}`))
		if h.allowCalls != 1 {
			t.Fatalf("expected 1 card apply, got %d (err=%v)", h.allowCalls, err)
		}
		if !errors.Is(err, ErrTaskSelectionsOwner) {
			t.Fatalf("err = %v, want ErrTaskSelectionsOwner", err)
		}
		if errors.Is(err, approval.ErrNotApplied) {
			t.Fatalf("post-persist ErrTaskSelectionsOwner must not wrap ErrNotApplied: %v", err)
		}
		if got := len(c.TasksView(t.Context(), nil)); got != 1 {
			t.Fatalf("persisted tasks = %d, want 1", got)
		}
	})

	t.Run("failed rollback delete keeps task persisted without ErrNotApplied", func(t *testing.T) {
		st := &modelWriteFaultStore{
			Store:          &platformtest.MemStore{},
			failModelWrite: errors.New("model store unavailable"),
		}
		c, h := newNotAppliedTestComponent(t, st)
		st.failTaskPutAt = 2 // 1st save succeeds, rollback DeleteTask save fails
		_, err := c.ToolScheduleFollowup(t.Context(), "server", "", json.RawMessage(`{"title":"Check","prompt":"Check status","every":"60m","new_conversation":true,"launcher":"claude"}`))
		if h.allowCalls != 1 {
			t.Fatalf("expected 1 card apply, got %d (err=%v)", h.allowCalls, err)
		}
		if err == nil {
			t.Fatal("expected SetTaskModel error")
		}
		if errors.Is(err, approval.ErrNotApplied) {
			t.Fatalf("failed rollback must not wrap ErrNotApplied: %v", err)
		}
		if got := len(c.TasksView(t.Context(), nil)); got != 1 {
			t.Fatalf("persisted tasks = %d, want 1", got)
		}
	})

	t.Run("clean rollback delete still wraps ErrNotApplied", func(t *testing.T) {
		st := &modelWriteFaultStore{
			Store:          &platformtest.MemStore{},
			failModelWrite: errors.New("model store unavailable"),
		}
		c, h := newNotAppliedTestComponent(t, st)
		_, err := c.ToolScheduleFollowup(t.Context(), "server", "", json.RawMessage(`{"title":"Check","prompt":"Check status","every":"60m","new_conversation":true,"launcher":"claude"}`))
		if h.allowCalls != 1 {
			t.Fatalf("expected 1 card apply, got %d (err=%v)", h.allowCalls, err)
		}
		if !errors.Is(err, approval.ErrNotApplied) {
			t.Fatalf("clean rollback err = %v, want ErrNotApplied", err)
		}
		if got := len(c.TasksView(t.Context(), nil)); got != 0 {
			t.Fatalf("tasks after clean rollback = %d, want 0", got)
		}
	})
}

func TestCommitRoutineDoesNotClaimNotAppliedWhenPersisted(t *testing.T) {
	t.Run("editing existing routine with SetTaskModel error does not wrap ErrNotApplied", func(t *testing.T) {
		existing := Task{ID: "daily", Title: "Daily", Prompt: "Old prompt", Repeat: RepeatDaily, Time: "09:00", Enabled: true}
		st := &modelWriteFaultStore{
			Store:          &platformtest.MemStore{},
			failModelWrite: errors.New("model store unavailable"),
		}
		c, h := newNotAppliedTestComponent(t, st, existing)
		_, err := c.ToolScheduleRoutine(t.Context(), "server", "", json.RawMessage(`{"id":"daily","prompt":"New prompt","launcher":"claude"}`))
		if h.allowCalls != 1 {
			t.Fatalf("expected 1 card apply, got %d (err=%v)", h.allowCalls, err)
		}
		if err == nil {
			t.Fatal("expected SetTaskModel error")
		}
		if errors.Is(err, approval.ErrNotApplied) {
			t.Fatalf("post-edit SetTaskModel error must not wrap ErrNotApplied: %v", err)
		}
		got, ok := taskByID(c, "daily")
		if !ok || got.Prompt != "New prompt" {
			t.Fatalf("routine edit was not persisted: ok=%v prompt=%q", ok, got.Prompt)
		}
	})

	t.Run("new routine with failed rollback delete does not wrap ErrNotApplied", func(t *testing.T) {
		st := &modelWriteFaultStore{
			Store:          &platformtest.MemStore{},
			failModelWrite: errors.New("model store unavailable"),
		}
		c, h := newNotAppliedTestComponent(t, st)
		st.failTaskPutAt = 2
		_, err := c.ToolScheduleRoutine(t.Context(), "server", "", json.RawMessage(`{"title":"Morning","prompt":"Check inbox","repeat":"daily","time":"09:00","launcher":"claude"}`))
		if h.allowCalls != 1 {
			t.Fatalf("expected 1 card apply, got %d (err=%v)", h.allowCalls, err)
		}
		if err == nil {
			t.Fatal("expected SetTaskModel error")
		}
		if errors.Is(err, approval.ErrNotApplied) {
			t.Fatalf("failed rollback on new routine must not wrap ErrNotApplied: %v", err)
		}
		if got := len(c.TasksView(t.Context(), nil)); got != 1 {
			t.Fatalf("persisted routines = %d, want 1", got)
		}
	})

	t.Run("new routine with clean rollback delete still wraps ErrNotApplied", func(t *testing.T) {
		st := &modelWriteFaultStore{
			Store:          &platformtest.MemStore{},
			failModelWrite: errors.New("model store unavailable"),
		}
		c, h := newNotAppliedTestComponent(t, st)
		_, err := c.ToolScheduleRoutine(t.Context(), "server", "", json.RawMessage(`{"title":"Morning","prompt":"Check inbox","repeat":"daily","time":"09:00","launcher":"claude"}`))
		if h.allowCalls != 1 {
			t.Fatalf("expected 1 card apply, got %d (err=%v)", h.allowCalls, err)
		}
		if !errors.Is(err, approval.ErrNotApplied) {
			t.Fatalf("clean rollback err = %v, want ErrNotApplied", err)
		}
		if got := len(c.TasksView(t.Context(), nil)); got != 0 {
			t.Fatalf("routines after clean rollback = %d, want 0", got)
		}
	})
}
