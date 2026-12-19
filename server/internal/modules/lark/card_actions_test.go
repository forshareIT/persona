package lark

import (
	"context"
	"encoding/json"
	"errors"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/botcard"
	"github.com/nwverse/persona/server/internal/channel"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/proto"
)

// The presses of the bot's one-shot buttons (card_actions.go): one press, one thing. The presses themselves, through the
// cards and the agents they start, are the assistant's feishu_cards_test.go.

func TestBotRestoreCardDoesNotOverwriteReplacement(t *testing.T) {
	f := newFakeHub()
	first := proto.Interaction{ID: "ix_bot_restore_occurrence", MachineID: "mac", SessionID: "s1",
		Kind: proto.IxPermission, CreatedAt: time.Now().UTC()}
	replacement := first
	replacement.CreatedAt = first.CreatedAt.Add(time.Second)
	f.answerApp(assistantwire.AppInteractions, InteractionsGet, func(json.RawMessage) (any, error) {
		return map[string]any{"ok": true, "interaction": replacement}, nil
	})
	s := newTestService(t, f)
	c := s.chat()
	b := c.fbot()
	b.mu.Lock()
	c.loadBotLocked(context.Background())
	c.keepBotCardLocked(first.ID, &botCard{MessageID: "om_replacement", Ix: replacement})
	b.mu.Unlock()
	if c.botRestoreCard(context.Background(), first.ID, botCard{MessageID: "om_first", Ix: first}) {
		t.Fatal("the earlier occurrence restored over a pending replacement")
	}
	b.mu.Lock()
	got := b.cards[first.ID]
	b.mu.Unlock()
	if got.MessageID != "om_replacement" || !got.Ix.CreatedAt.Equal(replacement.CreatedAt) {
		t.Fatalf("the earlier occurrence replaced the bot-card ledger: %+v", got)
	}
}

// pressSlotHeld reports whether message mid's button kind slot is still taken.
func pressSlotHeld(c core, mid, kind string) bool {
	b := c.fbot()
	b.mu.Lock()
	defer b.mu.Unlock()
	_, ok := b.pressAt[mid+kind]
	return ok
}

// A start that fails only after the window must not free a slot a later manual press has taken: the late failure
// callback carries the timestamp its own press stamped, and the compare-and-swap leaves the newer slot in place, so
// a third press is still swallowed instead of starting a third agent.
func TestStartCardLateFailureKeepsNewerSlot(t *testing.T) {
	s := newTestService(t, newFakeHub())
	c := s.chat()
	mid := "om_card1"

	s.setLarkTiming("start_card_window", 0) // both presses are past the window, so the second press re-stamps the slot
	now := time.Unix(1000, 0)
	s.ch().now = func() time.Time { return now } // the chat's clock: the second press comes a moment later
	_, first := c.startCardPressed(mid)
	now = now.Add(time.Millisecond)
	if blocked, second := c.startCardPressed(mid); blocked || !second.After(first) {
		t.Fatalf("second press after the window: blocked=%v second=%v first=%v, want it to take a fresh slot", blocked, second, first)
	}
	// The first start's failure arrives late; it owns the old timestamp and must not delete the newer slot.
	c.forgetStartCard(mid, first)
	if !pressSlotHeld(c, mid, "start") {
		t.Fatal("the late failure released the second press's slot")
	}
	// Inside the restored window a third press is therefore still swallowed.
	s.setLarkTiming("start_card_window", 60*time.Second)
	if blocked, _ := c.startCardPressed(mid); !blocked {
		t.Fatal("third press was not deduped: the late failure had dropped the newer slot")
	}
}

