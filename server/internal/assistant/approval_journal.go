package assistant

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	approvalops "github.com/nwverse/persona/server/internal/approval"
	"github.com/nwverse/persona/server/internal/assistant/approvaldurable"
	"github.com/nwverse/persona/server/internal/assistant/cardpolicy"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/prompts"
	"github.com/nwverse/persona/server/internal/proto"
)

const approvalRestartCancelledText = prompts.ApprovalRestartCancelledText

var (
	errApprovalConversationGone = errors.New("the originating conversation no longer exists")
	// errApprovalExecutionUncertain distinguishes a durable interrupted/unknown
	// apply from an operation that is known not to have started. A restored owner
	// claim must never turn the former into a confident cancellation or run it again.
	// It is the durable approvals' own error (internal/assistant/approvaldurable), which their claim wraps.
	errApprovalExecutionUncertain = approvaldurable.ErrExecutionUncertain
)

// safeInteractionSummary is the root's one-line forwarder of the pure summary
// rule that moved to cardpolicy.SafeInteractionSummary (#34788).
func safeInteractionSummary(ix proto.Interaction) string {
	return cardpolicy.SafeInteractionSummary(ix)
}

// approvalResultText always names the literal interaction ID and says that the
// original card is no longer waiting, including when execution is uncertain.
// The wording rule lives in cardpolicy (#34788); this is the root forwarder.
func approvalResultText(id, status, text string) string {
	return cardpolicy.ApprovalResultText(id, status, text)
}

func approvalResultTextWithSummary(id, status, summary, text string) string {
	return cardpolicy.ApprovalResultTextWithSummary(id, status, summary, text)
}

func questionInvalidationResultText(id, summary string) string {
	return cardpolicy.QuestionInvalidationText(id, summary)
}

func recoveredTerminalJournalStatus(ix proto.Interaction, status string, resolution *proto.Resolution) string {
	return cardpolicy.RecoveredTerminalStatus(ix, status, resolution)
}

// loadApprovalJournalLocked reads the durable journal into the shared book. The
// book owns persistence and the entry rules; this root helper keeps the
// scheduler gate that a waiting entry makes startup recovery active.
func (s *Service) loadApprovalJournalLocked(ctx context.Context) bool {
	b := &s.approvals
	if b.journal.Loaded() {
		return true
	}
	if err := b.journal.Load(ctx, s.store()); err != nil {
		s.logf("load approval clarification journal: %v", err)
		return false
	}
	// Reconnect may load the journal before the scheduler. Gate result delivery
	// before an owner can claim a restored command or durable prepared card from this batch.
	b.recovering = b.recovering || slices.ContainsFunc(b.journal.List(), approvaldurable.JournalEntry.UnansweredWaiting)
	return true
}

func (s *Service) saveApprovalJournalLocked(ctx context.Context) error {
	return s.approvals.journal.Save(ctx, s.store())
}

func (s *Service) approvalJournalRecord(ctx context.Context, ix proto.Interaction) (approvaldurable.JournalEntry, bool, error) {
	return s.findApprovalJournal(ctx, func(a approvaldurable.JournalEntry) bool { return a.Matches(ix) })
}

func (s *Service) findApprovalJournal(ctx context.Context, matches func(approvaldurable.JournalEntry) bool) (approvaldurable.JournalEntry, bool, error) {
	b := &s.approvals
	b.mu.Lock()
	defer b.mu.Unlock()
	if !s.loadApprovalJournalLocked(ctx) {
		return approvaldurable.JournalEntry{}, false, errors.New("the clarification journal is unavailable")
	}
	entry, found := b.journal.Find(matches)
	return entry, found, nil
}

func (s *Service) approvalJournalGrantRecord(ctx context.Context, id, fingerprint string, createdAt time.Time) (approvaldurable.JournalEntry, bool, error) {
	b := &s.approvals
	b.mu.Lock()
	defer b.mu.Unlock()
	if !s.loadApprovalJournalLocked(ctx) {
		return approvaldurable.JournalEntry{}, false, errors.New("the clarification journal is unavailable")
	}
	entry, found := b.journal.GrantRecord(id, fingerprint, createdAt)
	return entry, found, nil
}

func (s *Service) approvalJournalStarted(ctx context.Context, ix proto.Interaction) error {
	return s.startApprovalJournal(ctx, ix, time.Time{})
}

func (s *Service) startApprovalJournal(ctx context.Context, ix proto.Interaction, waitingUntil time.Time) error {
	createdAt, fingerprint, err := approvaldurable.JournalOccurrence(ix)
	if err != nil {
		return err
	}
	b := &s.approvals
	b.mu.Lock()
	defer b.mu.Unlock()
	if !s.loadApprovalJournalLocked(ctx) {
		return errors.New("the clarification journal is unavailable")
	}
	return b.journal.Start(ctx, s.store(), ix, createdAt, fingerprint, waitingUntil)
}

