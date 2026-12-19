package cardpolicy

import (
	"net/url"
	"strings"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/connectorwire"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/lazyre"
	"github.com/nwverse/persona/server/internal/voicelint"
)

// InboxOwnership is the single parse of where a raised card belongs. The loader
// must distinguish a confirmed standalone conversation from one that belongs to an
// open supervised task and from a store/todo-read failure, which is unknown and must
// stay on the conservative Main route rather than being treated as standalone.
//
// It is a value type with a private field so it carries no domain primitive/record
// shape across the package boundary.
type InboxOwnership struct{ state uint8 }

const (
	ownershipUnknown uint8 = iota
	ownershipStandalone
	ownershipSupervised
)

// The three routing ownership values.
var (
	// OwnershipUnknown means the todo store could not be read; the caller fails
	// conservative (Main) and must not offload to a background reviewer.
	OwnershipUnknown = InboxOwnership{ownershipUnknown}
	// OwnershipStandalone means no open supervised to-do owns the session.
	OwnershipStandalone = InboxOwnership{ownershipStandalone}
	// OwnershipSupervised means an open (not accepted/cancelled) review to-do owns it.
	OwnershipSupervised = InboxOwnership{ownershipSupervised}
)

// InboxRouteFacts are the already-read facts the routing decision is made from. The
// Service owns origin-book, turn-history and todo reads; this type keeps the decision
// pure and matrix-testable. Fields are private; construct one with NewInboxRouteFacts.
type InboxRouteFacts struct {
	originInbox bool
	originKnown bool
	permission  bool
	turnKnown   bool
	unattended  bool
	ownership   InboxOwnership
}

// NewInboxRouteFacts builds the routing facts from the Service's live reads.
func NewInboxRouteFacts(originInbox, originKnown, permission, turnKnown, unattended bool, ownership InboxOwnership) InboxRouteFacts {
	return InboxRouteFacts{
		originInbox: originInbox, originKnown: originKnown, permission: permission,
		turnKnown: turnKnown, unattended: unattended, ownership: ownership,
	}
}

// OffloadInboxToBackground reports whether a card should be handed to the independent
// BackgroundSupervisor. Only a confirmed standalone, known-OriginInbox card qualifies.
// A permission card additionally needs a current unattended (non-owner) turn proof;
// other internal cards rely on the manager-owned Inbox origin. Unknown ownership or an
// unreadable turn stays on the existing conservative route.
func OffloadInboxToBackground(f InboxRouteFacts) bool {
	if f.ownership != OwnershipStandalone || !f.originKnown || !f.originInbox {
		return false
	}
	if f.permission {
		return f.turnKnown && f.unattended
	}
	return true
}

// StandaloneHoldEnabled reports whether a standalone agent permission gets the short
// app-answer hold instead of staying parked with its reviewer. Unattended Inbox cards
// keep the reviewer (and a gone-reviewer fallback) rather than handing back to the
// owner on the hold.
func StandaloneHoldEnabled(unattended bool) bool { return !unattended }

// Review state strings for an effective supervision review. They mirror the review
// lifecycle's accepted/cancelled states; a reopened or parked review stays open.
const (
	ReviewStateAccepted  = "accepted"
	ReviewStateCancelled = "cancelled"
)

// OwnershipFromState maps a single to-do parse and its effective review state to the
// three-state ownership. loaded is false when the store could not be read and the
// caller must fail conservative (Unknown). A successful read with no owning to-do or
// no supervision is Standalone; a finished (accepted/cancelled) review is also
// Standalone because the task no longer owns the card; any other open review is
// Supervised.
func OwnershipFromState(loaded, found, hasSupervision bool, state string) InboxOwnership {
	if !loaded {
		return OwnershipUnknown
	}
	if !found || !hasSupervision {
		return OwnershipStandalone
	}
	switch state {
	case ReviewStateAccepted, ReviewStateCancelled:
		return OwnershipStandalone
	default:
		return OwnershipSupervised
	}
}

