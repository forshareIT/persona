package watchstall

import (
	"testing"
	"time"
)

func TestIsHealthWakeDistinguishesAdvisoryFromTerminal(t *testing.T) {
	if !IsHealthWake(ReasonLongPark) {
		t.Fatal("a non-empty health reason is the routine advisory")
	}
	if IsHealthWake("") {
		t.Fatal("an empty health reason is the terminal look-back")
	}
}

func TestSourceGoneKeepsFailedStartOpen(t *testing.T) {
	cases := []struct {
		name        string
		done        bool
		failedStart bool
		want        bool
	}{
		{"open", false, false, false},
		{"normal done", true, false, true},
		{"cancelled", true, false, true},
		{"failed start stays open for retry", true, true, false},
	}
	for _, c := range cases {
		if got := SourceGone(c.done, c.failedStart); got != c.want {
			t.Errorf("%s: SourceGone=%v want %v", c.name, got, c.want)
		}
	}
}

func TestHealthDeliverySameEpisodeRecomputesAge(t *testing.T) {
	now := fixedNow()
	episode := now.Add(-6 * time.Hour)
	stored := EpisodeKey(episode)
	// Queued at a younger age; delivery lands later. Same continuous park episode must
	// stay valid and carry the recomputed delivery age.
	reason, hours, valid := HealthDelivery(ReasonLongPark, 5, stored, now.Add(-10*time.Hour), episode, true, false, now)
	if !valid {
		t.Fatal("same stagnation episode must remain deliverable")
	}
	if reason != ReasonLongPark {
		t.Fatalf("reason = %q, want long_park", reason)
	}
	if hours != 6 {
		t.Fatalf("delivery hours = %d, want recomputed 6", hours)
	}
}

func TestHealthDeliveryDropsWhenEpisodeChanged(t *testing.T) {
	now := fixedNow()
	oldEpisode := now.Add(-8 * time.Hour)
	// A fresh re-park episode only 30m old with a fresh generic baseline: the live
	// target no longer meets the 4h bound for any episode.
	_, _, valid := HealthDelivery(ReasonLongPark, 7, EpisodeKey(oldEpisode),
		now.Add(-20*time.Minute), now.Add(-30*time.Minute), true, false, now)
	if valid {
		t.Fatal("a wake queued for an old episode must be dropped after the episode changes")
	}
}

func TestHealthDeliveryDropsWhenBaselineEpisodeDiffers(t *testing.T) {
	now := fixedNow()
	oldEpisode := now.Add(-8 * time.Hour)
	// New park anchor is recent but the stale generic baseline is still old: the live
	// decision now names the baseline episode, not the stored long-park episode.
	_, _, valid := HealthDelivery(ReasonLongPark, 7, EpisodeKey(oldEpisode),
		now.Add(-9*time.Hour), now.Add(-30*time.Minute), true, false, now)
	if valid {
		t.Fatal("stored episode must match the live episode before delivery")
	}
}

func TestHealthDeliveryDropsWhenRecoveredOrTerminal(t *testing.T) {
	now := fixedNow()
	episode := now.Add(-6 * time.Hour)
	stored := EpisodeKey(episode)
	// Unparked and a fresh baseline: the stall has cleared before delivery.
	if _, _, valid := HealthDelivery(ReasonLongPark, 5, stored, now.Add(-20*time.Minute), time.Time{}, false, false, now); valid {
		t.Fatal("a recovered target must not receive the stale health advisory")
	}
	// Terminal transition owns the delivery; the terminal look-back handles it.
	if _, _, valid := HealthDelivery(ReasonLongPark, 5, stored, now.Add(-10*time.Hour), episode, true, true, now); valid {
		t.Fatal("a health wake after terminal transition must be dropped")
	}
}

func TestHealthDeliveryLegacySignalWithoutEpisode(t *testing.T) {
	now := fixedNow()
	// Signals persisted before the episode field existed carry an empty key: keep the
	// wake when the target is still stalled, but never resurrect a recovered one.
	if _, _, valid := HealthDelivery(ReasonNoProgress, 5, "", now.Add(-8*time.Hour), time.Time{}, false, false, now); !valid {
		t.Fatal("legacy health signal with a still-stalled target must remain valid")
	}
	if _, _, valid := HealthDelivery(ReasonNoProgress, 5, "", now.Add(-10*time.Minute), time.Time{}, false, false, now); valid {
		t.Fatal("legacy health signal for a fresh target must be dropped")
	}
}