// approvalJournalApplying is persisted immediately before the retained
// operation executes. A restart in this state has an uncertain outcome, never a
// fabricated cancellation or success.
func (s *Service) approvalJournalApplying(ctx context.Context, ix proto.Interaction) error {
	createdAt, fingerprint, err := approvaldurable.JournalOccurrence(ix)
	if err != nil {
		return err
	}
	b := &s.approvals
	b.mu.Lock()
	defer b.mu.Unlock()
	if !s.loadApprovalJournalLocked(ctx) {
		return errors.New("the clarification journal is unavailable")
	}
	return b.journal.Applying(ctx, s.store(), ix, createdAt, fingerprint)
}

func (s *Service) approvalJournalAborted(ctx context.Context, ix proto.Interaction) {
	b := &s.approvals
	b.mu.Lock()
	defer b.mu.Unlock()
	if !s.loadApprovalJournalLocked(ctx) {
		return
	}
	if err := b.journal.Aborted(ctx, s.store(), ix); err != nil {
		s.logf("abort approval clarification journal: %v", err)
	}
}

func (s *Service) approvalJournalFinished(ctx context.Context, ix proto.Interaction, status, text string, finalized bool) approvaldurable.JournalEntry {
	createdAt, fingerprint, err := approvaldurable.JournalOccurrence(ix)
	if err != nil {
		finalized = false
		s.logf("record approval occurrence %s: %v", ix.ID, err)
	}
	b := &s.approvals
	b.mu.Lock()
	if !s.loadApprovalJournalLocked(ctx) {
		b.mu.Unlock()
		return approvaldurable.JournalEntry{}
	}
	entry, saveErr := b.journal.Finished(ctx, s.store(), ix, createdAt, fingerprint, status, text, finalized)
	if saveErr != nil {
		s.logf("save approval result %s: %v", ix.ID, saveErr)
	}
	deliver := !b.recovering
	b.mu.Unlock()
	if deliver {
		go s.deliverApprovalResults()
	}
	return entry
}

func (s *Service) retireApprovalJournalResult(ctx context.Context, a approvaldurable.JournalEntry) {
	b := &s.approvals
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, err := b.journal.RetireResult(ctx, s.store(), a); err != nil {
		s.logf("retire approval result %s: %v", a.ID, err)
	}
}

func (s *Service) currentApprovalJournalEntry(ctx context.Context, entry approvaldurable.JournalEntry) (approvaldurable.JournalEntry, bool, error) {
	b := &s.approvals
	b.mu.Lock()
	defer b.mu.Unlock()
	if !s.loadApprovalJournalLocked(ctx) {
		return approvaldurable.JournalEntry{}, false, errors.New("the clarification journal is unavailable")
	}
	entry, found := b.journal.Current(entry)
	return entry, found, nil
}

func (s *Service) approvalJournalFinalized(ctx context.Context, entry approvaldurable.JournalEntry) error {
	b := &s.approvals
	b.mu.Lock()
	defer b.mu.Unlock()
	if !s.loadApprovalJournalLocked(ctx) {
		return errors.New("the clarification journal is unavailable")
	}
	return b.journal.Finalized(ctx, s.store(), entry)
}

// adoptRecoveredTerminal reconciles a stale restart-delivery entry with the
// terminal outcome already durable for the same occurrence. The caller holds
// fleet.mu and has no matching live claimed card, so a live finalizer cannot be
// between its history and journal writes. In particular an owner Allow keeps
// its continuation grant instead of being revoked as a restart cancellation.
func (s *Service) adoptRecoveredTerminal(ctx context.Context, entry approvaldurable.JournalEntry, ix proto.Interaction, status string, resolution *proto.Resolution) (approvaldurable.JournalEntry, error) {
	b := &s.approvals
	b.mu.Lock()
	defer b.mu.Unlock()
	if !s.loadApprovalJournalLocked(ctx) {
		return approvaldurable.JournalEntry{}, errors.New("the clarification journal is unavailable")
	}
	return b.journal.AdoptRecoveredTerminal(ctx, s.store(), entry, ix, status, resolution)
}

