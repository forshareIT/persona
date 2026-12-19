package watchstall

import "time"

// Plan is one source/target health revisit the root should enqueue. Its fields stay unexported
// with accessors so the library component adds no exported-field record to the domain ratchet.
type Plan struct {
	sourceID string
	key      string
	reason   string
	hours    int
}

// NewPlan builds a plan.
func NewPlan(sourceID, key, reason string, hours int) Plan {
	return Plan{sourceID: sourceID, key: key, reason: reason, hours: hours}
}

// SourceID is the covered source task.
func (p Plan) SourceID() string { return p.sourceID }

// Key is the durable idempotency marker key, which also carries the episode segment.
func (p Plan) Key() string { return p.key }

// Reason is long_park or no_progress.
func (p Plan) Reason() string { return p.reason }

// Hours is the rounded stagnation age.
func (p Plan) Hours() int { return p.hours }

// PlansForSources evaluates one target against its registered sources and returns the sources
// that still owe one de-duplicated health revisit. recorded reports whether a marker key is
// already durable. The root supplies source ids and the marker ledger; this function is pure.
func PlansForSources(targetID string, idleSince, parkAt, now time.Time, parked, terminal bool, sourceIDs []string, recorded func(string) bool, after time.Duration) []Plan {
	fire, reason, episode := HealthFire(idleSince, parkAt, now, parked, terminal, after)
	if !fire {
		return nil
	}
	hours := AgeHours(episode, now)
	out := make([]Plan, 0, len(sourceIDs))
	for _, sourceID := range sourceIDs {
		key := MarkerKey(targetID, sourceID, episode)
		if recorded != nil && recorded(key) {
			continue
		}
		out = append(out, NewPlan(sourceID, key, reason, hours))
	}
	return out
}