func TestAcceptActionFastSlowDedupContextAndNotes(t *testing.T) {
	type verifiedKey struct{}

	t.Run("fast_path_returns_inline_without_note", func(t *testing.T) {
		f, _ := feishuHub("ou_a", time.Unix(100, 0))
		f.answerApp(AppFeishu, FeishuText, func(json.RawMessage) (any, error) { return map[string]any{}, nil })
		s := newTestService(t, f)
		s.lang = string(i18n.En)
		var calls atomic.Int32
		s.ch().acceptAction = func(ctx context.Context, a *botcard.CardAction) (string, string) {
			calls.Add(1)
			if v, _ := ctx.Value(verifiedKey{}).(bool); !v {
				t.Errorf("fast path lost caller context value")
			}
			return "success", "Taken: " + a.Str("id")
		}

		ctx := context.WithValue(context.Background(), verifiedKey{}, true)
		var a botcard.CardAction
		a.Context.MessageID = "om_accept_fast"
		a.Action.Value = map[string]any{"a": "accept", "id": "todo_fast"}
		resp := s.chat().botCardAction(ctx, &a, "")
		if resp == nil || resp.Toast == nil || resp.Toast.Type != "success" || resp.Toast.Content != "Taken: todo_fast" {
			t.Fatalf("fast accept response = %+v, want inline success toast", resp)
		}
		if err := s.layer.Wait(context.Background()); err != nil {
			t.Fatalf("layer wait: %v", err)
		}
		if notes := f.appParams(AppFeishu, FeishuText); len(notes) != 0 {
			t.Fatalf("fast path unexpectedly sent botNote: %v", notes)
		}
		// Lock is released synchronously on fast return, so a second press runs immediately.
		resp2 := s.chat().botCardAction(ctx, &a, "")
		if resp2 == nil || resp2.Toast == nil || resp2.Toast.Type != "success" || calls.Load() != 2 {
			t.Fatalf("second press = %+v (calls=%d), want success and calls=2", resp2, calls.Load())
		}
		if err := s.layer.Wait(context.Background()); err != nil {
			t.Fatalf("layer wait: %v", err)
		}
	})

	t.Run("slow_path_returns_working_preserves_context_and_dedups", func(t *testing.T) {
		f, _ := feishuHub("ou_a", time.Unix(100, 0))
		f.answerApp(AppFeishu, FeishuText, func(json.RawMessage) (any, error) { return map[string]any{}, nil })
		s := newTestService(t, f)
		s.lang = string(i18n.En)
		s.setLarkTiming("card_answer_wait", 25*time.Millisecond)

		entered := make(chan struct{})
		release := make(chan struct{})
		var calls atomic.Int32
		var sawVerified atomic.Bool
		var sawUncanceled atomic.Bool
		var sawDeadline atomic.Bool
		s.ch().acceptAction = func(ctx context.Context, a *botcard.CardAction) (string, string) {
			id := a.Str("id")
			if id == "todo_slow" {
				if calls.Add(1) == 1 {
					if v, _ := ctx.Value(verifiedKey{}).(bool); v {
						sawVerified.Store(true)
					}
					if _, ok := ctx.Deadline(); ok {
						sawDeadline.Store(true)
					}
					close(entered)
					<-release
					if ctx.Err() == nil {
						sawUncanceled.Store(true)
					}
				}
				return "success", "Taken: " + id
			}
			return "success", "Other: " + id
		}

		parentCtx, cancelParent := context.WithCancel(context.WithValue(context.Background(), verifiedKey{}, true))
		var a botcard.CardAction
		a.Context.MessageID = "om_accept_slow"
		a.Action.Value = map[string]any{"a": "accept", "id": "todo_slow"}

		resp1 := s.chat().botCardAction(parentCtx, &a, "")
		wantWorking := i18n.T(i18n.En, "assistant-feishu_cards.working_on_it")
		if resp1 == nil || resp1.Toast == nil || resp1.Toast.Type != "info" || resp1.Toast.Content != wantWorking {
			t.Fatalf("first slow accept = %+v, want info %q", resp1, wantWorking)
		}
		<-entered
		// Cancel the caller context right after the callback returns; background worker must survive.
		cancelParent()
		// Restore a generous wait window before testing inline sibling presses so they cannot race the 25ms timer.
		s.setLarkTiming("card_answer_wait", time.Second)

		// Duplicate click on the same todoID (same message or another message) is deduped immediately.
		dupSameMsg := s.chat().botCardAction(context.Background(), &a, "")
		if dupSameMsg == nil || dupSameMsg.Toast == nil || dupSameMsg.Toast.Type != "info" || dupSameMsg.Toast.Content != wantWorking {
			t.Fatalf("duplicate press same msg = %+v, want info %q", dupSameMsg, wantWorking)
		}
		var otherCard botcard.CardAction
		otherCard.Context.MessageID = "om_briefing_copy"
		otherCard.Action.Value = map[string]any{"a": "accept", "id": "todo_slow"}
		dupOtherMsg := s.chat().botCardAction(context.Background(), &otherCard, "")
		if dupOtherMsg == nil || dupOtherMsg.Toast == nil || dupOtherMsg.Toast.Type != "info" || dupOtherMsg.Toast.Content != wantWorking {
			t.Fatalf("duplicate press same todo other msg = %+v, want info %q", dupOtherMsg, wantWorking)
		}
		if calls.Load() != 1 {
			t.Fatalf("duplicate presses re-entered AcceptAction, calls=%d", calls.Load())
		}

		// A distinct todo on the same card message (e.g. another button on a briefing card) is NOT blocked.
		var sibling botcard.CardAction
		sibling.Context.MessageID = "om_accept_slow"
		sibling.Action.Value = map[string]any{"a": "accept", "id": "todo_other"}
		respSibling := s.chat().botCardAction(context.Background(), &sibling, "")
		if respSibling == nil || respSibling.Toast == nil || respSibling.Toast.Type != "success" || respSibling.Toast.Content != "Other: todo_other" {
			t.Fatalf("distinct todo on same message = %+v, want success Other: todo_other", respSibling)
		}

		close(release)
		if err := s.layer.Wait(context.Background()); err != nil {
			t.Fatalf("layer wait: %v", err)
		}
		if !sawVerified.Load() || !sawUncanceled.Load() || !sawDeadline.Load() {
			t.Fatalf("background ctx flags: verified=%v uncanceled=%v deadline=%v", sawVerified.Load(), sawUncanceled.Load(), sawDeadline.Load())
		}
		// Ordinary individual card success updates the card in place and should not spam botNote.
		if notes := f.appParams(AppFeishu, FeishuText); len(notes) != 0 {
			t.Fatalf("ordinary slow success unexpectedly sent botNote: %v", notes)
		}

		// After completion, the lock is released and a subsequent press runs again.
		respAfter := s.chat().botCardAction(context.Background(), &a, "")
		if respAfter == nil || respAfter.Toast == nil || respAfter.Toast.Type != "success" || calls.Load() != 2 {
			t.Fatalf("press after completion = %+v (calls=%d), want success and calls=2", respAfter, calls.Load())
		}
		if err := s.layer.Wait(context.Background()); err != nil {
			t.Fatalf("layer wait: %v", err)
		}
	})

	t.Run("slow_path_dedups_by_message_id_when_todo_id_empty", func(t *testing.T) {
		f, _ := feishuHub("ou_a", time.Unix(100, 0))
		s := newTestService(t, f)
		s.lang = string(i18n.En)
		s.setLarkTiming("card_answer_wait", 20*time.Millisecond)

		entered := make(chan struct{})
		release := make(chan struct{})
		var calls atomic.Int32
		s.ch().acceptAction = func(context.Context, *botcard.CardAction) (string, string) {
			if calls.Add(1) == 1 {
				close(entered)
				<-release
			}
			return "success", "ok"
		}

		var a botcard.CardAction
		a.Context.MessageID = "om_no_todo_id"
		a.Action.Value = map[string]any{"a": "accept"}
		resp1 := s.chat().botCardAction(context.Background(), &a, "")
		if resp1 == nil || resp1.Toast == nil || resp1.Toast.Type != "info" {
			t.Fatalf("first press = %+v, want info toast", resp1)
		}
		<-entered
		resp2 := s.chat().botCardAction(context.Background(), &a, "")
		if resp2 == nil || resp2.Toast == nil || resp2.Toast.Type != "info" || calls.Load() != 1 {
			t.Fatalf("concurrent fallback mid press = %+v (calls=%d), want deduped with calls=1", resp2, calls.Load())
		}
		close(release)
		if err := s.layer.Wait(context.Background()); err != nil {
			t.Fatalf("layer wait: %v", err)
		}
	})

	t.Run("slow_path_error_briefing_explain_first_and_abnormal_exit_send_bot_note", func(t *testing.T) {
		f, _ := feishuHub("ou_a", time.Unix(100, 0))
		var noteMu sync.Mutex
		type sentNote struct{ chatID, replyTo, text string }
		var notes []sentNote
		f.answerApp(AppFeishu, FeishuText, func(raw json.RawMessage) (any, error) {
			var p struct {
				ChatID  string `json:"chat_id"`
				ReplyTo string `json:"reply_to"`
				Text    string `json:"text"`
			}
			_ = json.Unmarshal(raw, &p)
			noteMu.Lock()
			notes = append(notes, sentNote{chatID: p.ChatID, replyTo: p.ReplyTo, text: p.Text})
			noteMu.Unlock()
			return map[string]any{}, nil
		})
		s := newTestService(t, f)
		s.lang = string(i18n.En)
		s.setLarkTiming("card_answer_wait", 20*time.Millisecond)

		releaseErr := make(chan struct{})
		releaseBrief := make(chan struct{})
		releaseExplain := make(chan struct{})
		releaseAbort := make(chan struct{})
		s.ch().acceptAction = func(_ context.Context, a *botcard.CardAction) (string, string) {
			switch a.Str("id") {
			case "todo_err":
				<-releaseErr
				return "error", "Not taken: agent unreachable"
			case "todo_brief":
				<-releaseBrief
				return "success", "Verified"
			case "todo_explain":
				<-releaseExplain
				return "success", "Asked supervisor to explain first"
			case "todo_abort":
				<-releaseAbort
				runtime.Goexit()
			}
			return "success", "ok"
		}

		var aErr, aBrief, aExplain, aAbort botcard.CardAction
		aErr.Context.ChatID = "oc_group_err"
		aErr.Context.MessageID = "om_err"
		aErr.Action.Value = map[string]any{"a": "accept", "id": "todo_err"}
		aBrief.Context.MessageID = "om_brief"
		aBrief.Action.Value = map[string]any{"a": "accept", "id": "todo_brief", "asked_at": "2026-12-01T00:00:00Z"}
		aExplain.Context.MessageID = "om_explain"
		aExplain.Action.Value = map[string]any{"a": "accept", "id": "todo_explain", "resp": "explain_first"}
		aAbort.Context.MessageID = "om_abort"
		aAbort.Action.Value = map[string]any{"a": "accept", "id": "todo_abort"}

		wantWorking := i18n.T(i18n.En, "assistant-feishu_cards.working_on_it")
		for _, a := range []*botcard.CardAction{&aErr, &aBrief, &aExplain, &aAbort} {
			resp := s.chat().botCardAction(context.Background(), a, "")
			if resp == nil || resp.Toast == nil || resp.Toast.Type != "info" || resp.Toast.Content != wantWorking {
				t.Fatalf("slow press %s = %+v, want info %q", a.Str("id"), resp, wantWorking)
			}
		}

		close(releaseErr)
		close(releaseBrief)
		close(releaseExplain)
		close(releaseAbort)
		if err := s.layer.Wait(context.Background()); err != nil {
			t.Fatalf("layer wait: %v", err)
		}

		noteMu.Lock()
		got := map[string]sentNote{}
		for _, n := range notes {
			got[n.replyTo] = n
		}
		noteMu.Unlock()

		if got["om_err"].text != "Not taken: agent unreachable" || got["om_err"].chatID != "oc_group_err" {
			t.Errorf("error slow-path note = %+v, want chat_id=oc_group_err text=%q", got["om_err"], "Not taken: agent unreachable")
		}
		if got["om_brief"].text != "Verified" {
			t.Errorf("briefing slow-path note = %+v, want %q", got["om_brief"], "Verified")
		}
		if got["om_explain"].text != "Asked supervisor to explain first" {
			t.Errorf("explain_first slow-path note = %+v, want %q", got["om_explain"], "Asked supervisor to explain first")
		}
		wantUnavail := i18n.T(i18n.En, "http-status.unavailable")
		if got["om_abort"].text != wantUnavail {
			t.Errorf("abnormal exit slow-path note = %+v, want %q", got["om_abort"], wantUnavail)
		}

		// Slot after abnormal exit must be released so a retry succeeds immediately.
		s.setLarkTiming("card_answer_wait", time.Second)
		s.ch().acceptAction = func(context.Context, *botcard.CardAction) (string, string) {
			return "success", "Recovered"
		}
		retry := s.chat().botCardAction(context.Background(), &aAbort, "")
		if retry == nil || retry.Toast == nil || retry.Toast.Type != "success" || retry.Toast.Content != "Recovered" {
			t.Fatalf("retry after abnormal exit = %+v, want success Recovered", retry)
		}
		if err := s.layer.Wait(context.Background()); err != nil {
			t.Fatalf("layer wait: %v", err)
		}
	})

	t.Run("tight_caller_deadline_hands_off_before_card_answer_wait", func(t *testing.T) {
		f, _ := feishuHub("ou_a", time.Unix(100, 0))
		s := newTestService(t, f)
		s.lang = string(i18n.En)
		s.setLarkTiming("card_answer_wait", 10*time.Second)

		release := make(chan struct{})
		var ranUncanceled atomic.Bool
		s.ch().acceptAction = func(ctx context.Context, _ *botcard.CardAction) (string, string) {
			<-release
			if ctx.Err() == nil && ctx.Value(verifiedKey{}) == true {
				ranUncanceled.Store(true)
			}
			return "success", "Done"
		}

		ctx, cancel := context.WithTimeout(context.WithValue(context.Background(), verifiedKey{}, true), 30*time.Millisecond)
		defer cancel()
		var a botcard.CardAction
		a.Context.MessageID = "om_tight"
		a.Action.Value = map[string]any{"a": "accept", "id": "todo_tight"}

		start := time.Now()
		resp := s.chat().botCardAction(ctx, &a, "")
		elapsed := time.Since(start)
		wantWorking := i18n.T(i18n.En, "assistant-feishu_cards.working_on_it")
		if resp == nil || resp.Toast == nil || resp.Toast.Type != "info" || resp.Toast.Content != wantWorking {
			t.Fatalf("tight deadline press = %+v, want info %q", resp, wantWorking)
		}
		if elapsed > time.Second {
			t.Fatalf("tight deadline press waited %v instead of handing off on ctx.Done()", elapsed)
		}
		close(release)
		if err := s.layer.Wait(context.Background()); err != nil {
			t.Fatalf("layer wait: %v", err)
		}
		if !ranUncanceled.Load() {
			t.Fatal("background accept lost context value or was canceled with caller ctx")
		}
	})
}