// deliverApprovalResults hands each result to the exact conversation or its
// durable relay queue. There is deliberately no fallback to today's main chat.
// A single drain prevents concurrent accepts; a result added during a drain
// triggers one more pass. Transient failures wait for the retry timer; a result
// handed to the conversation or durable queue is removed. A result is
// permanently undeliverable only when the deletion ledger names its original
// conversation; an uncertain execution outcome stays durable even then.
func (s *Service) deliverApprovalResults() {
	b := &s.approvals
	b.mu.Lock()
	if !s.loadApprovalJournalLocked(context.Background()) {
		b.mu.Unlock()
		return
	}
	if b.recovering {
		b.again = true
		b.mu.Unlock()
		return
	}
	if b.delivering {
		b.again = true
		b.mu.Unlock()
		return
	}
	b.delivering = true
	for {
		b.again = false
		var due []approvaldurable.JournalEntry
		list := b.journal.List()
		kept := list[:0]
		cleaned := false
		for _, a := range list {
			if a.Accepted {
				// Versions before result cleanup retained handed-off entries forever.
				cleaned = true
				continue
			}
			kept = append(kept, a)
			if a.Result != "" {
				due = append(due, a)
			}
		}
		b.journal.SetList(kept)
		if cleaned {
			if err := s.saveApprovalJournalLocked(context.Background()); err != nil {
				s.logf("clean handed-off approval results: %v", err)
			}
		}
		b.mu.Unlock()
		failed := false
		for _, a := range due {
			if !a.Finalized {
				// A live finalizer and startup recovery share this boundary. Do not
				// hand off or delete a result until its occurrence is durably terminal.
				if err := s.finishRecoveredApproval(a); err != nil {
					failed = true
					s.logf("finalize approval result %s before delivery: %v", a.ID, err)
					continue
				}
				current, found, err := s.currentApprovalJournalEntry(context.Background(), a)
				if err != nil || !found {
					failed = true
					s.logf("reload finalized approval result %s before delivery: found=%v err=%v", a.ID, found, err)
					continue
				}
				a = current
			}
			err := s.deliverApprovalResult(a)
			gone := errors.Is(err, errApprovalConversationGone)
			if err != nil && !gone {
				failed = true
				s.logf("deliver approval result %s: %v", a.ID, err)
				continue
			}
			if gone {
				s.logf("discard approval result %s: %v", a.ID, err)
			}
			if a.Status != "approved" {
				// Never discard the last recovery record while a failed durable
				// revocation could still resurrect an execution grant on restart.
				if err := s.revokeDetachedGrant(context.Background(), a); err != nil {
					failed = true
					s.logf("retain approval result %s until grant revocation persists: %v", a.ID, err)
					continue
				}
			}
			if gone && a.Status == "failed" {
				// A deleted destination cannot receive the warning, but its durable
				// record is the last evidence that execution may have happened. The
				// revocation above has still run; only its failure schedules a retry.
				s.logf("retain uncertain approval result %s for recovery: %v", a.ID, err)
				continue
			}
			s.retireApprovalJournalResult(context.Background(), a)
		}
		b.mu.Lock()
		if failed {
			s.scheduleApprovalResultRetryLocked()
		}
		if !b.again {
			b.delivering = false
			b.mu.Unlock()
			return
		}
	}
}

// approvalResultRetryDelay is how long a transient delivery failure waits before the next pass
// (approvalBook.retryDelay shortens it for one manager in tests).
const approvalResultRetryDelay = time.Minute

// scheduleApprovalResultRetryLocked arms one retry pass. It belongs to the run that armed it: once that run has ended
// (the manager stopped, its store and bus closed), the pass does nothing and arms no other; the next manager's Run
// delivers what is left from the durable journal (recoverApprovalJournals, #16045). Before Run, with no run context,
// it always retries.
func (s *Service) scheduleApprovalResultRetryLocked() {
	b := &s.approvals
	if b.retry {
		return
	}
	b.retry = true
	run := s.runCtx()
	time.AfterFunc(cmp.Or(b.retryDelay, approvalResultRetryDelay), func() {
		b.mu.Lock()
		b.retry = false
		b.mu.Unlock()
		if run.Err() != nil {
			s.logf("approval results: retry skipped, the manager's run ended; the next run delivers them from the journal")
			return
		}
		s.deliverApprovalResults()
	})
}

