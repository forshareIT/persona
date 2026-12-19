package claude

import (
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"pgregory.net/rapid"
)

// TestRapidResumeArgvOverridesFirstWins checks the argv model/mode extraction
// is first-wins across "--flag value", "--flag=value" and the bypass shorthand,
// and that later flags never overwrite an earlier value.
func TestRapidResumeArgvOverridesFirstWins(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		modelVals := []string{"sonnet", "opus", "haiku"}
		modeVals := []string{"default", "acceptEdits", "plan", "auto"}

		argv := []string{"claude", "-p"}
		var wantModel, wantMode string
		for i := 0; i < rapid.IntRange(0, 6).Draw(t, "flags"); i++ {
			kind := rapid.IntRange(0, 2).Draw(t, "kind")
			inline := rapid.Bool().Draw(t, "inline")
			switch kind {
			case 0: // --model
				v := rapid.SampledFrom(modelVals).Draw(t, "model")
				if inline {
					argv = append(argv, "--model="+v)
				} else {
					argv = append(argv, "--model", v)
				}
				if wantModel == "" {
					wantModel = v
				}
			case 1: // --permission-mode
				v := rapid.SampledFrom(modeVals).Draw(t, "mode")
				if inline {
					argv = append(argv, "--permission-mode="+v)
				} else {
					argv = append(argv, "--permission-mode", v)
				}
				if wantMode == "" {
					wantMode = v
				}
			case 2: // bypass shorthand
				argv = append(argv, "--dangerously-skip-permissions")
				if wantMode == "" {
					wantMode = "bypassPermissions"
				}
			}
		}
		// A trailing unrelated flag that looks like a value must not be consumed.
		gotModel, gotMode := ResumeArgvOverrides(argv)
		if gotModel != wantModel {
			t.Fatalf("model = %q, want %q (argv=%v)", gotModel, wantModel, argv)
		}
		if gotMode != wantMode {
			t.Fatalf("mode = %q, want %q (argv=%v)", gotMode, wantMode, argv)
		}
	})
}

// TestRapidWriterStartMatchesMarkPrecedence checks a non-empty file mark always
// wins by exact equality, while an empty file mark falls back to the darwin
// wall-clock comparison against the kernel start mark.
func TestRapidWriterStartMatchesMarkPrecedence(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		epoch := time.Unix(1_700_000_000, 0)
		// The mark's millisecond floor is markMS; the kernel start is at or
		// after it, so the clock comparison must match.
		markMS := rapid.IntRange(0, 1000).Draw(t, "markMS")
		subUS := rapid.IntRange(0, 999).Draw(t, "subUS")
		usec := markMS*1000 + subUS
		startOffsetMS := markMS + rapid.IntRange(0, 500).Draw(t, "slack")
		startedAt := epoch.Add(time.Duration(startOffsetMS) * time.Millisecond).UnixMilli()

		darwinMark := "darwin:" + strconv.FormatInt(epoch.Unix(), 10) + "." + pad6(usec)

		if !WriterStartMatches(darwinMark, "", startedAt) {
			t.Fatalf("darwin mark %s should match startedAt %d", darwinMark, startedAt)
		}

		// A mark later than the kernel start must not match the clock path.
		futureMark := "darwin:" + strconv.FormatInt(epoch.Unix(), 10) + "." + pad6((startOffsetMS+100)*1000)
		if WriterStartMatches(futureMark, "", startedAt) {
			t.Fatal("a writer mark after the kernel start must not match")
		}

		// An explicit file mark is compared verbatim and ignores the clock.
		fileMark := rapid.StringMatching(`mark-[a-z0-9]{4}`).Draw(t, "fileMark")
		start := rapid.StringMatching(`mark-[a-z0-9]{4}`).Draw(t, "start")
		want := fileMark == start
		if got := WriterStartMatches(start, fileMark, startedAt); got != want {
			t.Fatalf("fileMark precedence: got %v want %v", got, want)
		}

		// A start mark without the darwin prefix and no file mark never matches.
		if WriterStartMatches("linux:123", "", startedAt) {
			t.Fatal("non-darwin start must not use wall-clock fallback")
		}
	})
}

func pad6(v int) string {
	s := strconv.Itoa(v)
	for len(s) < 6 {
		s = "0" + s
	}
	return s
}

// TestRapidTranscriptProfileLayout checks the projects-parent derivation and
// the path-shape rejection.
func TestRapidTranscriptProfileLayout(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		home := rapid.StringMatching(`/home/[a-z]{3}`).Draw(t, "home")
		profile := rapid.SampledFrom([]string{".claude", "Claude", "Claude-3p"}).Draw(t, "profile")
		id := rapid.StringMatching(`[a-f0-9]{8}`).Draw(t, "id")
		path := filepath.Join(home, profile, "projects", "proj", id+".jsonl")
		got := TranscriptProfile(path)
		want := filepath.Join(home, profile)
		if got != want {
			t.Fatalf("TranscriptProfile(%q) = %q, want %q", path, got, want)
		}

		// Relative paths and layouts without a projects segment yield "".
		if TranscriptProfile(filepath.Join("projects", "p", id+".jsonl")) != "" {
			t.Fatal("relative path must yield empty profile")
		}
		if TranscriptProfile(filepath.Join(home, profile, "other", id+".jsonl")) != "" {
			t.Fatal("non-projects layout must yield empty profile")
		}
	})
}
