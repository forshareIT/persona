package fleetview

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/nwverse/persona/sdk/go/wire"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/textfmt"
)

// InteractionText is what a card of ix says, for tagging it on its way out: what it asks first, its titles and the
// terminal last.
func InteractionText(ix proto.Interaction) string {
	parts := []string{ix.Summary}
	if ix.Delegate != nil {
		for _, link := range ix.Delegate.Links {
			parts = append(parts, link.Label, link.URL)
		}
	}
	for _, q := range ix.Questions {
		parts = append(parts, q.Header, q.Question, q.Body)
		for _, o := range q.Options {
			parts = append(parts, o.Label, o.Description)
		}
	}
	parts = append(parts, ix.Plan, ix.Reason, ix.EditableText, ix.ReviewReport, wire.ContextViewPolicyText(ix.ContextView))
	for _, o := range ix.SenderOptions {
		parts = append(parts, o.Label, o.Detail, o.UnavailableReason, o.Hint)
	}
	if ix.Elicitation != nil {
		parts = append(parts, ix.Elicitation.Message)
	}
	parts = append(parts, jsonStrings(proto.RedactArgs(ix.ToolInput))...)
	parts = append(parts, ix.SessionTitle, ix.TaskTitle, ix.Screen)
	var out []string
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, "\n")
}

// EndedText says in l why a card is no longer pending, from interactions.get's status or non-applied reason.
func EndedText(l i18n.Lang, status, fallback string) string {
	switch status {
	case "expired":
		return i18n.T(l, "assistant-feishu_cards.card_expired")
	case "cancelled":
		return i18n.T(l, "assistant-feishu_cards.card_withdrawn")
	case "stale":
		return i18n.T(l, "assistant-answered.ended_stale")
	case "not_applied":
		return i18n.T(l, "assistant-answered.ended_not_applied")
	case "caller_gone":
		return i18n.T(l, "assistant-answered.ended_caller_gone")
	case "failed":
		return i18n.T(l, "assistant-answered.ended_failed")
	}
	return i18n.T(l, fallback)
}

// EndedReasonMeta maps a stored terminal outcome (status + synthetic dismiss resolution)
// to its structured HTTP 410 code, channel resolve reason, and localized i18n message key.
func EndedReasonMeta(status string, kept *proto.Resolution) (code, reason, msgKey string) {
	if status != "cancelled" || kept == nil || !kept.Dismiss || kept.AnsweredBy != "" {
		return "", "", ""
	}
	switch kept.Reason {
	case "stale":
		return "approval_stale", "stale", "assistant-answered.ended_stale"
	case "not_applied":
		return "approval_not_applied", "not_applied", "assistant-answered.ended_not_applied"
	case "caller_gone":
		return "approval_cancelled", "caller_gone", "assistant-answered.ended_caller_gone"
	}
	return "", "", ""
}

// EndedError returns a localized user-facing i18n message carried by err when present,
// otherwise falling back to fallbackKey so HTTP 410 responses never leak raw internal errors.
func EndedError(err error, fallbackKey string) error {
	var m *i18n.Message
	if errors.As(err, &m) {
		return m
	}
	return i18n.Err(fallbackKey)
}

// EndedErrorText formats a terminal not-pending error message in default text.
func EndedErrorText(msg error, id string, base error) string {
	if msg != nil {
		return msg.Error()
	}
	return fmt.Sprintf("interaction %s is %v", id, base)
}

// EndedLocalized formats a terminal not-pending error message in language l.
func EndedLocalized(l i18n.Lang, msg error, id string, base error) string {
	if msg != nil {
		return i18n.Localize(msg, l)
	}
	return fmt.Sprintf("interaction %s is %v", id, base)
}

// ResolutionText says in l how an interaction was answered, for its closed card. An answer someone other than the user
// gave (AnsweredBy: the assistant or a supervisor, the recommendation taken at a deadline, the terminal) says who gave
// it, so it never reads as the user's own "Allowed" or "Denied".
func ResolutionText(l i18n.Lang, ix proto.Interaction, r proto.Resolution) string {
	how := AnswerText(l, ix, r)
	switch r.AnsweredBy {
	case "":
		return how
	case proto.AnsweredByAssistant:
		return i18n.T(l, "assistant-feishu_cards.by_assistant", i18n.Args{"how": how})
	case proto.AnsweredByDefault:
		return i18n.T(l, "assistant-feishu_cards.by_default", i18n.Args{"how": how})
	case proto.AnsweredByTerminal:
		return i18n.T(l, "assistant-feishu_cards.by_terminal", i18n.Args{"how": how})
	case proto.AnsweredByTimeout:
		return i18n.T(l, "assistant-feishu_cards.by_timeout", i18n.Args{"how": how})
	}
	return i18n.T(l, "assistant-feishu_cards.by_other", i18n.Args{"how": how})
}

