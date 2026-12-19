package claude

import (
	"testing"
	"time"

	"pgregory.net/rapid"
)

// TestRapidTakeoverBookOneShotHandoff models the prepare/commit write-lock
// handoff: a token is live-and-valid, expired, or consumed; a session keeps at
// most one live authorization, and Take is one-shot and id-bound.
func TestRapidTakeoverBookOneShotHandoff(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		book := NewTakeoverBook[string]()
		base := time.Unix(1_700_000_000, 0)
		ids := []string{"s1", "s2", "s3"}

		type auth struct {
			id   string
			plan string
			exp  time.Time
		}
		live := map[string]auth{}

		for step := 0; step < rapid.IntRange(1, 160).Draw(t, "steps"); step++ {
			now := base.Add(time.Duration(step) * time.Second)
			switch rapid.IntRange(0, 1).Draw(t, "op") {
			case 0: // Put a fresh plan for a session.
				id := rapid.SampledFrom(ids).Draw(t, "id")
				token := rapid.StringMatching(`tk-[a-z0-9]{6}`).Draw(t, "token")
				ttl := time.Duration(rapid.IntRange(1, 30).Draw(t, "ttl")) * time.Second
				plan := rapid.StringMatching(`plan-[a-z0-9]{4}`).Draw(t, "plan")
				book.Put(token, id, plan, now, ttl)

				// Reference model: drop entries strictly past their deadline
				// (the book uses now.After(expires)) and every prior
				// authorization for the same session.
				for tk, a := range live {
					if now.After(a.exp) || a.id == id {
						delete(live, tk)
					}
				}
				live[token] = auth{id: id, plan: plan, exp: now.Add(ttl)}

				if got, want := book.Len(), len(live); got != want {
					t.Fatalf("Len after Put = %d, want %d", got, want)
				}

			case 1: // Take a random token for a random session.
				if len(live) == 0 {
					continue
				}
				tokens := make([]string, 0, len(live))
				for tk := range live {
					tokens = append(tokens, tk)
				}
				token := rapid.SampledFrom(tokens).Draw(t, "token")
				a := live[token]
				id := rapid.SampledFrom(ids).Draw(t, "id")
				plan, ok := book.Take(token, id, now)

				valid := a.id == id && !now.After(a.exp)
				switch {
				case valid:
					if !ok {
						t.Fatalf("Take(%s,%s) at step %d rejected a valid handoff", token, id, step)
					}
					if plan != a.plan {
						t.Fatalf("Take plan = %q, want %q", plan, a.plan)
					}
				case ok:
					t.Fatalf("Take(%s,%s) accepted invalid auth (idMatch=%v expired=%v) at step %d",
						token, id, a.id == id, !now.Before(a.exp), step)
				}
				// A matching-id Take consumes the token even when expired; a
				// mismatched id leaves it for its owner.
				if a.id == id {
					delete(live, token)
				}
				if got, want := book.Len(), len(live); got != want {
					t.Fatalf("Len after Take = %d, want %d", got, want)
				}
			}
		}
	})
}
