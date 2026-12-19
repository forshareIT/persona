package db

import (
	"reflect"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/captureswire"
)

// sampleCapture is a fully populated persistence row: every column is set to a
// value that distinguishes it from the zero value. Sort/FiledTo are non-nil JSON
// bytes and Error is non-empty so a lost or mistyped field is visible.
func sampleCapture() Capture {
	created := time.Date(2026, 12, 19, 9, 30, 0, 0, time.UTC)
	updated := created.Add(2 * time.Hour)
	return Capture{
		ID:        "cap_0123456789abcdef",
		ClientID:  "device-client-0001",
		CreatedAt: created,
		Source:    assistantwire.CaptureSourceShareIOS,
		Kind:      string(assistantwire.CaptureKindURL),
		Text:      "a placeholder note with <chars>",
		URL:       "https://example.com/qa",
		SpaceHint: "qa-plain",
		Status:    string(assistantwire.CaptureSorted),
		Sort:      []byte(`{"track":"qa-plain","title":"Reading list","auto_file":true}`),
		FiledTo:   []byte(`{"kind":"space_file","track":"qa-plain","ref":"inbox/reading.md"}`),
		Attempts:  3,
		Error:     "model unavailable",
		UpdatedAt: updated,
	}
}

// TestCaptureWireMappingBidirectional proves the neutral contract and the
// persistence row map field-for-field in both directions with zero loss and no
// type coercion that changes a value. It is pure (no database) so it runs under
// -race in an environment without Postgres.
func TestCaptureWireMappingBidirectional(t *testing.T) {
	// db row -> wire record: every field lands with its strong type and value.
	row := sampleCapture()
	wire := toWireCapture(row)

	if wire.ID != captureswire.CaptureID(row.ID) || string(wire.ID) != row.ID {
		t.Errorf("ID = %q, want %q", wire.ID, row.ID)
	}
	if wire.ClientID != captureswire.ClientID(row.ClientID) {
		t.Errorf("ClientID = %q, want %q", wire.ClientID, row.ClientID)
	}
	if !wire.CreatedAt.Equal(row.CreatedAt) {
		t.Errorf("CreatedAt = %v, want %v", wire.CreatedAt, row.CreatedAt)
	}
	if wire.Source != assistantwire.CaptureSource(row.Source) || string(wire.Source) != row.Source {
		t.Errorf("Source = %q, want %q", wire.Source, row.Source)
	}
	if wire.Kind != assistantwire.CaptureKind(row.Kind) {
		t.Errorf("Kind = %q, want %q", wire.Kind, row.Kind)
	}
	if wire.Text != row.Text {
		t.Errorf("Text = %q, want %q", wire.Text, row.Text)
	}
	if wire.URL != row.URL {
		t.Errorf("URL = %q, want %q", wire.URL, row.URL)
	}
	if wire.SpaceHint != captureswire.SpaceSlug(row.SpaceHint) {
		t.Errorf("SpaceHint = %q, want %q", wire.SpaceHint, row.SpaceHint)
	}
	if wire.Status != assistantwire.CaptureStatus(row.Status) {
		t.Errorf("Status = %q, want %q", wire.Status, row.Status)
	}
	if !reflect.DeepEqual(wire.Sort, row.Sort) {
		t.Errorf("Sort = %v, want %v", wire.Sort, row.Sort)
	}
	if !reflect.DeepEqual(wire.FiledTo, row.FiledTo) {
		t.Errorf("FiledTo = %v, want %v", wire.FiledTo, row.FiledTo)
	}
	if wire.Attempts != row.Attempts {
		t.Errorf("Attempts = %d, want %d", wire.Attempts, row.Attempts)
	}
	if wire.Error != captureswire.ErrorText(row.Error) || string(wire.Error) != row.Error {
		t.Errorf("Error = %q, want %q", wire.Error, row.Error)
	}
	if !wire.UpdatedAt.Equal(row.UpdatedAt) {
		t.Errorf("UpdatedAt = %v, want %v", wire.UpdatedAt, row.UpdatedAt)
	}

	// wire -> db row must reproduce the original exactly (including time zones
	// and byte slices), so the adapter cannot drop or normalize a field.
	back := fromWireCapture(wire)
	if !reflect.DeepEqual(back, row) {
		t.Fatalf("db -> wire -> db changed the row:\n got %+v\nwant %+v", back, row)
	}

	// Start from the wire record and go the other way: wire -> db -> wire.
	wireAgain := toWireCapture(fromWireCapture(wire))
	if !reflect.DeepEqual(wireAgain, wire) {
		t.Fatalf("wire -> db -> wire changed the record:\n got %+v\nwant %+v", wireAgain, wire)
	}
}

