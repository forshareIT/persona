package db

import (
	"context"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/captureswire"
)

// CapturesWireStore adapts *DB to the neutral captureswire.Store port. It embeds
// *DB so every other store capability the assistant needs (the broad
// platform.Store, infotag.CategoryStore and the rest) keeps working through
// promotion on the same connection pool. The four capture-plane methods below
// shadow the embedded *DB methods of the same names with the neutral signatures;
// each converts at the boundary and delegates to the unchanged SQL methods in
// captures.go. No SQL or row type changes here.
type CapturesWireStore struct {
	*DB
}

// NewCapturesWireStore wraps database as the neutral capture port.
func NewCapturesWireStore(database *DB) *CapturesWireStore {
	return &CapturesWireStore{DB: database}
}

var _ captureswire.Store = (*CapturesWireStore)(nil)

// Captures is captureswire.Reader.
func (s *CapturesWireStore) Captures(ctx context.Context, filter captureswire.Filter) ([]captureswire.Capture, error) {
	rows, err := s.DB.Captures(ctx, toDBCaptureFilter(filter))
	if err != nil {
		return nil, err
	}
	out := make([]captureswire.Capture, 0, len(rows))
	for _, row := range rows {
		out = append(out, toWireCapture(row))
	}
	return out, nil
}

// InsertCapture is captureswire.Writer.
func (s *CapturesWireStore) InsertCapture(ctx context.Context, capture captureswire.Capture) (captureswire.Capture, bool, error) {
	got, created, err := s.DB.InsertCapture(ctx, fromWireCapture(capture))
	if err != nil {
		return captureswire.Capture{}, false, err
	}
	return toWireCapture(got), created, nil
}

// CapturesToSort is captureswire.Writer.
func (s *CapturesWireStore) CapturesToSort(ctx context.Context, maxAttempts, limit int) ([]captureswire.Capture, error) {
	rows, err := s.DB.CapturesToSort(ctx, maxAttempts, limit)
	if err != nil {
		return nil, err
	}
	out := make([]captureswire.Capture, 0, len(rows))
	for _, row := range rows {
		out = append(out, toWireCapture(row))
	}
	return out, nil
}

// SetCaptureResult is captureswire.Writer.
func (s *CapturesWireStore) SetCaptureResult(ctx context.Context, id captureswire.CaptureID, status assistantwire.CaptureStatus,
	sort, filedTo []byte, errText string, tried bool) (bool, error) {
	return s.DB.SetCaptureResult(ctx, string(id), string(status), sort, filedTo, errText, tried)
}

// toWireCapture maps a persistence row to the neutral contract record.
func toWireCapture(c Capture) captureswire.Capture {
	return captureswire.Capture{
		ID:        captureswire.CaptureID(c.ID),
		ClientID:  captureswire.ClientID(c.ClientID),
		CreatedAt: c.CreatedAt,
		Source:    assistantwire.CaptureSource(c.Source),
		Kind:      assistantwire.CaptureKind(c.Kind),
		Text:      c.Text,
		URL:       c.URL,
		SpaceHint: captureswire.SpaceSlug(c.SpaceHint),
		Status:    assistantwire.CaptureStatus(c.Status),
		Sort:      c.Sort,
		FiledTo:   c.FiledTo,
		Attempts:  c.Attempts,
		Error:     captureswire.ErrorText(c.Error),
		UpdatedAt: c.UpdatedAt,
	}
}

// fromWireCapture maps a neutral contract record to a persistence row.
func fromWireCapture(c captureswire.Capture) Capture {
	return Capture{
		ID:        string(c.ID),
		ClientID:  string(c.ClientID),
		CreatedAt: c.CreatedAt,
		Source:    string(c.Source),
		Kind:      string(c.Kind),
		Text:      c.Text,
		URL:       c.URL,
		SpaceHint: string(c.SpaceHint),
		Status:    string(c.Status),
		Sort:      c.Sort,
		FiledTo:   c.FiledTo,
		Attempts:  c.Attempts,
		Error:     string(c.Error),
		UpdatedAt: c.UpdatedAt,
	}
}

// toDBCaptureFilter maps a neutral filter to the persistence filter, preserving a
// nil status list as nil (the store treats nil and empty alike).
func toDBCaptureFilter(f captureswire.Filter) CaptureFilter {
	return CaptureFilter{
		Statuses:     toDBStatuses(f.Statuses),
		UpdatedSince: f.UpdatedSince,
		Limit:        f.Limit,
	}
}

// toWireCaptureFilter maps a persistence filter to the neutral filter.
func toWireCaptureFilter(f CaptureFilter) captureswire.Filter {
	return captureswire.Filter{
		Statuses:     toWireStatuses(f.Statuses),
		UpdatedSince: f.UpdatedSince,
		Limit:        f.Limit,
	}
}

func toDBStatuses(statuses []assistantwire.CaptureStatus) []string {
	if statuses == nil {
		return nil
	}
	out := make([]string, len(statuses))
	for i, status := range statuses {
		out[i] = string(status)
	}
	return out
}

func toWireStatuses(statuses []string) []assistantwire.CaptureStatus {
	if statuses == nil {
		return nil
	}
	out := make([]assistantwire.CaptureStatus, len(statuses))
	for i, status := range statuses {
		out[i] = assistantwire.CaptureStatus(status)
	}
	return out
}
