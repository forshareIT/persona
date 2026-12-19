package watchstall

import (
	"time"

	"github.com/nwverse/persona/server/internal/prompts"
)

// Kind is the supervision signal kind shared by the terminal look-back and the non-terminal
// health revisit: both are one covered-by family. The root aliases it into its signal constant.
const Kind = "covered_by_done"

// AgeHours rounds the elapsed stagnation age up to a whole hour for the advisory wording, with a
// floor of one so a freshly crossed bound never renders "0 hours".
func AgeHours(idleSince, now time.Time) int {
	h := int(now.Sub(idleSince).Hours())
	if h < 1 {
		return 1
	}
	return h
}

// DoneEntry builds the terminal look-back supervision entry from neutral values the root derived
// from its Todo ledger. The root only adds task context and routing.
func DoneEntry(lang, sourceID, sourceTitle, targetID, targetTitle, outcome string, doneWhen []string, link string, quiet bool) prompts.SuperviseEntry {
	text := prompts.RenderCoveredByDoneWake(prompts.CoveredByDoneWake{
		Language: lang, SourceID: sourceID, SourceTitle: sourceTitle,
		TargetID: targetID, TargetTitle: targetTitle, Outcome: outcome,
	})
	return prompts.SuperviseEntry{
		ID: sourceID, Title: sourceTitle, Kind: Kind, DoneWhen: doneWhen,
		Link: link, Quiet: quiet, CoveredByDone: text,
	}
}

// HealthEntry builds the de-duplicated non-terminal health revisit entry. It rides the same
// CoveredByDone digest slot so the supervision template and dedup family need no new kind; reason
// is one of the component reason constants and hours the rounded stagnation age.
func HealthEntry(lang, sourceID, sourceTitle, targetID, targetTitle, reason string, hours int, doneWhen []string, link string, quiet bool) prompts.SuperviseEntry {
	text := prompts.RenderCoveredByHealthWake(prompts.CoveredByHealthWake{
		Language: lang, SourceID: sourceID, SourceTitle: sourceTitle,
		TargetID: targetID, TargetTitle: targetTitle, Reason: reason, Hours: hours,
	})
	return prompts.SuperviseEntry{
		ID: sourceID, Title: sourceTitle, Kind: Kind, DoneWhen: doneWhen,
		Link: link, Quiet: quiet, CoveredByDone: text, Minutes: hours * 60,
	}
}

// EntryForSignal builds the right covered-by entry for a persisted wake payload. healthReason==""
// is the terminal look-back; otherwise it is the non-terminal health revisit. The root supplies
// the neutral ledger facts, including the stored episode key and the target's live park/baseline
// anchors; the component owns validity classification and rendering. ok=false means drop (a stale
// health wake whose target recovered, changed episode or turned terminal); retry=true asks for a
// later sweep (terminal wake before the target is terminal).
func EntryForSignal(lang, sourceID, sourceTitle, targetID, targetTitle, healthReason string, healthHours int, healthEpisodeKey string, idleSince, parkAt time.Time, parked, targetTerminal bool, terminalOutcome string, doneWhen []string, link string, quiet bool, now time.Time) (e prompts.SuperviseEntry, ok, retry bool) {
	if healthReason != "" {
		reason, hours, valid := HealthDelivery(healthReason, healthHours, healthEpisodeKey, idleSince, parkAt, parked, targetTerminal, now)
		if !valid {
			return prompts.SuperviseEntry{}, false, false
		}
		return HealthEntry(lang, sourceID, sourceTitle, targetID, targetTitle, reason, hours, doneWhen, link, quiet), true, false
	}
	if !targetTerminal {
		return prompts.SuperviseEntry{}, false, true
	}
	return DoneEntry(lang, sourceID, sourceTitle, targetID, targetTitle, terminalOutcome, doneWhen, link, quiet), true, false
}