func (s *Service) deliverApprovalResult(a approvaldurable.JournalEntry) error {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if a.Continuation {
		// Serialize with grant consumption through the actual conversation/queue
		// handoff. If another call consumed first, the late result must not tell
		// the model to execute that same call again (especially under Always).
		s.approvals.detached.Lock()
		defer s.approvals.detached.Unlock()
		// An inline consumer can retire the result after the drain took its snapshot.
		if _, found, err := s.findApprovalJournal(ctx, a.SameResult); err != nil || !found {
			return err
		}
		pending, err := s.detachedContinuationPendingLocked(ctx, a.ID, a.Fingerprint, a.UpdatedAt)
		if err != nil {
			return fmt.Errorf("check detached continuation before delivery: %w", err)
		}
		if !pending {
			a.Result = approvaldurable.ConsumedContinuationText(a.ID)
			a.Status = "consumed"
		}
	}
	if _, deleted, err := s.deletedConversation(ctx, a.MachineID, a.SessionID); err != nil {
		return fmt.Errorf("check the originating conversation's deletion record: %w", err)
	} else if deleted {
		return errApprovalConversationGone
	}
	var res struct {
		OK bool `json:"ok"`
	}
	if err := s.call(ctx, a.MachineID, DeviceSessionGet, map[string]any{"session_id": a.SessionID}, &res); err != nil {
		return err
	}
	if !res.OK {
		// session.get reads the manager's current cache. A restart, an offline
		// node, or a list that has not arrived yet says nothing about deletion.
		return errors.New("the originating conversation is not currently listed")
	}
	title := "Approval result"
	if a.Kind == proto.IxQuestion {
		title = "Question result"
	}
	msg := relayMsg{From: approvalResultFrom + a.ID, FromTitle: title, Tool: askAnswerTool,
		Text: a.Result, ApprovalResultMarker: a.ResultMarker(), At: a.UpdatedAt, Private: a.Private,
		Continuation: a.Continuation, ContinuationDigest: a.Fingerprint}
	if msg.At.IsZero() {
		msg.At = time.Now().UTC()
	}
	if msg.Continuation && msg.OnceID == "" {
		msg.OnceID = relayMsgID(a.SessionID, msg)
	}
	working, placeholder := false, false
	if c, ok := s.session(ctx, a.MachineID, a.SessionID); ok {
		working = c.Status == proto.StatusWorking || c.Starting || (a.Continuation && c.Status == proto.StatusBlocked)
		placeholder = c.LogicalPlaceholder || (c.Assistant && c.Cwd == "" && c.Space == "" && s.isLogicalOfflineRow(c))
	}
	if !working {
		if err := s.tryDirectRelay(ctx, a.MachineID, a.SessionID, &msg); err == nil {
			return nil
		} else if s.refusedDirect(ctx, a.MachineID, a.SessionID, msg, err) {
			return nil // a runtime conversation that cannot take it: the owner was pushed (relayRefused)
		} else if !placeholder && relayFailureOf(err) == relayFailedGone {
			return errApprovalConversationGone
		} else if !relayInDoubt(err) && !refusedForGood(err) {
			// A transient send refusal may still be retried through the durable
			// queue; an actually missing conversation was rejected above.
			s.logf("approval result %s direct send: %v; queued", a.ID, err)
		}
	}
	return s.queueApprovalResult(a.MachineID, a.SessionID, msg)
}

// tryQueuedApprovalRelay rechecks a detached continuation at the last possible
// boundary. Grant consumption stays excluded through the actual send, including
// when an Always rule would let the requested retry execute without a prompt.
func (s *Service) tryQueuedApprovalRelay(ctx context.Context, machine, to string, original *relayMsg) (relayMsg, time.Duration, error) {
	if !original.Continuation {
		return s.tryQueuedRelay(ctx, machine, to, original)
	}
	msg := *original
	s.approvals.detached.Lock()
	defer s.approvals.detached.Unlock()
	id := strings.TrimPrefix(msg.From, approvalResultFrom)
	pending, err := s.detachedContinuationPendingLocked(ctx, id, msg.ContinuationDigest, msg.At)
	if err != nil {
		return msg, time.Minute, fmt.Errorf("recheck queued detached continuation: %w", err)
	}
	if !pending {
		msg.Text = approvaldurable.ConsumedContinuationText(id)
		msg.ApprovalResultMarker = prompts.ApprovalResultMarker(id, "consumed", "approval", detachedApprovalResultSummary)
	}
	return s.tryQueuedRelayText(ctx, machine, to, original, msg)
}

// retireInlineApprovalResult holds the detached grant book lock through both removals. The
// journal and relay locks are acquired separately. A drain that already read
// the queued head checks that head again under relays.mu before sending it.
// matchesContinuation tests a queued relay message against the consumed grant.
func (s *Service) retireInlineApprovalResult(ctx context.Context, to, id string, matchesContinuation func(digest string, cutoff time.Time) bool, a approvaldurable.JournalEntry) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), historyTimeout)
	defer cancel()
	if a.ID != "" {
		s.retireApprovalJournalResult(ctx, a)
	}
	b := &s.relays
	b.mu.Lock()
	defer b.mu.Unlock()
	if !s.relayLocked(ctx) {
		return
	}
	q := b.st.Queue[to]
	kept := slices.DeleteFunc(q, func(m relayMsg) bool {
		return m.Continuation && m.From == approvalResultFrom+id && matchesContinuation(m.ContinuationDigest, m.At)
	})
	if len(kept) == len(q) {
		return
	}
	b.st.Queue[to] = kept
	if len(kept) == 0 {
		delete(b.st.Queue, to)
	}
	s.saveRelayBestEffortLocked()
}

