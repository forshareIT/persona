package cardpolicy

import (
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/connectorwire"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/prompts"
)

func TestEvaluateInboxReplyGroundingPatternDReplay(t *testing.T) {
	// Pattern D: collapsed 18-char card title (partial / card_title_only) while KB held an old unrelated
	// ticket INC-8812, old service pay.core.gateway, and old severity P0 (KB is NEVER passed as verified).
	conn := &assistantwire.InboxConnector{
		Thread:                "chat:oc_oncall",
		ContentCoverage:       connectorwire.ContentCoveragePartial,
		ContentCoverageReason: "card_title_only",
		OpenURL:               "https://applink.example.com/client/chat/open?open_chat_id=oc_oncall",
	}
	title := "服务告警通知卡片标题"
	preview := "服务告警通知卡片标题"
	ctxText := "Monitor Bot: 服务告警通知卡片标题"

	t.Run("hallucinated KB ticket ID downgrades to handback with original link", func(t *testing.T) {
		draft := "收到，我马上排查 INC-8812（pay.core.gateway P0），详见 https://oncall.example.com/ticket/8812"
		dg, hText, hNote, hLinks, cov, reason, n := EvaluateInboxReplyGrounding(i18n.ZhHans, conn, title, preview, ctxText, draft, "", nil)
		if !dg {
			t.Fatal("expected grounding downgrade for ungrounded KB ticket/service/severity/URL")
		}
		if cov != connectorwire.ContentCoveragePartial || reason != "card_title_only" || n < 3 {
			t.Fatalf("unexpected downgrade metadata: cov=%q reason=%q n=%d", cov, reason, n)
		}
		if strings.Contains(hText, "INC-8812") || strings.Contains(hNote, "INC-8812") {
			t.Fatalf("handback must not keep hallucinated ticket: text=%q note=%q", hText, hNote)
		}
		if hText == "" || hNote == "" {
			t.Fatalf("expected non-empty localized handback text and note: text=%q note=%q", hText, hNote)
		}
		if len(hLinks) != 1 || hLinks[0].URL != conn.OpenURL {
			t.Fatalf("expected original card link preserved, got %+v", hLinks)
		}
	})

	t.Run("safe acknowledgements and clarifying questions pass", func(t *testing.T) {
		for _, draft := range []string{"收到，我看下", "好的", "请问是哪个单？", "Got it, checking", "Which ticket?"} {
			dg, _, _, _, _, _, n := EvaluateInboxReplyGrounding(i18n.En, conn, title, preview, ctxText, draft, "", nil)
			if dg || n != 0 {
				t.Errorf("safe reply %q unexpectedly downgraded (n=%d)", draft, n)
			}
		}
	})

	t.Run("verified structured alert ticket_ref and severity pass", func(t *testing.T) {
		withAlert := *conn
		withAlert.Oncall = &connectorwire.OncallSignal{
			Severity:  connectorwire.OncallSeverityP1,
			TicketRef: "INC-9021",
			Assigned:  true,
		}
		draft := "收到，我马上跟进 INC-9021 的 P1 告警"
		dg, _, _, _, _, _, n := EvaluateInboxReplyGrounding(i18n.ZhHans, &withAlert, title, preview, ctxText, draft, "", nil)
		if dg || n != 0 {
			t.Fatalf("verified alert ticket_ref/severity unexpectedly downgraded (n=%d)", n)
		}
	})

	t.Run("explicit owner instruction grounds referenced ticket", func(t *testing.T) {
		draft := "收到，INC-9999 我正在处理"
		dg, _, _, _, _, _, n := EvaluateInboxReplyGrounding(i18n.ZhHans, conn, title, preview, ctxText, draft, "回复说 INC-9999 我正在处理", nil)
		if dg || n != 0 {
			t.Fatalf("owner-instructed ticket unexpectedly downgraded (n=%d)", n)
		}
	})

	t.Run("full coverage skips grounding downgrade", func(t *testing.T) {
		fullConn := *conn
		fullConn.ContentCoverage = connectorwire.ContentCoverageFull
		fullConn.ContentCoverageReason = ""
		draft := "收到，我马上看 INC-8812"
		dg, _, _, _, _, _, _ := EvaluateInboxReplyGrounding(i18n.ZhHans, &fullConn, title, preview, ctxText, draft, "", nil)
		if dg {
			t.Fatal("full coverage should not trigger grounding downgrade")
		}
	})

	t.Run("legacy empty coverage with opaque card placeholder still triggers check", func(t *testing.T) {
		legacyConn := &assistantwire.InboxConnector{URL: "https://example.com/msg/1"}
		dg, _, _, hLinks, cov, reason, n := EvaluateInboxReplyGrounding(i18n.En, legacyConn, "Bot", "[卡片]", "Bot: [卡片]", "Looking into INC-8812", "", nil)
		if !dg || cov != connectorwire.ContentCoverageOpaque || reason != "card_opaque" || n != 1 {
			t.Fatalf("legacy opaque card placeholder did not downgrade: dg=%v cov=%q reason=%q n=%d", dg, cov, reason, n)
		}
		if len(hLinks) != 1 || hLinks[0].URL != legacyConn.URL {
			t.Fatalf("expected fallback URL in links, got %+v", hLinks)
		}
	})

	t.Run("legacy empty coverage with normal text skips check", func(t *testing.T) {
		legacyConn := &assistantwire.InboxConnector{URL: "https://example.com/msg/2"}
		dg, _, _, _, _, _, _ := EvaluateInboxReplyGrounding(i18n.En, legacyConn, "Alex", "Can you check?", "Alex: Can you check?", "Checking INC-8812", "", nil)
		if dg {
			t.Fatal("normal legacy text item must not trigger grounding downgrade")
		}
	})

	t.Run("P0-1 rendered Background history in it.Context never grounds old tickets", func(t *testing.T) {
		renderedCtx := prompts.RenderLarkCLIInboxContext(prompts.LarkCLIInboxContext{
			Current: "Monitor Bot: 服务告警通知卡片标题",
			History: "Monitor Bot: [P0] Resolved INC-8812 on pay.core.gateway https://oncall.example.com/ticket/8812",
		})
		draft := "收到，马上查 INC-8812（pay.core.gateway P0）"
		dg, hText, _, hLinks, _, _, n := EvaluateInboxReplyGrounding(i18n.ZhHans, conn, title, preview, renderedCtx, draft, "", nil)
		if !dg || n < 3 {
			t.Fatalf("expected downgrade when ticket/service/severity only exist in Background history, got dg=%v n=%d", dg, n)
		}
		if strings.Contains(hText, "INC-8812") || len(hLinks) != 1 || hLinks[0].URL != conn.OpenURL {
			t.Fatalf("unexpected handback result: text=%q links=%+v", hText, hLinks)
		}

		leadingBg := "Background history (context only, not new requests):\nMonitor Bot: INC-8812"
		if dg, _, _, _, _, _, _ := EvaluateInboxReplyGrounding(i18n.ZhHans, conn, title, preview, leadingBg, "排查 INC-8812", "", nil); !dg {
			t.Fatal("leading Background history at index 0 must be stripped from verified corpus")
		}

		legacySep := "Monitor Bot: Old INC-8812\n—— 新消息 ——\nMonitor Bot: 服务告警通知卡片标题"
		if dg, _, _, _, _, _, _ := EvaluateInboxReplyGrounding(i18n.ZhHans, conn, title, preview, legacySep, "排查 INC-8812", "", nil); !dg {
			t.Fatal("messages before legacy new-messages separator must not ground reply")
		}
	})
}
