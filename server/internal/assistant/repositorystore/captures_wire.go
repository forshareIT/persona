package repositorystore

import (
	"context"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/captureswire"
	"github.com/nwverse/persona/server/internal/db"
)

// The composite assistant store exposes quick capture through the neutral captureswire port. The embedded *db.DB
// keeps the persistence signatures (db.CaptureFilter/db.Capture); these methods shadow them with the strong neutral
// signatures and convert at the boundary through db.CapturesWireStore. Putting the bridge here, in the repositorystore
// subpackage rather than the assistant root, keeps the root package's "only shrinks" line budget untouched. The
// capture component depends only on captureswire; this is the composition-root adaptation.

var _ captureswire.Store = (*Store)(nil)

func (s *Store) captureWire() *db.CapturesWireStore { return db.NewCapturesWireStore(s.DB) }

// Captures is captureswire.Reader.
func (s *Store) Captures(ctx context.Context, filter captureswire.Filter) ([]captureswire.Capture, error) {
	return s.captureWire().Captures(ctx, filter)
}

// InsertCapture is captureswire.Writer.
func (s *Store) InsertCapture(ctx context.Context, capture captureswire.Capture) (captureswire.Capture, bool, error) {
	return s.captureWire().InsertCapture(ctx, capture)
}

// CapturesToSort is captureswire.Writer.
func (s *Store) CapturesToSort(ctx context.Context, maxAttempts, limit int) ([]captureswire.Capture, error) {
	return s.captureWire().CapturesToSort(ctx, maxAttempts, limit)
}

// SetCaptureResult is captureswire.Writer.
func (s *Store) SetCaptureResult(ctx context.Context, id captureswire.CaptureID, status assistantwire.CaptureStatus,
	sort, filedTo []byte, errText string, tried bool) (bool, error) {
	return s.captureWire().SetCaptureResult(ctx, id, status, sort, filedTo, errText, tried)
}