// queueApprovalResult deduplicates by the stable once_id before persisting.
func (s *Service) queueApprovalResult(machine, to string, msg relayMsg) error {
	if msg.Continuation && msg.OnceID == "" {
		msg.OnceID = relayMsgID(to, msg)
	}
	b := &s.relays
	b.mu.Lock()
	if !s.relayLocked(context.Background()) {
		b.mu.Unlock()
		return errors.New("the relay queue is unavailable")
	}
	id := relayMsgID(to, msg)
	for _, old := range b.st.Queue[to] {
		if relayMsgID(to, old) == id || sameLegacyContinuationRelay(old, msg) {
			b.mu.Unlock()
			return nil
		}
	}
	msg.QueuedAt, msg.Depth = time.Now().UTC(), len(b.st.Queue[to])+1
	b.st.Queue[to] = append(b.st.Queue[to], msg)
	if err := s.saveRelayLocked(); err != nil {
		// The journal still owns this result. Do not acknowledge an in-memory-only
		// queue entry that a restart could lose; let the durable journal retry it.
		q := b.st.Queue[to]
		if len(q) == 1 {
			delete(b.st.Queue, to)
		} else {
			b.st.Queue[to] = q[:len(q)-1]
		}
		b.mu.Unlock()
		return fmt.Errorf("persist approval result relay: %w", err)
	}
	b.mu.Unlock()
	if c, ok := s.session(context.Background(), machine, to); ok {
		s.drainRelays(machine, []proto.Session{c})
	}
	return nil
}

// lookupInteractionSummary backfills a safe summary from the interaction record
// for entries persisted by an older binary before Summary was recorded.
func (s *Service) lookupInteractionSummary(ctx context.Context, id string) string {
	st, ok := s.store().(interactionRecorder)
	if !ok {
		return ""
	}
	readCtx, cancel := context.WithTimeout(ctx, historyTimeout)
	rec, err := func() (rec *db.InteractionRecord, err error) {
		defer guard(&err)
		return st.InteractionRecord(readCtx, id)
	}()
	cancel()
	if err != nil || rec == nil {
		return ""
	}
	return safeInteractionSummary(rec.Interaction)
}

// shouldNotifyRestartInvalidated reports whether a non-resumable interaction
// cancelled by startup reconciliation belongs to an assistant conversation that
// needs a safe invalidation notice to issue a fresh card. Resumable cards keep
// their existing restart behavior, and coding-agent / one-shot cards are untouched.
func shouldNotifyRestartInvalidated(ix proto.Interaction) bool {
	return cardpolicy.RestartInvalidationNotified(ix)
}

// recordRestartInvalidation queues one contextual invalidation notice on the
// originating conversation's durable route for a non-resumable card cancelled
// during startup reconciliation. It never duplicates an entry already handled by
// approvalJournal and never overwrites an interrupted applying outcome.
func (s *Service) recordRestartInvalidation(ctx context.Context, ix proto.Interaction) {
	if !shouldNotifyRestartInvalidated(ix) {
		return
	}
	summary := safeInteractionSummary(ix)
	b := &s.approvals
	b.mu.Lock()
	if !s.loadApprovalJournalLocked(ctx) {
		b.mu.Unlock()
		return
	}
	if b.journal.Handled(ix.ID) {
		b.mu.Unlock()
		return
	}
	list := b.journal.List()
	if i := slices.IndexFunc(list, func(a approvaldurable.JournalEntry) bool { return a.ID == ix.ID }); i >= 0 {
		// Already tracked in the approval journal (e.g. clarifying or applying):
		// backfill a missing summary for older pre-upgrade entries, and let
		// recoverApprovalJournals decide the exact terminal state.
		if list[i].Summary == "" && summary != "" {
			list[i].Summary = summary
			if err := s.saveApprovalJournalLocked(ctx); err != nil {
				s.logf("save recovered approval summary %s: %v", ix.ID, err)
			}
		}
		b.mu.Unlock()
		return
	}
	var result string
	if ix.Kind == proto.IxQuestion {
		result = questionInvalidationResultText(ix.ID, summary)
	} else {
		result = approvalResultTextWithSummary(ix.ID, "cancelled", summary, approvalRestartCancelledText)
	}
	list = append(list, approvaldurable.JournalEntry{
		ID:        ix.ID,
		MachineID: ix.MachineID,
		SessionID: ix.SessionID,
		Kind:      ix.Kind,
		Summary:   summary,
		Status:    "cancelled",
		Result:    result,
		Private:   ix.Private,
		UpdatedAt: time.Now().UTC(),
	})
	b.journal.SetList(list)
	b.journal.MarkHandled(ix.ID)
	if err := s.saveApprovalJournalLocked(ctx); err != nil {
		s.logf("save restart invalidation %s: %v", ix.ID, err)
	}
	b.mu.Unlock()
	go s.deliverApprovalResults()
}