func TestStopActionSlowPathReturnsWorkingAndNotesError(t *testing.T) {
	t.Run("error_notes_in_card_chat_and_dedups", func(t *testing.T) {
		f, _ := feishuHub("ou_a", time.Unix(100, 0))
		f.answerApp(AppFeishu, FeishuStatusGet, func(json.RawMessage) (any, error) {
			return FeishuStatus{Ready: true, Enabled: true, Owner: "ou_a", PairedAt: time.Unix(100, 0),
				Features: FeishuFeatures{Main: true, Agents: true}}, nil
		})
		var noteMu sync.Mutex
		var gotChatID, gotReplyTo, gotNote string
		f.answerApp(AppFeishu, FeishuText, func(raw json.RawMessage) (any, error) {
			var p struct {
				ChatID  string `json:"chat_id"`
				ReplyTo string `json:"reply_to"`
				Text    string `json:"text"`
			}
			_ = json.Unmarshal(raw, &p)
			noteMu.Lock()
			gotChatID, gotReplyTo, gotNote = p.ChatID, p.ReplyTo, p.Text
			noteMu.Unlock()
			return map[string]any{}, nil
		})
		s := newTestService(t, f)
		s.lang = string(i18n.En)
		s.setLarkTiming("card_answer_wait", 25*time.Millisecond)

		entered := make(chan struct{})
		release := make(chan struct{})
		var calls atomic.Int32
		s.ch().findInterrupt = func(func(*channel.Run) bool) func(proto.Session, func(string) string) {
			return func(_ proto.Session, interrupt func(string) string) {
				interrupt("")
			}
		}
		s.ch().interrupt = func(ctx context.Context, _ assistantwire.ChatResolved) (string, string) {
			if calls.Add(1) == 1 {
				close(entered)
				<-release
			}
			if ctx.Err() != nil {
				t.Errorf("background stop ctx canceled: %v", ctx.Err())
			}
			return "error", "Couldn't stop: node busy"
		}

		var a botcard.CardAction
		a.Context.ChatID = "oc_topic_group"
		a.Context.MessageID = "om_stop_slow"
		a.Action.Value = map[string]any{"a": "stop", "k": targetAgent, "m": "mac", "s": "sess1"}

		wantWorking := i18n.T(i18n.En, "assistant-feishu_cards.working_on_it")
		resp1 := s.chat().botCardAction(context.Background(), &a, "")
		if resp1 == nil || resp1.Toast == nil || resp1.Toast.Type != "info" || resp1.Toast.Content != wantWorking {
			t.Fatalf("slow stop = %+v, want info %q", resp1, wantWorking)
		}
		<-entered
		// Concurrent stop press on the same progress card is deduped immediately.
		resp2 := s.chat().botCardAction(context.Background(), &a, "")
		if resp2 == nil || resp2.Toast == nil || resp2.Toast.Type != "info" || resp2.Toast.Content != wantWorking || calls.Load() != 1 {
			t.Fatalf("duplicate stop press = %+v (calls=%d), want deduped with calls=1", resp2, calls.Load())
		}

		close(release)
		if err := s.layer.Wait(context.Background()); err != nil {
			t.Fatalf("layer wait: %v", err)
		}
		noteMu.Lock()
		chatID, replyTo, note := gotChatID, gotReplyTo, gotNote
		noteMu.Unlock()
		if chatID != "oc_topic_group" || replyTo != "om_stop_slow" || note != "Couldn't stop: node busy" {
			t.Fatalf("slow stop error note = (chat=%q reply_to=%q text=%q), want (oc_topic_group, om_stop_slow, Couldn't stop: node busy)", chatID, replyTo, note)
		}
	})

	t.Run("success_does_not_send_bot_note", func(t *testing.T) {
		f, _ := feishuHub("ou_a", time.Unix(100, 0))
		f.answerApp(AppFeishu, FeishuStatusGet, func(json.RawMessage) (any, error) {
			return FeishuStatus{Ready: true, Enabled: true, Owner: "ou_a", PairedAt: time.Unix(100, 0),
				Features: FeishuFeatures{Main: true, Agents: true}}, nil
		})
		f.answerApp(AppFeishu, FeishuText, func(json.RawMessage) (any, error) { return map[string]any{}, nil })
		s := newTestService(t, f)
		s.lang = string(i18n.En)
		s.setLarkTiming("card_answer_wait", 20*time.Millisecond)

		entered := make(chan struct{})
		release := make(chan struct{})
		s.ch().findInterrupt = func(func(*channel.Run) bool) func(proto.Session, func(string) string) {
			return func(_ proto.Session, interrupt func(string) string) {
				interrupt("")
			}
		}
		s.ch().interrupt = func(context.Context, assistantwire.ChatResolved) (string, string) {
			close(entered)
			<-release
			return "success", "Stopped"
		}

		var a botcard.CardAction
		a.Context.ChatID = "oc_topic_group"
		a.Context.MessageID = "om_stop_ok"
		a.Action.Value = map[string]any{"a": "stop", "k": targetAgent, "m": "mac", "s": "sess1"}

		wantWorking := i18n.T(i18n.En, "assistant-feishu_cards.working_on_it")
		resp := s.chat().botCardAction(context.Background(), &a, "")
		if resp == nil || resp.Toast == nil || resp.Toast.Type != "info" || resp.Toast.Content != wantWorking {
			t.Fatalf("slow stop success = %+v, want info %q", resp, wantWorking)
		}
		<-entered
		close(release)
		if err := s.layer.Wait(context.Background()); err != nil {
			t.Fatalf("layer wait: %v", err)
		}
		if notes := f.appParams(AppFeishu, FeishuText); len(notes) != 0 {
			t.Fatalf("slow stop success unexpectedly sent botNote: %v", notes)
		}
	})
}

