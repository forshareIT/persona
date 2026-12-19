package claude

import (
	"errors"
	"testing"

	"pgregory.net/rapid"
)

// TestRapidGoneLooksConsecutiveReset models the consecutive "pane gone"
// counter: a gone look increments, any present look resets it to zero.
func TestRapidGoneLooksConsecutiveReset(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		n := 0
		for i := 0; i < rapid.IntRange(1, 200).Draw(t, "looks"); i++ {
			gone := rapid.Bool().Draw(t, "gone")
			got := GoneLooks(n, gone)
			want := 0
			if gone {
				want = n + 1
			}
			if got != want {
				t.Fatalf("GoneLooks(%d,%v) = %d, want %d", n, gone, got, want)
			}
			n = got
		}
	})
}

// TestRapidStalledWrapsReason checks the stalled error preserves its cause via
// errors.As/Unwrap and IsStalled, including nested wrapping.
func TestRapidStalledWrapsReason(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		reason := errors.New(rapid.StringMatching(`stall-[a-z0-9]{5}`).Draw(t, "reason"))
		s := NewStalled(reason)
		if !IsStalled(s) {
			t.Fatal("IsStalled(NewStalled) = false")
		}
		if !errors.Is(s, reason) {
			t.Fatal("Stalled does not wrap its reason with errors.Is")
		}
		wrapped := wrapForTest(s)
		if !IsStalled(wrapped) {
			t.Fatal("IsStalled(wrapped) = false")
		}
		var target *Stalled
		if !errors.As(wrapped, &target) {
			t.Fatal("errors.As cannot find *Stalled through wrap")
		}
		if target.Error() != reason.Error() {
			t.Fatalf("Error() = %q, want %q", target.Error(), reason.Error())
		}
		if IsStalled(errors.New("other")) {
			t.Fatal("IsStalled matched an unrelated error")
		}
	})
}

func wrapForTest(err error) error { return &wrapTestError{err: err} }

type wrapTestError struct{ err error }

func (e *wrapTestError) Error() string { return "wrapped: " + e.err.Error() }
func (e *wrapTestError) Unwrap() error { return e.err }
