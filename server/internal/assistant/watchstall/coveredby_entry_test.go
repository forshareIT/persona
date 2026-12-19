package watchstall

import (
	"strings"
	"testing"
	"time"
)

func TestHealthEntryRendersBothLanguages(t *testing.T) {
	for _, tc := range []struct {
		lang   string
		reason string
		want   string
	}{
		{"English", ReasonLongPark, "parked without progress"},
		{"Simplified Chinese", ReasonNoProgress, "without recorded progress"},
	} {
		e := HealthEntry(tc.lang, "todo_src", "Investigation", "todo_tgt", "Landing", tc.reason, 7, nil, "https://hub/todo_src", false)
		if e.Kind != Kind {
			t.Fatalf("Kind = %q, want shared %q", e.Kind, Kind)
		}
		if e.CoveredByDone == "" || !strings.Contains(e.CoveredByDone, "todo_src") || !strings.Contains(e.CoveredByDone, "todo_tgt") {
			t.Fatalf("rendered entry missing refs: %q", e.CoveredByDone)
		}
		if !strings.Contains(e.CoveredByDone, tc.want) {
			t.Fatalf("reason %q rendering missing %q:\n%s", tc.reason, tc.want, e.CoveredByDone)
		}
		if e.Minutes != 7*60 {
			t.Fatalf("Minutes = %d, want %d", e.Minutes, 7*60)
		}
	}
}

func TestDoneEntryKeepsTerminalWording(t *testing.T) {
	e := DoneEntry("English", "todo_src", "S", "todo_tgt", "T", "done", nil, "https://h", false)
	if !strings.Contains(e.CoveredByDone, "been completed") {
		t.Fatalf("terminal wording changed: %q", e.CoveredByDone)
	}
}

func TestAgeHoursFloorAndRound(t *testing.T) {
	now := fixedNow()
	if h := AgeHours(now.Add(-30*time.Minute), now); h != 1 {
		t.Fatalf("sub-hour age floor = %d, want 1", h)
	}
	if h := AgeHours(now.Add(-7*time.Hour-20*time.Minute), now); h != 7 {
		t.Fatalf("age hours = %d, want 7 (truncated)", h)
	}
}

func TestEntryForSignalRouting(t *testing.T) {
	now := fixedNow()
	idle := now.Add(-8 * time.Hour)
	// Non-terminal health wake renders the health wording and is valid (legacy signal,
	// empty stored episode key: the live stall gate still fires on the old baseline).
	e, ok, retry := EntryForSignal("English", "s", "S", "t", "T", ReasonNoProgress, 0, "", idle, time.Time{}, false, false, "done", nil, "u", false, now)
	if !ok || retry || !strings.Contains(e.CoveredByDone, "without recorded progress") {
		t.Fatalf("health routing ok=%v retry=%v text=%q", ok, retry, e.CoveredByDone)
	}
	// A stale health wake whose target just turned terminal is dropped (terminal look-back owns it).
	if _, ok, _ := EntryForSignal("English", "s", "S", "t", "T", ReasonNoProgress, 8, "", idle, time.Time{}, false, true, "done", nil, "u", false, now); ok {
		t.Fatal("health entry after terminal transition must be dropped")
	}
	// Terminal wake while target still open is a transient retry, not a render.
	if _, ok, retry := EntryForSignal("English", "s", "S", "t", "T", "", 0, "", idle, time.Time{}, false, false, "done", nil, "u", false, now); ok || !retry {
		t.Fatalf("terminal wake before terminal state must retry, ok=%v retry=%v", ok, retry)
	}
	// Terminal wake once terminal renders the done wording.
	e, ok, retry = EntryForSignal("English", "s", "S", "t", "T", "", 0, "", idle, time.Time{}, false, true, "cancelled", nil, "u", false, now)
	if !ok || retry || !strings.Contains(e.CoveredByDone, "been cancelled") {
		t.Fatalf("terminal routing ok=%v retry=%v text=%q", ok, retry, e.CoveredByDone)
	}
}

func TestEntryForSignalEpisodeRevalidation(t *testing.T) {
	now := fixedNow()
	episode := now.Add(-6 * time.Hour)
	// Same episode as the persisted key renders and recomputes age.
	e, ok, _ := EntryForSignal("English", "s", "S", "t", "T", ReasonLongPark, 5, EpisodeKey(episode),
		now.Add(-10*time.Hour), episode, true, false, "done", nil, "u", false, now)
	if !ok || !strings.Contains(e.CoveredByDone, "parked without progress") {
		t.Fatalf("same-episode health should render, ok=%v text=%q", ok, e.CoveredByDone)
	}
	// The episode changed to a fresh re-park: the old advisory is dropped.
	if _, ok, _ := EntryForSignal("English", "s", "S", "t", "T", ReasonLongPark, 7, EpisodeKey(now.Add(-8*time.Hour)),
		now.Add(-20*time.Minute), now.Add(-30*time.Minute), true, false, "done", nil, "u", false, now); ok {
		t.Fatal("health entry for a changed episode must be dropped")
	}
}