// Journal reconciliation classifies the original durable row without starting
// the fleet expiration sweep. Terminal siblings must finalize in this batch
// before a reconnecting hook can initiate that sweep.
func (s *Service) retainDetachedWaiting(ctx context.Context, entry approvaldurable.JournalEntry) (bool, error) {
	if s.ownsDetachedWaiting(entry) {
		return true, nil
	}
	recorder, ok := s.store().(interactionRecorder)
	if !ok {
		return false, nil
	}
	readCtx, cancel := context.WithTimeout(ctx, historyTimeout)
	defer cancel()
	rec, err := recorder.InteractionRecord(readCtx, entry.ID)
	if err != nil {
		return false, err
	}
	if rec != nil && rec.Status == "pending" && entry.CanResumeDetached(rec.Interaction) && entry.WaitingUntil.After(time.Now()) {
		return true, nil
	}
	// A reconnect can install the card and claim a timely Allow during the read.
	return s.ownsDetachedWaiting(entry), nil
}

func (s *Service) ownsDetachedWaiting(entry approvaldurable.JournalEntry) bool {
	s.fleet.mu.Lock()
	defer s.fleet.mu.Unlock()
	p := s.fleet.interactions[entry.ID]
	return p != nil && p.prepared != nil && p.prepared.waiting && entry.MatchesStored(p.ix)
}

// Startup gates delivery until its terminal siblings are durable. A later
// retry of a missing waiting card must leave their results deliverable.
func (s *Service) retryApprovalRecoveryLocked() {
	b := &s.approvals
	b.recovering = !b.recoveryDone
	s.scheduleApprovalRecoveryLocked()
}

func (s *Service) scheduleApprovalRecoveryLocked() {
	b := &s.approvals
	if !b.recoveryRetry {
		b.recoveryRetry = true
		ctx := s.runCtx()
		time.AfterFunc(time.Minute, func() {
			b.mu.Lock()
			b.recoveryRetry = false
			b.mu.Unlock()
			if ctx.Err() == nil {
				s.recoverApprovalJournals(ctx)
			}
		})
	}
}

// Startup and a reconnect can both start this batch. Give it its own manager
// deadline independent of the hook and of preceding scheduler recovery work.
func (s *Service) recoverManagerApprovalJournals() {
	ctx, cancel := context.WithTimeout(s.runCtx(), taskFailTimeout)
	defer cancel()
	s.recoverApprovalJournals(ctx)
}