func TestQueuedCodexAnswerKeepsCardUntilTerminalReceipt(t *testing.T) {
	ix := proto.Interaction{ID: "cxq_example", MachineID: "computer", SessionID: "session", Kind: proto.IxQuestion, CanQueueAnswer: true, CreatedAt: time.Now().UTC(), Questions: []proto.Question{{Question: "Colour?", Options: []proto.QuestionOption{{Label: "Blue"}, {Label: "Green"}}}}}
	for _, entry := range []string{"button", "form", "topic"} {
		t.Run(entry, func(t *testing.T) {
			s, c := setupCardActionTest(t, i18n.En, ix)
			s.ch().answerStatus = assistantwire.InteractionResolveStatusQueued
			ctx := context.Background()
			if entry == "topic" {
				if !c.botAnswerQuestion(ctx, "reply", "Green", "owner", "om_card_1", "") {
					t.Fatal("topic reply was lost")
				}
			} else {
				values := map[string]any{"a": "ix", "id": ix.ID, "created_at": ix.CreatedAt.Format(time.RFC3339Nano), "v": "Green", "q": "0"}
				var form map[string]any
				if entry == "form" {
					values = map[string]any{"a": "ix", "id": ix.ID, "form": "1", "created_at": ix.CreatedAt.Format(time.RFC3339Nano)}
					form = map[string]any{"q0": "Green"}
				}
				resp, err := c.FeishuAction(ctx, FeishuAction{Event: makeCardActionEvent(t, values, form), Action: "owner"})
				if err != nil || resp == nil || resp.Toast == nil || resp.Toast.Type != "info" || resp.Card != nil {
					t.Fatalf("queue response closed card: %+v, %v", resp, err)
				}
			}
			got := s.ch().resolved
			if len(got) != 1 || got[0].r.Answers["Colour?"] != "Green" || got[0].expected == nil || !got[0].expected.Equal(ix.CreatedAt) {
				t.Fatalf("wrong selection or occurrence: %+v", got)
			}
			c.book(ctx, func(b chatBook) {
				if card, ok := b.Card(ix.ID); !ok || card.MessageID != "om_card_1" {
					t.Fatal("lost the original card while queued")
				}
			})
			c.feishuInteractionDone(ix, "Green")
			c.book(ctx, func(b chatBook) {
				if _, ok := b.Card(ix.ID); ok {
					t.Fatal("delivered answer still pending")
				}
			})
		})
	}
}

