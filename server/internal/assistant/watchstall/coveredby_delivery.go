// coveredby_delivery.go: delivery-time policy for persisted covered-by wakes.
package watchstall

import (
	"strings"
	"time"
)

// IsHealthWake reports whether a signal carries the routine non-terminal health
// advisory rather than the terminal look-back (empty reason). Root policy
// (outcomes mode, custody class) uses this to treat the two ladders differently.
func IsHealthWake(reason string) bool { return reason != "" }

// SourceGone reports whether a covered source is closed for good and must not
// receive look-backs or health revisits. A failed start is stored with DoneAt but
// still open and awaiting the owner's retry, so it is not gone until cancelled or
// independently superseded.
func SourceGone(done, failedStart bool) bool { return done && !failedStart }

// EpisodeFromMarkerKey extracts the canonical episode key (the health@<episode>
// segment) from a full MarkerKey. The durable marker key already names the episode,
// so it is the single source of truth at delivery time and needs no payload copy.
// It returns "" for terminal keys and legacy markers without an episode segment.
func EpisodeFromMarkerKey(markerKey string) string {
	for _, segment := range strings.Split(markerKey, ":") {
		if strings.HasPrefix(segment, EpisodePrefix) {
			return segment
		}
	}
	return ""
}

// HealthDelivery revalidates a persisted health wake against the target's live
// ledger at digest time. It returns the reason/hours to render and whether the
// entry is still valid. A terminal target always drops (the terminal look-back
// owns delivery). A target that has recovered or moved to a different stagnation
// episode drops: the stored advisory would otherwise assert a stale stall. A
// stored episode key empty marks a legacy signal, for which only the live stall
// gate applies. Hours are recomputed from the live episode so a delayed digest
// never shows a stale age.
func HealthDelivery(reason string, hours int, storedEpisodeKey string, idleSince, parkAt time.Time, parked, targetTerminal bool, now time.Time) (string, int, bool) {
	if targetTerminal || now.IsZero() {
		return "", 0, false
	}
	if reason == "" {
		reason = ReasonNoProgress
	}
	fire, liveReason, liveEpisode := HealthFire(idleSince, parkAt, now, parked, false, DefaultHealthAfter)
	if !fire {
		return "", 0, false
	}
	if storedEpisodeKey != "" && EpisodeKey(liveEpisode) != storedEpisodeKey {
		return "", 0, false
	}
	return liveReason, AgeHours(liveEpisode, now), true
}