// TestCaptureWireMappingNilAndEmpty covers the optional byte/error fields and the
// zero row: nil JSON stays nil (so coalesce keeps the column) and an empty error
// round-trips as "".
func TestCaptureWireMappingNilAndEmpty(t *testing.T) {
	zero := Capture{}
	w := toWireCapture(zero)
	if w.Sort != nil || w.FiledTo != nil {
		t.Fatalf("zero row JSON must stay nil, got sort=%v filed=%v", w.Sort, w.FiledTo)
	}
	if w.Error != "" || w.ID != "" || w.Status != "" {
		t.Fatalf("zero strong fields must be empty, got %+v", w)
	}
	if back := fromWireCapture(w); back.Sort != nil || back.FiledTo != nil || back.Error != "" {
		t.Fatalf("zero round trip = %+v", back)
	}

	// An explicitly empty (non-nil) byte slice and an empty error are preserved
	// as distinct from nil where the caller supplied them.
	empty := sampleCapture()
	empty.Sort = []byte{}
	empty.FiledTo = []byte{}
	empty.Error = ""
	we := toWireCapture(empty)
	if we.Sort == nil || we.FiledTo == nil {
		t.Fatalf("empty byte slices must stay non-nil through mapping")
	}
	if back := fromWireCapture(we); !reflect.DeepEqual(back.Sort, empty.Sort) ||
		!reflect.DeepEqual(back.FiledTo, empty.FiledTo) || back.Error != "" {
		t.Fatalf("empty slices/error round trip mismatch: %+v", back)
	}
}

// TestCaptureFilterWireMapping covers every Filter field and the nil/empty status
// semantics in both directions.
func TestCaptureFilterWireMapping(t *testing.T) {
	since := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	// Populated filter, db -> wire -> db.
	dbFilter := CaptureFilter{
		Statuses:     []string{string(assistantwire.CaptureNew), string(assistantwire.CaptureSorted)},
		UpdatedSince: since,
		Limit:        42,
	}
	wireFilter := toWireCaptureFilter(dbFilter)
	if len(wireFilter.Statuses) != 2 ||
		wireFilter.Statuses[0] != assistantwire.CaptureNew ||
		wireFilter.Statuses[1] != assistantwire.CaptureSorted {
		t.Errorf("wire statuses = %v", wireFilter.Statuses)
	}
	if !wireFilter.UpdatedSince.Equal(since) || wireFilter.Limit != 42 {
		t.Errorf("since/limit = %v/%d", wireFilter.UpdatedSince, wireFilter.Limit)
	}
	if back := toDBCaptureFilter(wireFilter); !reflect.DeepEqual(back, dbFilter) {
		t.Fatalf("filter round trip:\n got %+v\nwant %+v", back, dbFilter)
	}

	// nil statuses stay nil in both directions (the store reads nil as "any").
	if got := toWireCaptureFilter(CaptureFilter{}); got.Statuses != nil {
		t.Errorf("nil db statuses became %#v", got.Statuses)
	}
	if got := toDBCaptureFilter(captureswire.Filter{}); got.Statuses != nil {
		t.Errorf("nil wire statuses became %#v", got.Statuses)
	}

	// An explicitly empty (non-nil) status list stays non-nil.
	emptyWire := captureswire.Filter{Statuses: []assistantwire.CaptureStatus{}}
	if got := toDBCaptureFilter(emptyWire); got.Statuses == nil || len(got.Statuses) != 0 {
		t.Errorf("empty wire statuses = %#v, want non-nil empty", got.Statuses)
	}
	emptyDB := CaptureFilter{Statuses: []string{}}
	if got := toWireCaptureFilter(emptyDB); got.Statuses == nil || len(got.Statuses) != 0 {
		t.Errorf("empty db statuses = %#v, want non-nil empty", got.Statuses)
	}
}

// TestCapturesWireStoreSatisfiesPort pins the adapter to the neutral Store and
// keeps the embedded *DB reachable for the broad assistant interfaces.
func TestCapturesWireStoreSatisfiesPort(t *testing.T) {
	var _ captureswire.Store = (*CapturesWireStore)(nil)
	var _ captureswire.Reader = (*CapturesWireStore)(nil)
	var _ captureswire.Writer = (*CapturesWireStore)(nil)
	store := NewCapturesWireStore(&DB{})
	if store.DB == nil {
		t.Fatal("the embedded *DB must be retained for promotion")
	}
}