func TestSubmitQuestionFromCardRespectsCtxCancelAndChatID(t *testing.T) {
	ix := proto.Interaction{ID: "cxq_ctx_cancel", MachineID: "computer", SessionID: "session", Kind: proto.IxQuestion, CanQueueAnswer: true, CreatedAt: time.Now().UTC(), Questions: []proto.Question{{Question: "Colour?", Options: []proto.QuestionOption{{Label: "Blue"}}}}}
	f, _ := feishuHub("ou_a", time.Unix(100, 0))
	f.answerApp(AppFeishu, FeishuText, func(json.RawMessage) (any, error) { return map[string]any{}, nil })
	s := newTestService(t, f)
	s.lang = string(i18n.En)
	s.setLarkTiming("card_answer_wait", 10*time.Second)
	entered := make(chan struct{})
	release := make(chan struct{})
	s.ch().answer = func(string, proto.Resolution) (bool, error) {
		close(entered)
		<-release
		return false, i18n.Err("assistant-codex_delivery.unconfirmed")
	}
	c := s.chat()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan *botcard.CardResponse, 1)
	go func() {
		done <- c.submitQuestionFromCard(ctx, ix, proto.Resolution{Answers: map[string]string{"Colour?": "Blue"}}, "answer", feishuTarget{ChatID: "oc_group_123"}, "om_card_9")
	}()
	<-entered
	cancel()
	resp := <-done
	if resp == nil || resp.Toast == nil || resp.Toast.Type != "info" {
		t.Fatalf("expected working_on_it info toast on ctx cancel, got %+v", resp)
	}
	close(release)
	if err := s.layer.Wait(context.Background()); err != nil {
		t.Fatalf("layer wait: %v", err)
	}
	notes := f.appParams(AppFeishu, FeishuText)
	if len(notes) != 1 {
		t.Fatalf("expected 1 late error note, got %d: %+v", len(notes), notes)
	}
	if got, _ := notes[0]["chat_id"].(string); got != "oc_group_123" {
		t.Fatalf("late error note chat_id = %q, want oc_group_123", got)
	}
}

