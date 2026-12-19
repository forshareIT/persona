package voicelint

import (
	"slices"
	"testing"
)

func TestExtractGroundingIdentifiersCategoriesAndFalsePositiveHygiene(t *testing.T) {
	t.Run("extracts high-specificity identifiers", func(t *testing.T) {
		text := "Checking INC-9021, ONC-77, INC90210, #12345, 工单 88421, cluster prod-us-03, " +
			"uuid 550e8400-e29b-41d4-a716-446655440000, req_9a8b7c, commit a1b2c3d4, " +
			"service pay.gateway.worker, https://oncall.example.com/ticket/8812, and P0 / SEV-1."
		got := ExtractGroundingIdentifiers(text)
		want := []string{
			"https://oncall.example.com/ticket/8812",
			"550e8400-e29b-41d4-a716-446655440000",
			"INC-9021",
			"ONC-77",
			"INC90210",
			"#12345",
			"88421",
			"prod-us-03",
			"req_9a8b7c",
			"a1b2c3d4",
			"pay.gateway.worker",
			"P0",
			"SEV-1",
		}
		for _, w := range want {
			if !slices.Contains(got, w) {
				t.Errorf("missing expected identifier %q in %v", w, got)
			}
		}
	})

	t.Run("zero false positives on ordinary replies, dates, times, versions, filenames, and tech acronyms", func(t *testing.T) {
		safeReplies := []string{
			"收到，我看下",
			"好的",
			"请问是哪个单？",
			"Got it, checking",
			"Which ticket is this about?",
			"我 10 分钟后看一下，今天 2026-12-19 10:30 开完会回你",
			"3点前给结论，先升级到 v1.2.3 测试一下",
			"请检查 UTF-8、SHA-256、HTTP-2、ISO-8601 和 package.lock.json 以及 app.min.js",
			"工单已经收到，我核对下 user_name 和 max_retry 配置",
			"feedback accepted deadbeef 20261219",
		}
		for _, reply := range safeReplies {
			if got := ExtractGroundingIdentifiers(reply); len(got) > 0 {
				t.Errorf("false positive identifiers %v on safe reply %q", got, reply)
			}
		}
	})
}

func TestUngroundedIdentifiersMatchingRules(t *testing.T) {
	verified := []string{
		"Alert Notice",
		"Ticket: INC-9021",
		"Service pay.gateway.worker",
		"SEV-1",
		"Order 54321",
		"https://oncall.example.com/cases/9021",
	}

	if got := UngroundedIdentifiers("收到，马上看 inc-9021（pay.gateway.worker P1），单号 #54321，见 https://oncall.example.com/cases/9021/", verified...); len(got) != 0 {
		t.Fatalf("expected all identifiers grounded, got ungrounded=%v", got)
	}

	if got := UngroundedIdentifiers("收到，马上看 INC-8812 的 P0 告警（pay.core.legacy）", verified...); len(got) != 3 {
		t.Fatalf("expected 3 ungrounded identifiers, got %v", got)
	}

	// Digit-boundary check: verified "54321" must NOT ground "432" or "543210".
	if got := UngroundedIdentifiers("工单 543210 已确认", verified...); len(got) != 1 || got[0] != "543210" {
		t.Fatalf("expected ungrounded [543210], got %v", got)
	}
}

func TestGroundingBoundariesLowercaseAndLabeledNoiseHygiene(t *testing.T) {
	t.Run("P1-3 boundary bypasses are rejected", func(t *testing.T) {
		verified := []string{
			"Ticket #543210",
			"Ref INC-90210 XINC-9021",
			"Service pay.gateway.worker2",
			"Handle req_123456",
			"URL https://oncall.example.com/ticket/90210 and https://oncall.example.com/ticket/9021/details",
		}
		cases := []struct {
			name      string
			candidate string
			wantMiss  string
		}{
			{"hash prefix substring", "Checking #54321 now", "#54321"},
			{"ticket suffix/prefix", "Looking into INC-9021", "INC-9021"},
			{"service prefix", "Restarting pay.gateway.worker", "pay.gateway.worker"},
			{"prefixed ID substring", "Tracing req_1234", "req_1234"},
			{"url prefix without boundary", "See https://oncall.example.com/ticket/9021", "https://oncall.example.com/ticket/9021"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got := UngroundedIdentifiers(tc.candidate, verified...)
				if !slices.Contains(got, tc.wantMiss) {
					t.Fatalf("candidate %q bypassed boundary check: ungrounded=%v, want %q", tc.candidate, got, tc.wantMiss)
				}
			})
		}
	})

	t.Run("P1-3 lowercase ticket keys, 7-8 char prefixes, and hyphenated resource IDs are extracted", func(t *testing.T) {
		text := "Checking inc-8812, onc-77, oncall-42, ticket-123, jira-999, cluster_prod_09, and cluster-sg-03."
		got := ExtractGroundingIdentifiers(text)
		for _, want := range []string{"inc-8812", "onc-77", "oncall-42", "ticket-123", "jira-999", "cluster_prod_09", "cluster-sg-03"} {
			if !slices.Contains(got, want) {
				t.Errorf("missing extracted identifier %q in %v", want, got)
			}
		}
		for _, safe := range []string{"Let's follow-up after e2e-test step-by-step", "Use UTF-8-sig or x86-64-linux"} {
			if ids := ExtractGroundingIdentifiers(safe); len(ids) > 0 {
				t.Errorf("unexpected identifiers %v on %q", ids, safe)
			}
		}
	})

	t.Run("P1-4 labeled ID false-positive hygiene and explicit ambiguous indicators", func(t *testing.T) {
		noMatch := []string{
			"exchange 100 tokens",
			"border 2px solid",
			"reissue 200ms later",
			"In case 100 people join",
			"This issue 1st happened yesterday",
			"change 200ms timeout",
			"change v2.0 config",
			"这个工单 100% 是上游问题",
			"工单 120s 超时了",
			"工单 2026.12.19 处理完了",
			"工单 2026/12/19 已完成",
			"工单 10:30 已处理",
			"issue: 1st try failed",
			"change: v2.0",
		}
		for _, phrase := range noMatch {
			if got := ExtractGroundingIdentifiers(phrase); len(got) > 0 {
				t.Errorf("false positive %v on %q", got, phrase)
			}
		}

		pos := ExtractGroundingIdentifiers("Tracking case #123, order id 99, and issue: 456")
		for _, want := range []string{"123", "99", "456"} {
			if !slices.Contains(pos, want) {
				t.Errorf("missing explicitly labeled ID %q in %v", want, pos)
			}
		}
	})
}