// recoverApprovalJournals leaves complete unanswered detachable and durable
// prepared cards for interaction restore. An interrupted apply remains uncertain.
func (s *Service) recoverApprovalJournals(ctx context.Context) {
	s.approvalDurable().ReconcileInterrupted(ctx)
	b := &s.approvals
	b.mu.Lock()
	if b.recoverySeq != 0 && ctx.Err() != nil {
		b.mu.Unlock()
		return
	}
	if !s.loadApprovalJournalLocked(ctx) {
		s.retryApprovalRecoveryLocked()
		b.mu.Unlock()
		return
	}
	b.recoverySeq++
	seq := b.recoverySeq
	b.recovering = !b.recoveryDone
	var recovered []approvaldurable.JournalEntry
	changed := false
	var needSummary []string
	var detachedCandidates []approvaldurable.JournalEntry
	var durableCandidates []approvaldurable.JournalEntry
	list := b.journal.List()
	for i := range list {
		a := list[i]
		if !a.Live {
			if a.UnansweredDetached() {
				detachedCandidates = append(detachedCandidates, a)
			} else if a.Status == "" && a.Result == "" && !a.Finalized && !a.Accepted {
				durableCandidates = append(durableCandidates, a)
			}
		}
		if list[i].Result == "" && !list[i].Live && list[i].Summary == "" {
			needSummary = append(needSummary, list[i].ID)
		}
	}
	b.mu.Unlock()

	backfilled := map[string]string{}
	for _, id := range needSummary {
		if summary := s.lookupInteractionSummary(ctx, id); summary != "" {
			backfilled[id] = summary
		}
	}

	waiting := make(map[approvaldurable.JournalEntry]bool, len(detachedCandidates)+len(durableCandidates))
	for _, a := range detachedCandidates {
		keep, err := s.retainDetachedWaiting(ctx, a)
		if err != nil {
			s.logf("read waiting detached approval %s: %v", a.ID, err)
			b.mu.Lock()
			if b.recoverySeq == seq {
				s.retryApprovalRecoveryLocked()
			}
			b.mu.Unlock()
			return
		}
		waiting[a] = keep
	}
	for _, a := range durableCandidates {
		keep, err := s.retainDurableWaiting(ctx, a)
		if err != nil {
			s.logf("read waiting durable approval %s: %v", a.ID, err)
			b.mu.Lock()
			if b.recoverySeq == seq {
				s.retryApprovalRecoveryLocked()
			}
			b.mu.Unlock()
			return
		}
		waiting[a] = keep
	}

	b.mu.Lock()
	if b.recoverySeq != seq {
		b.mu.Unlock()
		return
	}
	list = b.journal.List()
	for i := range list {
		if waiting[list[i]] || (list[i].Result == "" && list[i].Live) {
			// Restored continuations and approvals created during a startup
			// retry still belong to an active owner decision.
			continue
		}
		b.journal.MarkHandled(list[i].ID)
		if list[i].Result == "" && list[i].RestartTerminalize(backfilled[list[i].ID]) {
			changed = true
		}
		// Startup must finalize the whole batch before delivery. Once delivery
		// is open, its single worker owns terminal writes, including retries.
		if !b.recoveryDone {
			recovered = append(recovered, list[i])
		}
	}
	if changed {
		if err := s.saveApprovalJournalLocked(ctx); err != nil {
			s.logf("save restarted approval outcomes: %v", err)
		}
	}
	b.mu.Unlock()
	s.finalizeRecoveredApprovals(ctx, seq, recovered)
}

// finalizeRecoveredApprovals closes the whole recovered batch before releasing
// result delivery. A failed terminal interaction write keeps recovery active and
// reloads the batch on retry; no journal can be delivered and forgotten while its
// restored interaction is still pending. The sequence prevents an older retry
// from completing over a newer recovery pass.
func (s *Service) finalizeRecoveredApprovals(ctx context.Context, seq uint64, recovered []approvaldurable.JournalEntry) {
	b := &s.approvals
	b.mu.Lock()
	if b.recoverySeq != seq {
		b.mu.Unlock()
		return
	}
	b.mu.Unlock()
	failed := false
	for _, a := range recovered {
		if err := s.finishRecoveredApproval(a); err != nil {
			failed = true
			s.logf("finish recovered approval %s: %v", a.ID, err)
			continue
		}
		current, found, err := s.currentApprovalJournalEntry(ctx, a)
		if err != nil {
			failed = true
			s.logf("reload recovered approval %s: %v", a.ID, err)
			continue
		}
		if found && current.Status != "approved" {
			// A continuation grant is valid only with its completed approved result.
			// Reload after finalization: a live owner Allow may have replaced the
			// restart-generated cancellation and must keep its one-time grant.
			if err := s.revokeDetachedGrant(ctx, current); err != nil {
				failed = true
				s.logf("revoke interrupted approval %s: %v", current.ID, err)
			}
		}
	}
	b.mu.Lock()
	if b.recoverySeq != seq {
		b.mu.Unlock()
		return
	}
	if failed {
		// Re-read the current batch when the timer fires. Another replay may
		// already have superseded this sequence while the write was failing.
		s.retryApprovalRecoveryLocked()
		b.mu.Unlock()
		return
	}
	b.recovering, b.recoveryDone = false, true
	var waiting []approvaldurable.JournalEntry
	for _, a := range b.journal.List() {
		if !a.Live && a.UnansweredWaiting() {
			waiting = append(waiting, a)
		}
	}
	b.mu.Unlock()
	if len(waiting) != 0 {
		// The terminal siblings are durable. The fleet can now run its normal
		// startup sweep and install the waiting cards before accepting answers.
		s.restoreInteractions(ctx)
		for _, a := range waiting {
			if !s.ownsDetachedWaiting(a) && !s.ownsDurableWaiting(a) {
				// Expiry or a transient restore failure may have left the journal
				// without a live timer. Reconcile it, keeping delivery available.
				b.mu.Lock()
				s.scheduleApprovalRecoveryLocked()
				b.mu.Unlock()
				break
			}
		}
	}
	s.deliverApprovalResults()
}

