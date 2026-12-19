package claude

import (
	"sync"
	"time"
)

// TakeoverBook holds the outstanding Claude-takeover plans keyed by the
// one-time token the prepare step issues. It is the write-lock handoff between
// prepare and commit: a confirmation authorizes at most one attempt, plans
// expire, and a newer plan for the same session evicts the older one.
//
// The plan value is opaque to this book (the node keeps its transcript, writer
// and resume source). P is the concrete plan record.
type TakeoverBook[P any] struct {
	mu    sync.Mutex
	plans map[string]takeoverEntry[P]
}

type takeoverEntry[P any] struct {
	plan    P
	id      string
	expires time.Time
}

// NewTakeoverBook returns an empty book.
func NewTakeoverBook[P any]() *TakeoverBook[P] { return &TakeoverBook[P]{} }

// Put stores token -> plan for id, expiring at now+ttl. It first removes every
// expired plan and every prior plan for the same id, so a session has at most
// one live authorization.
func (b *TakeoverBook[P]) Put(token, id string, plan P, now time.Time, ttl time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.plans == nil {
		b.plans = make(map[string]takeoverEntry[P])
	}
	for key, old := range b.plans {
		if now.After(old.expires) || old.id == id {
			delete(b.plans, key)
		}
	}
	b.plans[token] = takeoverEntry[P]{plan: plan, id: id, expires: now.Add(ttl)}
}

// Take consumes token for id. A present entry whose id matches is removed
// immediately (one confirmation, one attempt) even when it is expired. The
// returned ok is true only when the token exists, its id matches and it has not
// expired at now; otherwise the caller refuses the takeover as expired.
func (b *TakeoverBook[P]) Take(token, id string, now time.Time) (plan P, ok bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	entry, found := b.plans[token]
	if found && entry.id == id {
		delete(b.plans, token)
	}
	if !found || entry.id != id || now.After(entry.expires) {
		var zero P
		return zero, false
	}
	return entry.plan, true
}

// Len reports the number of plans currently held (test/observability).
func (b *TakeoverBook[P]) Len() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.plans)
}
