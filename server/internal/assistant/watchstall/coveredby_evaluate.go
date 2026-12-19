// coveredby_evaluate.go: covered-by target stall-health decision (F4).
package watchstall

import (
	"fmt"
	"strings"
	"time"
)

// DefaultHealthAfter is the conservative age after which one de-duplicated health revisit is
// owed to the registering supervisor. It matches watchstall's 4h max-wait backstop: in the
// incident behind this fix the long park ran ~5h56m before the owner had to ask for a status,
// so a 6h bound would fire after that nudge. Four hours wakes the supervisor within a workday
// while leaving normal 1-3h replays alone; the revisit is a single advisory look per episode,
// not a repeated nudge.
const DefaultHealthAfter = 4 * time.Hour

// Reasons name why a covering target is worth a health revisit.
const (
	ReasonLongPark   = "long_park"
	ReasonNoProgress = "no_progress"
)

// EpisodePrefix heads the stagnation-episode namespace for health revisits. It stays distinct
// from the terminal covered_by generation keys so the two ladders never share an idempotency slot.
const EpisodePrefix = "health@"

// HealthFire reports whether one de-duplicated health revisit is due for a non-terminal covering
// task. The threshold defaults to DefaultHealthAfter when non-positive. A terminal target or an
// unknown/zero progress baseline never fires. The returned episode names the stagnation stretch
// (its baseline instant) and is stable across sweeps/restarts and changed by real progress.
func HealthFire(idleSince, parkAt, now time.Time, parked, terminal bool, after time.Duration) (fire bool, reason string, episode time.Time) {
	if after <= 0 {
		after = DefaultHealthAfter
	}
	if terminal || now.IsZero() {
		return false, "", time.Time{}
	}
	// An explicit long park is the incident shape: anchor the episode at the park start even if a
	// later ledger touch refreshed the generic baseline. The current park review is always the
	// latest one, so parkAt names this exact parked stretch.
	if parked && !parkAt.IsZero() && now.Sub(parkAt) >= after {
		return true, ReasonLongPark, parkAt
	}
	if idleSince.IsZero() || now.Sub(idleSince) < after {
		return false, "", idleSince
	}
	return true, ReasonNoProgress, idleSince
}

// EpisodeKey names one stagnation episode from its baseline instant.
func EpisodeKey(since time.Time) string {
	return EpisodePrefix + since.UTC().Truncate(time.Microsecond).Format(time.RFC3339Nano)
}

// MarkerKey is the full durable idempotency key for one source/target/episode health revisit. It
// is stable across sweeps and restarts for one stagnation stretch and changes once the target
// records real progress (a new baseline), so at most one revisit is sent per episode while a
// later, genuinely new stall may be revisited once more.
func MarkerKey(targetID, sourceID string, episode time.Time) string {
	return "covered_by_health:" + strings.TrimSpace(targetID) + ":" + EpisodeKey(episode) +
		":source:" + strings.TrimSpace(sourceID)
}

// TerminalMarkerKey is the terminal look-back marker key, shared with the root hook so the key
// grammar has one owner.
func TerminalMarkerKey(targetID, generation, sourceID string) string {
	return "covered_by:" + targetID + ":" + generation + ":source:" + sourceID
}

// TerminalOutcome classifies a terminal covering task with one precedence across both ladders.
func TerminalOutcome(cancelled, startFailed bool) string {
	switch {
	case cancelled:
		return "cancelled"
	case startFailed:
		return "start_failed"
	default:
		return "done"
	}
}

// ParkAnswer renders the task_review result for a covered-by park.
func ParkAnswer(sourceID string, targetID, targetTitle string) string {
	return fmt.Sprintf("Task %s is recorded as covered by task %s (%q): it stays open but waits on that task's terminal state, "+
		"not a clock, and no postponement consent card is sent. When %s closes or is cancelled, you get one look-back "+
		"supervision message to confirm the remaining work is done or hand out the gap. If %s is no longer carrying it, "+
		"review again with rework/accepted or change the cover.", sourceID, targetID, targetTitle, targetID, targetID)
}