// finishRecoveredApproval closes only the journal's occurrence. A different
// live occurrence is never claimed. With no matching live card, the fleet mutex
// stays held through the strict database write so restoreInteractions cannot
// validate a pending snapshot and then reinstall it after recovery closes it.
// A live owner claim wins over restart-generated delivery text; recovery then
// retries after that claim's honest outcome is durable instead of writing a
// competing cancellation or blocking the complete delivery batch forever.
func (s *Service) finishRecoveredApproval(entry approvaldurable.JournalEntry) error {
	current, found, err := s.currentApprovalJournalEntry(context.Background(), entry)
	if err != nil || !found {
		return err
	}
	if current.Finalized {
		return nil
	}
	entry = current
	id := entry.ID
	historyStatus, journalStatus, text, restartCancelled := approvaldurable.RecoveredOutcome(entry)
	r := proto.Resolution{Dismiss: true, Reason: "assistant_restarted"}
	if journalStatus == "denied" {
		allow := false
		r = proto.Resolution{Allow: &allow, Reason: "assistant_restarted"}
	}
	if historyStatus == "expired" {
		// Match live finishPrepared expiry semantics. Persisting the synthetic
		// restart dismissal here would replay an expired card as merely dismissed.
		r = proto.Resolution{Dismiss: true, Reason: proto.DismissedExpired}
	}
	by := endedByOf(historyStatus, &r)
	if restartCancelled {
		by = db.EndedByCleared
	}
	s.fleet.mu.Lock()
	p := s.fleet.interactions[id]
	if p != nil && !entry.MatchesStored(p.ix) {
		p = nil
	}
	if p == nil {
		candidate := entry.JournalInteraction()
		if recorder, ok := s.store().(interactionRecorder); ok {
			readCtx, cancel := context.WithTimeout(context.Background(), historyTimeout)
			rec, readErr := recorder.InteractionRecord(readCtx, entry.ID)
			cancel()
			if readErr != nil {
				s.fleet.mu.Unlock()
				return readErr
			}
			if rec != nil && entry.MatchesStored(rec.Interaction) {
				// Use the complete stored call when it is the same occurrence. A
				// tombstone deliberately has no tool arguments and must not be
				// mistaken for a different fingerprint.
				candidate = rec.Interaction
				if rec.Status != "pending" {
					matches := rec.Status == historyStatus
					if rec.Status == "resolved" {
						matches = recoveredTerminalJournalStatus(rec.Interaction, rec.Status, rec.Resolution) == journalStatus
					}
					if !matches && !(journalStatus == "failed" && rec.Status == "cancelled") {
						entry, err = s.adoptRecoveredTerminal(context.Background(), entry, rec.Interaction, rec.Status, rec.Resolution)
						if err != nil {
							s.fleet.mu.Unlock()
							return err
						}
					}
					s.fleet.mu.Unlock()
					return s.approvalJournalFinalized(context.Background(), entry)
				}
			}
		}
		err := s.recordEndOccurrenceStrictBy(candidate, historyStatus, by, &r)
		s.fleet.mu.Unlock()
		if err != nil {
			return err
		}
		return s.approvalJournalFinalized(context.Background(), entry)
	}
	s.fleet.mu.Unlock()
	s.fleet.mu.Lock()
	if s.fleet.interactions[id] != p {
		s.fleet.mu.Unlock()
		return fmt.Errorf("interaction %s changed occurrence during recovery", id)
	}
	if p.claimed {
		s.fleet.mu.Unlock()
		return fmt.Errorf("interaction %s has an owner claim still finalizing", id)
	}
	if p.prepared != nil {
		s.fleet.mu.Unlock()
		if !s.endPreparedIfBy(p, historyStatus, "", text, nil, by) {
			return fmt.Errorf("interaction %s has an owner claim still finalizing", id)
		}
	} else {
		a := &preparedApproval{terminal: true, clarified: true, result: r,
			outcome: approvalops.Outcome{Text: text}, reportStatus: journalStatus, finalStatus: historyStatus}
		p.prepared, p.claimed, p.resolution = a, true, &r
		p.endedBy = by
		p.expired = historyStatus == "expired"
		if p.resolved == nil {
			p.resolved = make(chan struct{})
		}
		s.fleet.mu.Unlock()
		_ = s.finishPrepared(p, historyStatus)
	}
	if err := s.recordEndOccurrenceStrictBy(p.ix, historyStatus, by, &r); err != nil {
		return err
	}
	return s.approvalJournalFinalized(context.Background(), entry)
}
