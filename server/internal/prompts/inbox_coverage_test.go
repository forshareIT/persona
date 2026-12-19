package prompts

import (
	"strings"
	"testing"
)

func TestInboxItemContentCoverageAndAlertFields(t *testing.T) {
	t.Run("empty coverage and alert fields stay byte-identical to legacy item rendering", func(t *testing.T) {
		for _, lang := range []string{"", "English", "日本語"} {
			got := RenderInboxItem(InboxItem{Language: lang, Kind: "bot", Context: "Bot: Alert"})
			for _, unwanted := range []string{"Content visibility", "内容完整度", "コンテンツ可視性", "Verified alert fields", "已核实的结构化告警字段", "確認済みの構造化アラート情報"} {
				if strings.Contains(got, unwanted) {
					t.Errorf("lang=%q: unexpected annotation %q in:\n%s", lang, unwanted, got)
				}
			}
		}
	})

	t.Run("partial coverage and structured alert fields render cleanly across languages", func(t *testing.T) {
		cases := []struct {
			lang string
			want []string
		}{
			{"", []string{"已核实的结构化告警字段", "级别=P0", "单号=INC-9021", "已指派给本人", "内容完整度：partial（card_title_only）", "未核实背景"}},
			{"English", []string{"Verified alert fields", "severity=P0", "ticket_ref=INC-9021", "assigned to owner", "Content visibility: partial (card_title_only)", "unverified background (NOT facts about this message)"}},
			{"日本語", []string{"確認済みの構造化アラート情報", "重大度=P0", "参照番号=INC-9021", "本人担当", "コンテンツ可視性：partial（card_title_only）", "未検証の背景情報"}},
		}
		for _, tc := range cases {
			got := RenderInboxItem(InboxItem{
				Language:              tc.lang,
				Kind:                  "bot",
				Context:               "Bot: Service Alert",
				ContentCoverage:       "partial",
				ContentCoverageReason: "card_title_only",
				AlertSeverity:         "P0",
				AlertTicketRef:        "INC-9021",
				AlertAssigned:         true,
			})
			for _, w := range tc.want {
				if !strings.Contains(got, w) {
					t.Errorf("lang=%q: missing %q in:\n%s", tc.lang, w, got)
				}
			}
		}
	})

	t.Run("rich context and draft context isolate KB only when coverage is partial or opaque", func(t *testing.T) {
		rc := &InboxAgentRichContext{ExtraHistory: "09:00 Bot: Old ticket INC-8812"}
		bg := &InboxDraftContext{ExtraHistory: "09:00 Bot: Old ticket INC-8812"}

		agentFull := RenderInboxAgent(InboxAgent{
			Language:    "English",
			Owner:       "Alex",
			EventID:     "e1",
			Item:        InboxItem{Language: "English", Kind: "bot", Context: "Bot: Full card", ContentCoverage: "full"},
			RichContext: rc,
		})
		if strings.Contains(agentFull, "Unverified background (NOT facts about this message)") {
			t.Fatalf("full coverage should not add unverified background header:\n%s", agentFull)
		}

		agentOpaque := RenderInboxAgent(InboxAgent{
			Language:    "English",
			Owner:       "Alex",
			EventID:     "e1",
			Item:        InboxItem{Language: "English", Kind: "bot", Context: "Bot: [card]", ContentCoverage: "opaque", ContentCoverageReason: "card_opaque"},
			RichContext: rc,
		})
		if !strings.Contains(agentOpaque, "Unverified background (NOT facts about this message)") {
			t.Fatalf("opaque coverage missing unverified background header in agent_rich_context:\n%s", agentOpaque)
		}

		draftPartial := RenderInboxDraftInput(InboxDraftInput{
			Language:   "English",
			Item:       InboxItem{Language: "English", Kind: "bot", Context: "Bot: Alert", ContentCoverage: "partial", ContentCoverageReason: "card_title_only"},
			Background: bg,
		})
		if !strings.Contains(draftPartial, "Unverified background (NOT facts about this message)") {
			t.Fatalf("partial coverage missing unverified background header in draft_context:\n%s", draftPartial)
		}
	})
}