// AnswerText is ResolutionText without who answered.
func AnswerText(l i18n.Lang, ix proto.Interaction, r proto.Resolution) string {
	switch {
	case r.Dismiss && r.Reason == proto.DismissedInChat && r.AnsweredBy == "":
		return i18n.T(l, "assistant-feishu_cards.replied_in_chat")
	case r.Dismiss && r.Reason == proto.DismissedExpired && r.AnsweredBy == "":
		return i18n.T(l, "assistant-feishu_cards.moved_to_todos")
	case r.Dismiss && r.Reason == "stale" && r.AnsweredBy == "":
		return i18n.T(l, "assistant-answered.ended_stale")
	case r.Dismiss && r.Reason == "not_applied" && r.AnsweredBy == "":
		return i18n.T(l, "assistant-answered.ended_not_applied")
	case r.Dismiss && r.Reason == "caller_gone" && r.AnsweredBy == "":
		return i18n.T(l, "assistant-answered.ended_caller_gone")
	case r.Dismiss:
		return i18n.T(l, "assistant-feishu_cards.dismissed")
	case r.Approve != nil && *r.Approve:
		switch r.Mode {
		case "bypassPermissions":
			return i18n.T(l, "assistant-feishu_cards.approved_run")
		case "acceptEdits":
			return i18n.T(l, "assistant-feishu_cards.approved_edits")
		}
		return i18n.T(l, "assistant-feishu_cards.approved")
	case r.Approve != nil:
		if r.Feedback != "" {
			return i18n.T(l, "assistant-feishu_cards.sent_back_note", i18n.Args{"note": textfmt.Clip(r.Feedback, 200)})
		}
		return i18n.T(l, "assistant-feishu_cards.sent_back")
	case r.Allow != nil && *r.Allow:
		base := i18n.T(l, "assistant-feishu_cards.allowed")
		switch {
		case r.Always:
			base = i18n.T(l, "assistant-feishu_cards.allowed_always")
		case strings.TrimSpace(r.EditedText) != "":
			base = i18n.T(l, "assistant-feishu_cards.allowed_edited")
		}
		if sender := resolvedSenderLabel(ix, r); sender != "" {
			return base + " · " + textfmt.Clip(textfmt.OneLine(sender), 80)
		}
		return base
	case r.Allow != nil:
		if r.Message != "" {
			return i18n.T(l, "assistant-feishu_cards.denied_note", i18n.Args{"note": textfmt.Clip(r.Message, 200)})
		}
		return i18n.T(l, "assistant-feishu_cards.denied")
	case len(r.Answers) > 0:
		var parts []string
		for _, q := range ix.Questions {
			if a, ok := r.Answers[q.Question]; ok {
				parts = append(parts, a)
			}
		}
		if len(parts) == 0 {
			for _, a := range r.Answers {
				parts = append(parts, a)
			}
		}
		return i18n.T(l, "assistant-feishu_cards.answered_with", i18n.Args{"answers": textfmt.Clip(strings.Join(parts, i18n.T(l, "assistant-feishu_cards.answer_sep")), 300)})
	case r.Option != "" && ix.Dialog != nil:
		if o := ix.Dialog.Option(r.Option); o != nil {
			return i18n.T(l, "assistant-feishu_cards.picked", i18n.Args{"option": o.Label})
		}
	case len(r.Keys) > 0 || r.Text != "":
		return i18n.T(l, "assistant-feishu_cards.responded")
	}
	return i18n.T(l, "assistant-feishu_cards.handled")
}

// resolvedSenderLabel returns the display label of the sender identity used to allow ix,
// aligning with web/src/lib/answered.ts so closed cards and receipts distinguish bot vs personal sends.
// When r.SelectedSender is omitted, it falls back to ix.DefaultSender only if that default is enabled.
func resolvedSenderLabel(ix proto.Interaction, r proto.Resolution) string {
	if len(ix.SenderOptions) == 0 {
		return ""
	}
	key := r.SelectedSender
	explicit := key != ""
	if !explicit {
		key = ix.DefaultSender
	}
	if key == "" {
		return ""
	}
	for _, o := range ix.SenderOptions {
		if o.Key == key {
			if !explicit && o.Disabled {
				return ""
			}
			if label := strings.TrimSpace(o.Label); label != "" {
				return label
			}
			return strings.TrimSpace(string(o.Key))
		}
	}
	return ""
}

// jsonStrings are the string values in raw (a tool's input, its secrets already redacted), not its keys or braces.
func jsonStrings(raw string) []string {
	var v any
	if json.Unmarshal([]byte(raw), &v) != nil {
		return nil
	}
	var out []string
	var walk func(any)
	walk = func(v any) {
		switch v := v.(type) {
		case string:
			out = append(out, v)
		case []any:
			for _, e := range v {
				walk(e)
			}
		case map[string]any:
			keys := slices.Sorted(maps.Keys(v))
			for _, k := range keys {
				walk(v[k])
			}
		}
	}
	walk(v)
	return out
}
