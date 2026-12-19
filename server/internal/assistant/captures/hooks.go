package captures

import (
	"context"
	"slices"

	"github.com/nwverse/persona/server/internal/captureswire"
)

// Quick capture's test hooks (#7891): what only the root's tests take of it, because those tests still run it through
// the whole Service (the fake hub's capture.sort answers and inbox writes, the track registry, the pushes and the
// briefing's lines), and what the root's TestStorageChecksMatchTheCode holds to the manager migrations' CHECKs. Each
// goes when the last root test that uses it moves into this package (docs/server/architecture.md "The assistant root
// package"). The component's own code keeps its unexported names; a hook production code could name by accident can
// never be deleted.

// RoundBatch is how many captures a round takes up (captureBatch); AttemptsMost is how often a capture is tried before
// it is left to the user (captureMaxAttempts).
const (
	RoundBatch   = captureBatch
	AttemptsMost = captureMaxAttempts
)

// SortRound is one round of the loop on st, which keeps the captures: true when a whole batch was taken up and more may
// be waiting. It takes the neutral captureswire.Store the root's tests drive through the same port production adapts.
func (s *Component) SortRound(ctx context.Context, st captureswire.Store) bool {
	return s.captureRound(ctx, st)
}

// StoredKinds are the kinds a capture may have, a copy of what POST /api/v1/assistant/captures checks against.
func StoredKinds() []string { return slices.Clone(captureKinds) }

// StoredStatuses are the statuses a capture may have, a copy of what GET /api/v1/assistant/captures checks against.
func StoredStatuses() []string { return slices.Clone(captureStatuses) }