// UnattendedOriginKind reports whether an origin book record names a manager-owned
// automated source rather than the owner's interactive conversation. Only these
// origins start an unattended, non-owner turn; a runtime title or Assistant flag does
// not grant another conversation authority.
func UnattendedOriginKind(origin string) bool {
	switch origin {
	case "task", "inbox", "spawned", "extension":
		return true
	default:
		return false
	}
}

// ScheduleTaskMatchesSession reports whether one schedule task is bound to sid on
// machine. Both the run binding (RunSessionID/RunMachineID) and the legacy session
// binding (SessionID/MachineID) are considered; every machine argument is already
// canonicalized by the caller because alias resolution is stateful.
func ScheduleTaskMatchesSession(runSessionID, runMachine, sessionID, taskMachine, sid, machine string) bool {
	if sid == "" || machine == "" {
		return false
	}
	return runSessionID == sid && runMachine == machine ||
		sessionID == sid && taskMachine == machine
}

// ManagerOwnedQuestion reports whether a question card was created by the manager's
// own work, review or tool-loop state machines. Such cards keep their existing
// owner-facing lifecycle even when no reviewer is configured.
func ManagerOwnedQuestion(kind, toolName string) bool {
	return kind == "question" &&
		(toolName == "persona_triage" || toolName == "persona_session_review" || toolName == "persona_tool_loop")
}

// BackgroundStartSucceeded reports whether a shared cold-start outcome can name a
// reviewer. A failed start, an empty id or a reviewer equal to the card's own session
// must fail closed rather than route the card to itself.
func BackgroundStartSucceeded(startErr error, id, sourceID string) bool {
	return startErr == nil && id != "" && id != sourceID
}

// opaqueCardPlaceholderRe matches bare card-only placeholders on legacy items whose
// connector did not populate ContentCoverage.
var (
	opaqueCardPlaceholderRe = lazyre.New(`(?i)^(?:\[(?:卡片|card)\]\s*)+$`) // i18n-ignore: detects bare opaque card placeholders across zh/en
	// backgroundHistoryHeaderRe marks where unverified older chat history begins inside rendered inbox context.
	backgroundHistoryHeaderRe = lazyre.New(`(?im)^[ \t]*background history[^\n]*:`)
)

const maxGroundingSuggestionLinks = 5

// EffectiveContentCoverage returns the item's classified content coverage and machine reason.
// Legacy items without an explicit ContentCoverage fall back to opaque only when the newest
// preview is literally a bare card placeholder.
func EffectiveContentCoverage(conn *assistantwire.InboxConnector, preview string) (connectorwire.ContentCoverage, string) {
	if conn != nil && conn.ContentCoverage != "" {
		return conn.ContentCoverage, conn.ContentCoverageReason
	}
	if opaqueCardPlaceholderRe.MatchString(strings.TrimSpace(preview)) {
		return connectorwire.ContentCoverageOpaque, "card_opaque"
	}
	return connectorwire.ContentCoverageUnknown, ""
}

// NeedsReplyGroundingCheck reports whether outbound reply drafts for this item must pass
// deterministic post-generation identifier grounding against verified current-item evidence.
func NeedsReplyGroundingCheck(conn *assistantwire.InboxConnector, preview string) bool {
	cov, _ := EffectiveContentCoverage(conn, preview)
	return cov == connectorwire.ContentCoveragePartial || cov == connectorwire.ContentCoverageOpaque
}

