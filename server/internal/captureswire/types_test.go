package captureswire_test

import (
	"context"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/captureswire"
)

// The id and enum fields are named types at the contract boundary: crossing the
// port requires an explicit conversion, so a bare string cannot be mistaken for
// a capture id or a status.
func TestStrongTypesCrossOnlyByConversion(t *testing.T) {
	var id captureswire.CaptureID = "cap_1234"
	if got := string(id); got != "cap_1234" {
		t.Fatalf("CaptureID string = %q", got)
	}
	var client captureswire.ClientID = "device-1"
	if string(client) != "device-1" {
		t.Fatalf("ClientID string = %q", client)
	}
	var slug captureswire.SpaceSlug = "qa-plain"
	if string(slug) != "qa-plain" {
		t.Fatalf("SpaceSlug string = %q", slug)
	}
	var errText captureswire.ErrorText = "boom"
	if string(errText) != "boom" {
		t.Fatalf("ErrorText string = %q", errText)
	}

	// The closed vocabularies stay the assistantwire ones, so the wire values are
	// identical to the HTTP contract.
	c := captureswire.Capture{
		ID:        captureswire.CaptureID("cap_1"),
		Source:    assistantwire.CaptureSource(assistantwire.CaptureSourceWatch),
		Kind:      assistantwire.CaptureKind(assistantwire.CaptureKindVoice),
		Status:    assistantwire.CaptureStatus(assistantwire.CaptureSorted),
		Error:     captureswire.ErrorText(""),
		CreatedAt: time.Unix(0, 0).UTC(),
	}
	if string(c.Source) != "watch" || string(c.Kind) != "voice" || string(c.Status) != "sorted" {
		t.Fatalf("enum wiring = %q/%q/%q", c.Source, c.Kind, c.Status)
	}
}

// fakeStore is a minimal Store recording its calls; it proves the port's exact
// signatures and that Store composes the two narrow planes.
type fakeStore struct {
	capturedFilter captureswire.Filter
	resultID       captureswire.CaptureID
}

func (f *fakeStore) Captures(_ context.Context, filter captureswire.Filter) ([]captureswire.Capture, error) {
	f.capturedFilter = filter
	return nil, nil
}

func (f *fakeStore) InsertCapture(_ context.Context, c captureswire.Capture) (captureswire.Capture, bool, error) {
	return c, true, nil
}

func (f *fakeStore) CapturesToSort(_ context.Context, _, _ int) ([]captureswire.Capture, error) {
	return nil, nil
}

func (f *fakeStore) SetCaptureResult(_ context.Context, id captureswire.CaptureID, _ assistantwire.CaptureStatus, _, _ []byte, _ string, _ bool) (bool, error) {
	f.resultID = id
	return true, nil
}

var (
	_ captureswire.Reader = (*fakeStore)(nil)
	_ captureswire.Writer = (*fakeStore)(nil)
	_ captureswire.Store  = (*fakeStore)(nil)
)

func TestStoreComposesReaderAndWriter(t *testing.T) {
	ctx := context.Background()
	st := &fakeStore{}
	var reader captureswire.Reader = st
	filter := captureswire.Filter{Statuses: []assistantwire.CaptureStatus{assistantwire.CaptureNew}, Limit: 7}
	if _, err := reader.Captures(ctx, filter); err != nil {
		t.Fatal(err)
	}
	if st.capturedFilter.Limit != 7 || len(st.capturedFilter.Statuses) != 1 ||
		st.capturedFilter.Statuses[0] != assistantwire.CaptureNew {
		t.Fatalf("filter not passed through: %+v", st.capturedFilter)
	}
	var writer captureswire.Writer = st
	if _, err := writer.SetCaptureResult(ctx, captureswire.CaptureID("cap_9"), assistantwire.CaptureFiled, nil, nil, "", false); err != nil {
		t.Fatal(err)
	}
	if st.resultID != "cap_9" {
		t.Fatalf("result id = %q", st.resultID)
	}
}