func TestCardActionNonAppliedReceiptsSeparateACKFromOutcome(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	ix := proto.Interaction{
		ID:        "ix_msg_send_stale",
		MachineID: "server",
		SessionID: "s1",
		Kind:      proto.IxPermission,
		ToolName:  "message_send",
		Summary:   "Send update to group",
		CreatedAt: now,
	}
	cases := []struct {
		name      string
		lang      i18n.Lang
		status    assistantwire.InteractionResolveStatus
		reason    assistantwire.InteractionResolveReason
		wantToast string
		wantText  string
		wantCheck bool
	}{
		{
			name:      "stale_zh",
			lang:      i18n.ZhHans,
			status:    assistantwire.InteractionResolveStatusCancelled,
			reason:    assistantwire.InteractionResolveReasonStale,
			wantToast: "warning",
			wantText:  "未执行（审批已失效）",
			wantCheck: false,
		},
		{
			name:      "not_applied_en",
			lang:      i18n.En,
			status:    assistantwire.InteractionResolveStatusCancelled,
			reason:    assistantwire.InteractionResolveReasonNotApplied,
			wantToast: "warning",
			wantText:  "Not applied",
			wantCheck: false,
		},
		{
			name:      "caller_gone_ja",
			lang:      i18n.Ja,
			status:    assistantwire.InteractionResolveStatusCancelled,
			reason:    assistantwire.InteractionResolveReasonCallerGone,
			wantToast: "warning",
			wantText:  "未実行（呼び出し元の待機が終了しました）",
			wantCheck: false,
		},
		{
			name:      "expired_en",
			lang:      i18n.En,
			status:    assistantwire.InteractionResolveStatusExpired,
			wantToast: "warning",
			wantText:  "This card has expired",
			wantCheck: false,
		},
		{
			name:      "cancelled_zh",
			lang:      i18n.ZhHans,
			status:    assistantwire.InteractionResolveStatusCancelled,
			wantToast: "warning",
			wantText:  "这张卡片已经撤回了",
			wantCheck: false,
		},
		{
			name:      "resolved_elsewhere_en",
			lang:      i18n.En,
			status:    assistantwire.InteractionResolveStatusResolved,
			wantToast: "info",
			wantText:  "Already handled",
			wantCheck: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeHub()
			var ended atomic.Bool
			f.answerApp(assistantwire.AppInteractions, InteractionsGet, func(json.RawMessage) (any, error) {
				if ended.Load() {
					return map[string]any{"ok": false, "status": string(tc.status)}, nil
				}
				return map[string]any{"ok": true, "interaction": ix}, nil
			})
			s := newTestService(t, f)
			s.lang = string(tc.lang)
			s.ch().answerStatus = tc.status
			s.ch().answerReason = tc.reason
			s.ch().answer = func(string, proto.Resolution) (bool, error) {
				ended.Store(true)
				return false, nil
			}
			c := s.chat()
			b := c.fbot()
			b.mu.Lock()
			c.loadBotLocked(context.Background())
			c.keepBotCardLocked(ix.ID, &botCard{MessageID: "om_card_1", Ix: ix})
			b.mu.Unlock()

			values := map[string]any{"a": "ix", "id": ix.ID, "allow": "1", "created_at": now.Format(time.RFC3339Nano)}
			resp, err := c.FeishuAction(context.Background(), FeishuAction{Event: makeCardActionEvent(t, values, nil), Action: "owner"})
			if err != nil {
				t.Fatalf("platform callback must return nil error (200 ACK), got %v", err)
			}
			if resp == nil || resp.Toast == nil {
				t.Fatalf("expected non-nil CardResponse with toast, got %+v", resp)
			}
			if resp.Toast.Type != tc.wantToast || resp.Toast.Type == "success" {
				t.Fatalf("toast type = %q, want %q (never success)", resp.Toast.Type, tc.wantToast)
			}
			if resp.Toast.Content != tc.wantText {
				t.Fatalf("toast content = %q, want %q", resp.Toast.Content, tc.wantText)
			}
			if strings.Contains(resp.Toast.Content, "Allowed") || strings.Contains(resp.Toast.Content, "已允许") {
				t.Fatalf("non-applied toast falsely claimed allow: %q", resp.Toast.Content)
			}
			if resp.Card == nil {
				t.Fatal("expected updated closed card in callback response")
			}
			cardJSON, _ := json.Marshal(resp.Card)
			js := string(cardJSON)
			if strings.Contains(js, "Allowed") || strings.Contains(js, "已允许") {
				t.Fatalf("closed card falsely claimed allow: %s", js)
			}
			if hasCheck := strings.Contains(js, "✓"); hasCheck != tc.wantCheck {
				t.Fatalf("closed card checkmark = %v, want %v; card=%s", hasCheck, tc.wantCheck, js)
			}
			if !tc.wantCheck && !strings.Contains(js, tc.wantText) {
				t.Fatalf("closed card missing non-applied text %q: %s", tc.wantText, js)
			}
		})
	}
}