// EvaluateInboxReplyGrounding checks whether candidate introduces high-specificity external
// identifiers (tickets, incidents, orders, opaque IDs, service triples, URLs, or P0-P3/SEV0-SEV3
// severities) absent from verified current-item evidence when content coverage is partial or opaque.
// Knowledge base, memory, and unverified background history are deliberately excluded from verified
// sources. When ungrounded identifiers are found, downgraded is true and the caller must convert
// the reply suggestion into a handback carrying the localized text/note and original card link.
func EvaluateInboxReplyGrounding(
	lang i18n.Lang,
	conn *assistantwire.InboxConnector,
	title, preview, contextText, candidate, ownerInstruction string,
	existingLinks []assistantwire.InboxSuggestionLink,
) (downgraded bool, handbackText, handbackNote string, links []assistantwire.InboxSuggestionLink, cov connectorwire.ContentCoverage, reason string, ungroundedCount int) {
	cov, reason = EffectiveContentCoverage(conn, preview)
	if cov != connectorwire.ContentCoveragePartial && cov != connectorwire.ContentCoverageOpaque {
		return false, "", "", existingLinks, cov, reason, 0
	}
	verified := make([]string, 0, 8)
	verified = append(verified, title, preview, stripContextBackgroundHistory(contextText), ownerInstruction)
	if conn != nil {
		verified = append(verified, conn.URL, conn.OpenURL)
		if conn.Oncall != nil {
			verified = append(verified, conn.Oncall.TicketRef, string(conn.Oncall.Severity))
		}
	}
	ungrounded := voicelint.UngroundedIdentifiers(candidate, verified...)
	if len(ungrounded) == 0 {
		return false, "", "", existingLinks, cov, reason, 0
	}
	mergedLinks := prependOriginalCardLink(lang, conn, existingLinks)
	return true,
		i18n.T(lang, "assistant-inbox.grounding_handback_text"),
		i18n.T(lang, "assistant-inbox.grounding_handback_note"),
		mergedLinks,
		cov,
		reason,
		len(ungrounded)
}

func prependOriginalCardLink(lang i18n.Lang, conn *assistantwire.InboxConnector, existing []assistantwire.InboxSuggestionLink) []assistantwire.InboxSuggestionLink {
	origURL := originalCardHTTPURL(conn)
	out := make([]assistantwire.InboxSuggestionLink, 0, min(len(existing)+1, maxGroundingSuggestionLinks))
	seen := make(map[string]bool, maxGroundingSuggestionLinks)
	if origURL != "" {
		out = append(out, assistantwire.InboxSuggestionLink{
			Title: i18n.T(lang, "assistant-inbox.grounding_open_original"),
			URL:   origURL,
		})
		seen[origURL] = true
	}
	for _, l := range existing {
		if len(out) >= maxGroundingSuggestionLinks {
			break
		}
		u := strings.TrimSpace(l.URL)
		if u == "" || seen[u] {
			continue
		}
		seen[u] = true
		out = append(out, l)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func originalCardHTTPURL(conn *assistantwire.InboxConnector) string {
	if conn == nil {
		return ""
	}
	for _, raw := range []string{conn.OpenURL, conn.URL} {
		u := strings.TrimSpace(raw)
		if u == "" {
			continue
		}
		parsed, err := url.Parse(u)
		if err != nil || parsed.Host == "" || parsed.User != nil {
			continue
		}
		scheme := strings.ToLower(parsed.Scheme)
		if scheme == "https" || scheme == "http" {
			return u
		}
	}
	return ""
}

// stripContextBackgroundHistory removes unverified earlier chat history sections from an item's
// rendered context so historical tickets/IDs inside Background history can never ground a reply.
func stripContextBackgroundHistory(contextText string) string {
	s := contextText
	if loc := backgroundHistoryHeaderRe.FindStringIndex(s); loc != nil {
		s = s[:loc[0]]
	}
	for _, marker := range []string{"—— 新消息 ——", "—— New messages ——", "—— 新着メッセージ ——"} { // i18n-ignore: legacy inbox new-activity separator across zh/en/ja
		if idx := strings.LastIndex(s, marker); idx >= 0 {
			s = s[idx+len(marker):]
		}
	}
	return strings.TrimSpace(s)
}
