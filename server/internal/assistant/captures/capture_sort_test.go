package captures

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/assistant/infotagcap"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/captureswire"
	"github.com/nwverse/persona/server/internal/prompts"
)

// sortHost is a Host that only normalizes categories, against the manager's five (the root's infoCategories).
type sortHost struct{ Host }

func (sortHost) NormalCategories(cats []string) ([]string, bool) {
	return infotagcap.Normalize(cats, []string{"health", "finance", "relationships", "emotion", "legal_id"})
}

// slugTrack is a track that has only its slug.
type slugTrack struct {
	Track
	slug string
}

func (t slugTrack) Slug() string { return t.slug }

// sortModel answers every call with answer, keeping what it was sent.
type sortModel struct {
	answer       string
	system, user []string
}

func (m *sortModel) JSON(_ context.Context, system, user string, out any) error {
	m.system, m.user = append(m.system, system), append(m.user, user)
	return json.Unmarshal([]byte(m.answer), out)
}

// A sorting call (#13502) sends the sorting prompt (the root's TestCaptureSortPrompt holds it byte for byte); the note
// goes as data in the user message, cut at 2,000 characters; an answer keeps only known categories, a known track and
// action, a confidence between 0 and 1.
func TestCaptureSortCall(t *testing.T) {
	ctx := context.Background()
	s := New(sortHost{}, &Work{})
	m := &sortModel{answer: `{"space":"qa-plain","confidence":1.7,"action":"later","title":"  A placeholder\ntitle ","deep":true,"categories":["Finance","someday"]}`}
	note := captureNote(captureswire.Capture{Text: strings.Repeat("x", captureNoteMax+10), URL: "https://example.com/qa"})
	if len([]rune(note)) != captureNoteMax {
		t.Fatalf("note of %d characters", len([]rune(note)))
	}
	in := captureSortInput{Note: "qa: <a placeholder> & note", Source: assistantwire.CaptureSourceWatch,
		Spaces: []captureSpace{{Slug: "qa-plain", Title: "QA plain"}}}
	a, err := s.sortCaptureWith(ctx, m, in)
	if err != nil || !slices.Equal(a.Categories, []string{"finance"}) {
		t.Fatalf("answer %+v, %v", a, err)
	}
	if m.system[0] != prompts.RenderCaptureSort() {
		t.Error("the system prompt is not the template")
	}
	if want := `{"note":"qa: <a placeholder> & note","source":"watch","spaces":[{"slug":"qa-plain","title":"QA plain"}]}`; m.user[0] != want {
		t.Errorf("user message = %s, want %s", m.user[0], want)
	}
	targets := []Track{slugTrack{slug: "qa-plain"}, slugTrack{slug: "qa-finance"}}
	got := captureSortOf(a, targets, "")
	if got.Track != "qa-plain" || got.Confidence != 1 || got.Action != "keep" || got.Title != "A placeholder title" || !got.Deep || !got.AutoFile {
		t.Errorf("sorted = %+v", got)
	}
	unsure := "qa-plain"
	if got := captureSortOf(captureSortAnswer{Space: &unsure, Confidence: 0.79, Action: "research"}, targets, ""); got.AutoFile || got.Track != "qa-plain" || got.Action != "research" {
		t.Errorf("an unsure answer = %+v: sorted, left for the user", got)
	}
	other := "qa-elsewhere"
	if got := captureSortOf(captureSortAnswer{Space: &other, Confidence: 0.99}, targets, ""); got.Track != "" || got.AutoFile {
		t.Errorf("a track that takes no captures = %+v", got)
	}
	if got := captureSortOf(captureSortAnswer{Confidence: 0.1}, targets, "qa-finance"); got.Track != "qa-finance" || !got.AutoFile {
		t.Errorf("the user's choice = %+v: filed there", got)
	}
}