func TestCardActionAsyncTimeoutNonAppliedOutcomeAndFallbackNote(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	ix := proto.Interaction{
		ID:        "ix_async_stale",
		MachineID: "server",
		SessionID: "s1",
		Kind:      proto.IxPermission,
		ToolName:  "message_send",
		Summary:   "Send async update",
		CreatedAt: now,
	}
	for _, failCardUpdate := range []bool{false, true} {
		name := "update_card_ok"
		if failCardUpdate {
			name = "update_card_fallback_note"
		}
		t.Run(name, func(t *testing.T) {
			f := newFakeHub()
			var ended atomic.Bool
			f.answerApp(assistantwire.AppInteractions, InteractionsGet, func(json.RawMessage) (any, error) {
				if ended.Load() {
					return map[string]any{"ok": false, "status": "cancelled"}, nil
				}
				return map[string]any{"ok": true, "interaction": ix}, nil
			})
			f.answerApp(AppFeishu, FeishuUpdateCard, func(json.RawMessage) (any, error) {
				if failCardUpdate {
					return nil, errors.New("card edit failed")
				}
				return map[string]any{}, nil
			})
			f.answerApp(AppFeishu, FeishuText, func(json.RawMessage) (any, error) { return map[string]any{}, nil })
			s := newTestService(t, f)
			s.lang = string(i18n.ZhHans)
			s.setLarkTiming("card_answer_wait", 5*time.Millisecond)
			s.ch().answerStatus = assistantwire.InteractionResolveStatusCancelled
			s.ch().answerReason = assistantwire.InteractionResolveReasonStale
			release := make(chan struct{})
			s.ch().answer = func(string, proto.Resolution) (bool, error) {
				<-release
				ended.Store(true)
				return false, nil
			}
			c := s.chat()
			b := c.fbot()
			b.mu.Lock()
			c.loadBotLocked(context.Background())
			c.keepBotCardLocked(ix.ID, &botCard{MessageID: "om_card_async", Ix: ix})
			b.mu.Unlock()

			values := map[string]any{"a": "ix", "id": ix.ID, "allow": "1", "created_at": now.Format(time.RFC3339Nano)}
			resp, err := c.FeishuAction(context.Background(), FeishuAction{Event: makeCardActionEvent(t, values, nil), Action: "owner"})
			if err != nil || resp == nil || resp.Toast == nil || resp.Toast.Type != "info" {
				t.Fatalf("async timeout ACK = (%+v, %v), want info working_on_it toast", resp, err)
			}
			close(release)
			if err := s.layer.Wait(context.Background()); err != nil {
				t.Fatalf("layer wait: %v", err)
			}
			updates := f.appParams(AppFeishu, FeishuUpdateCard)
			if len(updates) == 0 {
				t.Fatal("expected async card update")
			}
			cardStr, _ := updates[0]["card"].(string)
			if strings.Contains(cardStr, "✓") || strings.Contains(cardStr, "已允许") || !strings.Contains(cardStr, "未执行（审批已失效）") {
				t.Fatalf("async stale closed card = %s", cardStr)
			}
			if failCardUpdate {
				notes := f.appParams(AppFeishu, FeishuText)
				if len(notes) == 0 {
					t.Fatal("expected fallback note when card update failed")
				}
				txt, _ := notes[0]["text"].(string)
				if strings.Contains(txt, "✓") || txt != "未执行（审批已失效）" {
					t.Fatalf("fallback note = %q, want %q without checkmark", txt, "未执行（审批已失效）")
				}
			}
		})
	}
}

func TestTextAnswerNonAppliedReceiptUsesTruthfulEndedText(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	ix := proto.Interaction{
		ID:        "ix_text_stale",
		MachineID: "server",
		SessionID: "s1",
		Kind:      proto.IxQuestion,
		CreatedAt: now,
		Questions: []proto.Question{{Question: "Proceed?", Options: []proto.QuestionOption{{Label: "Yes"}}}},
	}
	f := newFakeHub()
	f.answerApp(assistantwire.AppInteractions, InteractionsGet, func(json.RawMessage) (any, error) {
		return map[string]any{"ok": true, "interaction": ix}, nil
	})
	f.answerApp(AppFeishu, FeishuUpdateCard, func(json.RawMessage) (any, error) { return map[string]any{}, nil })
	f.answerApp(AppFeishu, FeishuText, func(json.RawMessage) (any, error) { return map[string]any{}, nil })
	s := newTestService(t, f)
	s.lang = string(i18n.En)
	s.ch().answerStatus = assistantwire.InteractionResolveStatusCancelled
	s.ch().answerReason = assistantwire.InteractionResolveReasonStale
	s.ch().answer = func(string, proto.Resolution) (bool, error) { return false, nil }
	c := s.chat()
	b := c.fbot()
	b.mu.Lock()
	c.loadBotLocked(context.Background())
	c.keepBotCardLocked(ix.ID, &botCard{MessageID: "om_q_card", Ix: ix})
	b.mu.Unlock()

	if !c.botAnswerQuestion(context.Background(), "om_reply", "Yes", "owner", "om_q_card", "") {
		t.Fatal("expected typed answer to be handled")
	}
	updates := f.appParams(AppFeishu, FeishuUpdateCard)
	if len(updates) != 1 {
		t.Fatalf("expected 1 card update, got %d", len(updates))
	}
	cardStr, _ := updates[0]["card"].(string)
	if strings.Contains(cardStr, "✓") || !strings.Contains(cardStr, "Not applied (request is no longer current)") {
		t.Fatalf("stale typed-answer closed card = %s", cardStr)
	}
	notes := f.appParams(AppFeishu, FeishuText)
	if len(notes) != 1 {
		t.Fatalf("expected 1 reply note, got %d", len(notes))
	}
	if txt, _ := notes[0]["text"].(string); txt != "Not applied (request is no longer current)" {
		t.Fatalf("stale typed-answer note = %q", txt)
	}
}

func TestFinalStatusIncludesStaleAndFailed(t *testing.T) {
	for _, st := range []string{"resolved", "dismissed", "expired", "cancelled", "stale", "failed"} {
		if !finalStatus(st) {
			t.Errorf("finalStatus(%q) = false, want true", st)
		}
	}
	for _, st := range []string{"", "pending", "queued"} {
		if finalStatus(st) {
			t.Errorf("finalStatus(%q) = true, want false", st)
		}
	}
}

func TestPostFinishInteractionsGetPreservesReasonWithoutCheckmark(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	ix := proto.Interaction{
		ID:        "ix_post_finish_reason",
		MachineID: "server",
		SessionID: "s1",
		Kind:      proto.IxPermission,
		ToolName:  "message_send",
		Summary:   "Send update",
		CreatedAt: now,
	}
	for _, tc := range []struct {
		reason   string
		wantText string
	}{
		{"stale", "未执行（审批已失效）"},
		{"not_applied", "未执行"},
		{"caller_gone", "未执行（发起方已停止等待）"},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			f := newFakeHub()
			f.answerApp(assistantwire.AppInteractions, InteractionsGet, func(json.RawMessage) (any, error) {
				return map[string]any{"ok": false, "status": "cancelled", "reason": tc.reason}, nil
			})
			s := newTestService(t, f)
			s.lang = string(i18n.ZhHans)
			c := s.chat()
			b := c.fbot()
			b.mu.Lock()
			c.loadBotLocked(context.Background())
			c.keepBotCardLocked(ix.ID, &botCard{MessageID: "om_post_finish", Ix: ix})
			b.mu.Unlock()

			values := map[string]any{"a": "ix", "id": ix.ID, "allow": "1", "created_at": now.Format(time.RFC3339Nano)}
			resp, err := c.FeishuAction(context.Background(), FeishuAction{Event: makeCardActionEvent(t, values, nil), Action: "owner"})
			if err != nil || resp == nil || resp.Toast == nil || resp.Card == nil {
				t.Fatalf("FeishuAction = (%+v, %v)", resp, err)
			}
			if resp.Toast.Type != "warning" || resp.Toast.Content != tc.wantText {
				t.Fatalf("toast = %+v, want warning / %q", resp.Toast, tc.wantText)
			}
			rawCard, _ := json.Marshal(resp.Card.Data)
			cardStr := string(rawCard)
			if strings.Contains(cardStr, "✓") || strings.Contains(cardStr, "已允许") || strings.Contains(cardStr, "已忽略") || !strings.Contains(cardStr, tc.wantText) {
				t.Fatalf("closed card = %s, want %q without checkmark or dismissed", cardStr, tc.wantText)
			}
		})
	}
}

func TestCallerGoneAskEndedRendersWithoutCheckmarkOrDismissed(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	ix := proto.Interaction{
		ID:        "ix_caller_gone_ended",
		MachineID: "server",
		SessionID: "s1",
		Kind:      proto.IxPermission,
		ToolName:  "message_send",
		Summary:   "Send update",
		CreatedAt: now,
	}
	f := newFakeHub()
	f.answerApp(AppFeishu, FeishuUpdateCard, func(json.RawMessage) (any, error) { return map[string]any{}, nil })
	s := newTestService(t, f)
	s.lang = string(i18n.ZhHans)
	c := s.chat()
	b := c.fbot()
	b.mu.Lock()
	c.loadBotLocked(context.Background())
	c.keepBotCardLocked(ix.ID, &botCard{MessageID: "om_caller_gone", Ix: ix})
	b.mu.Unlock()

	how := i18n.T(i18n.ZhHans, "assistant-answered.ended_caller_gone")
	s.layer.AskEnded(ix, how, false)
	if err := s.layer.Wait(context.Background()); err != nil {
		t.Fatalf("layer wait: %v", err)
	}
	updates := f.appParams(AppFeishu, FeishuUpdateCard)
	if len(updates) != 1 {
		t.Fatalf("expected 1 card update, got %d", len(updates))
	}
	cardStr, _ := updates[0]["card"].(string)
	if strings.Contains(cardStr, "✓") || strings.Contains(cardStr, "已忽略") || !strings.Contains(cardStr, "未执行（发起方已停止等待）") {
		t.Fatalf("caller_gone AskEnded card = %s", cardStr)
	}
}
