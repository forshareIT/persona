package formats

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestExtractCardSchema20DeterministicAndStripsHiddenPayloads(t *testing.T) {
	// Schema 2.0 multi-section alert card with header, div.fields, column_set, collapsible_panel,
	// table, note, plus interactive div.extra buttons, action blocks, and hidden callback/value payloads.
	card := map[string]any{
		"schema": "2.0",
		"config": map[string]any{"wide_screen_mode": true, "secret_cfg": "LEAK_CONFIG"},
		"header": map[string]any{
			"title":    map[string]any{"tag": "plain_text", "content": "[P0] Checkout Latency Spike"},
			"subtitle": map[string]any{"tag": "plain_text", "content": "Region US-East"},
			"text_tag_list": []any{
				map[string]any{"tag": "text_tag", "text": map[string]any{"tag": "plain_text", "content": "CRITICAL"}},
			},
			"icon": map[string]any{"img_key": "LEAK_ICON"},
		},
		"body": map[string]any{
			"elements": []any{
				map[string]any{
					"tag":  "div",
					"text": map[string]any{"tag": "lark_md", "content": "**Ticket:** INC-9021"},
					"fields": []any{
						map[string]any{"is_short": true, "text": map[string]any{"tag": "lark_md", "content": "Service: pay.gateway.worker"}},
						map[string]any{"is_short": true, "text": map[string]any{"tag": "lark_md", "content": "On-call: Alex"}},
					},
					"extra": map[string]any{
						"tag":  "button",
						"text": map[string]any{"tag": "plain_text", "content": "LEAK_DIV_EXTRA_BUTTON"},
						"value": map[string]any{
							"internal_token": "LEAK_EXTRA_VALUE",
						},
					},
				},
				map[string]any{
					"tag": "column_set",
					"columns": []any{
						map[string]any{
							"tag": "column",
							"elements": []any{
								map[string]any{"tag": "markdown", "content": "Error rate: 12.4%"},
							},
						},
						map[string]any{
							"tag": "column",
							"elements": []any{
								map[string]any{"tag": "markdown", "content": "P99 latency: 2400ms"},
							},
						},
					},
				},
				map[string]any{
					"tag": "collapsible_panel",
					"header": map[string]any{
						"title": map[string]any{"tag": "plain_text", "content": "Recent Deployments"},
					},
					"elements": []any{
						map[string]any{"tag": "markdown", "content": "Commit a1b2c3d4 rolled out 5m ago"},
					},
				},
				map[string]any{
					"tag": "table",
					"columns": []any{
						map[string]any{"name": "node", "display_name": "Node"},
						map[string]any{"name": "status", "display_name": "Status"},
					},
					"rows": []any{
						map[string]any{"status": "degraded", "node": "gw-01"},
						map[string]any{"status": "healthy", "node": "gw-02"},
					},
				},
				map[string]any{
					"tag": "action",
					"actions": []any{
						map[string]any{
							"tag":  "button",
							"text": map[string]any{"tag": "plain_text", "content": "LEAK_ACTION_BUTTON"},
							"behaviors": []any{
								map[string]any{"type": "callback", "value": map[string]any{"cmd": "LEAK_CALLBACK"}},
							},
							"confirm": map[string]any{"title": map[string]any{"content": "LEAK_CONFIRM"}},
						},
					},
				},
				map[string]any{
					"tag": "select_static",
					"placeholder": map[string]any{
						"content": "LEAK_SELECT",
					},
				},
				map[string]any{
					"tag": "note",
					"elements": []any{
						map[string]any{"tag": "standard_icon", "token": "LEAK_STD_ICON"},
						map[string]any{"tag": "plain_text", "content": "Escalation window: 15m"},
					},
				},
			},
		},
	}

	raw, err := json.Marshal(card)
	if err != nil {
		t.Fatal(err)
	}
	// Wrap as string-encoded JSON (how Feishu IM APIs deliver interactive content).
	wrapped, err := json.Marshal(string(raw))
	if err != nil {
		t.Fatal(err)
	}

	wantOrder := []string{
		"[P0] Checkout Latency Spike",
		"Region US-East",
		"CRITICAL",
		"**Ticket:** INC-9021",
		"Service: pay.gateway.worker",
		"On-call: Alex",
		"Error rate: 12.4%",
		"P99 latency: 2400ms",
		"Recent Deployments",
		"Commit a1b2c3d4 rolled out 5m ago",
		"Node | Status",
		"gw-01 | degraded",
		"gw-02 | healthy",
		"Escalation window: 15m",
	}
	wantText := strings.Join(wantOrder, "\n")

	for range 50 {
		text, cov, reason := ExtractCardText(wrapped)
		if cov != CardCoverageFull || reason != "" {
			t.Fatalf("coverage = (%q, %q), want (%q, %q)", cov, reason, CardCoverageFull, "")
		}
		if text != wantText {
			t.Fatalf("extracted text mismatch:\ngot:\n%s\n\nwant:\n%s", text, wantText)
		}
		for _, secret := range []string{"LEAK_CONFIG", "LEAK_ICON", "LEAK_DIV_EXTRA_BUTTON", "LEAK_EXTRA_VALUE", "LEAK_ACTION_BUTTON", "LEAK_CALLBACK", "LEAK_CONFIRM", "LEAK_SELECT", "LEAK_STD_ICON"} {
			if strings.Contains(text, secret) {
				t.Fatalf("hidden/interactive payload leaked: %s", secret)
			}
		}
	}
}

func TestExtractCardSchema10AndCompactReceivedCard(t *testing.T) {
	t.Run("schema 1.0 with header and elements", func(t *testing.T) {
		raw := json.RawMessage(`{
			"header":{"title":{"tag":"plain_text","content":"Build Failed"}},
			"elements":[
				{"tag":"div","text":{"tag":"lark_md","content":"Pipeline #4421 failed"}},
				{"tag":"hr"},
				{"tag":"button","text":{"tag":"plain_text","content":"Retry"}}
			]
		}`)
		text, cov, reason := ExtractCardText(raw)
		if cov != CardCoverageFull || reason != "" {
			t.Fatalf("got coverage (%q, %q), want full", cov, reason)
		}
		if text != "Build Failed\nPipeline #4421 failed" {
			t.Fatalf("text = %q", text)
		}
	})

	t.Run("compact received card preserves links and mentions", func(t *testing.T) {
		raw := json.RawMessage(`{
			"title":"Release Review",
			"elements":[
				[
					{"tag":"text","text":"Please review"},
					{"tag":"a","text":"PR #12","href":"https://releases.example.com/workspaces/app/releases/42"},
					{"tag":"at","user_id":"ou_123","user_name":"Alex"}
				],
				[
					{"tag":"at","user_id":"all"}
				]
			]
		}`)
		text, cov, _ := ExtractCardText(raw)
		if cov != CardCoverageFull {
			t.Fatalf("coverage = %q, want full", cov)
		}
		want := "Release Review\nPlease review PR #12 (https://releases.example.com/workspaces/app/releases/42) @Alex\n@all"
		if text != want {
			t.Fatalf("text = %q, want %q", text, want)
		}
	})

	t.Run("at without user_name emits nothing", func(t *testing.T) {
		raw := json.RawMessage(`{"elements":[{"tag":"at","user_id":"ou_example_user"}]}`)
		text, cov, reason := ExtractCardText(raw)
		if text != "" || cov != CardCoverageOpaque || reason != CardReasonEmpty {
			t.Fatalf("got (%q, %q, %q), want empty/opaque", text, cov, reason)
		}
	})
}

func TestExtractCardCoverageModes(t *testing.T) {
	t.Run("xml title only is partial card_title_only", func(t *testing.T) {
		raw, _ := json.Marshal(`<card title="Oncall Notice"></card>`)
		text, cov, reason := ExtractCardText(raw)
		if text != "Oncall Notice" || cov != CardCoveragePartial || reason != CardReasonTitleOnly {
			t.Fatalf("got (%q, %q, %q)", text, cov, reason)
		}
	})

	t.Run("json header only with empty elements is partial card_title_only", func(t *testing.T) {
		raw := json.RawMessage(`{"header":{"title":{"tag":"plain_text","content":"Alert Summary"}},"elements":[]}`)
		text, cov, reason := ExtractCardText(raw)
		if text != "Alert Summary" || cov != CardCoveragePartial || reason != CardReasonTitleOnly {
			t.Fatalf("got (%q, %q, %q)", text, cov, reason)
		}
	})

	t.Run("xml empty card is opaque card_empty", func(t *testing.T) {
		raw, _ := json.Marshal(`<card></card>`)
		text, cov, reason := ExtractCardText(raw)
		if text != "" || cov != CardCoverageOpaque || reason != CardReasonEmpty {
			t.Fatalf("got (%q, %q, %q)", text, cov, reason)
		}
	})

	t.Run("image only card is opaque card_opaque", func(t *testing.T) {
		raw := json.RawMessage(`{"elements":[{"tag":"img","img_key":"img_v2_abc"}]}`)
		text, cov, reason := ExtractCardText(raw)
		if text != "" || cov != CardCoverageOpaque || reason != CardReasonOpaque {
			t.Fatalf("got (%q, %q, %q)", text, cov, reason)
		}
	})

	t.Run("text plus image block is partial card_partial_blocks", func(t *testing.T) {
		raw := json.RawMessage(`{"header":{"title":{"content":"Chart Report"}},"elements":[{"tag":"markdown","content":"See graph below"},{"tag":"img","img_key":"img_v2_abc"}]}`)
		text, cov, reason := ExtractCardText(raw)
		if text != "Chart Report\nSee graph below" || cov != CardCoveragePartial || reason != CardReasonPartialBlocks {
			t.Fatalf("got (%q, %q, %q)", text, cov, reason)
		}
	})

	t.Run("oversized card clipped at 4000 runes is partial card_truncated", func(t *testing.T) {
		longBody := strings.Repeat("测", 4500)
		raw, _ := json.Marshal(map[string]any{
			"header":   map[string]any{"title": map[string]any{"content": "Big Card"}},
			"elements": []any{map[string]any{"tag": "markdown", "content": longBody}},
		})
		text, cov, reason := ExtractCardText(raw)
		if cov != CardCoveragePartial || reason != CardReasonTruncated {
			t.Fatalf("got coverage (%q, %q), want partial/card_truncated", cov, reason)
		}
		if got := utf8.RuneCountInString(text); got != maxCardExtractRunes {
			t.Fatalf("rune count = %d, want %d", got, maxCardExtractRunes)
		}
		if !utf8.ValidString(text) {
			t.Fatalf("clipped text is not valid UTF-8")
		}
	})

	t.Run("deep nesting capped at maxDepth 16 marks partial card_truncated", func(t *testing.T) {
		node := map[string]any{"tag": "markdown", "content": "deep leaf"}
		for range 20 {
			node = map[string]any{"tag": "column", "elements": []any{node}}
		}
		card := map[string]any{
			"header":   map[string]any{"title": map[string]any{"content": "Nested"}},
			"elements": []any{node},
		}
		text, cov, reason := ExtractCardMap(card)
		if cov != CardCoveragePartial || reason != CardReasonTruncated {
			t.Fatalf("got (%q, %q, %q), want partial/card_truncated", text, cov, reason)
		}
		if !strings.Contains(text, "Nested") || strings.Contains(text, "deep leaf") {
			t.Fatalf("unexpected text = %q", text)
		}
	})
}

func TestCardTextPreservesLegacyXMLAndPlainBehavior(t *testing.T) {
	if got := CardText("<card title=\"Merge Request Merged\">\n  Example change was merged\n</card>"); got != "Merge Request Merged\nExample change was merged" {
		t.Fatalf("card = %q", got)
	}
	if got := CardText("<card>\n:OK:\n</card>"); got != ":OK:" {
		t.Fatalf("untitled card = %q", got)
	}
	if got := CardText("plain <b>text</b>"); got != "plain <b>text</b>" {
		t.Fatalf("plain text changed = %q", got)
	}
}

func TestExtractCardXMLSelfClosingEntitiesAndBarePlaceholders(t *testing.T) {
	t.Run("self-closing card tag with title is partial card_title_only", func(t *testing.T) {
		text, cov, reason := ExtractCardXML(`<card title="Oncall Notice"/>`)
		if text != "Oncall Notice" || cov != CardCoveragePartial || reason != CardReasonTitleOnly {
			t.Fatalf("got (%q, %q, %q), want (Oncall Notice, partial, card_title_only)", text, cov, reason)
		}
	})

	t.Run("xml entities decoded in title and body", func(t *testing.T) {
		text, cov, reason := ExtractCardXML(`<card title="A &amp; B">x &lt; y &amp; &quot;ok&quot;</card>`)
		if text != "A & B\nx < y & \"ok\"" || cov != CardCoverageFull || reason != "" {
			t.Fatalf("got (%q, %q, %q)", text, cov, reason)
		}
	})

	t.Run("bare card placeholders are opaque card_opaque", func(t *testing.T) {
		for _, raw := range []string{"[card]", "  [卡片]  "} {
			_, cov, reason := ExtractCardXML(raw)
			if cov != CardCoverageOpaque || reason != CardReasonOpaque {
				t.Fatalf("ExtractCardXML(%q) = (%q, %q), want (opaque, card_opaque)", raw, cov, reason)
			}
		}
	})
}

func TestExtractMessageCoveragePostsTextAndBatchMerge(t *testing.T) {
	t.Run("post with text and image is partial card_partial_blocks", func(t *testing.T) {
		raw := json.RawMessage(`{"title":"Status","content":[[{"tag":"text","text":"See chart"},{"tag":"img","image_key":"img_1"}]]}`)
		cov, reason := ExtractMessageCoverage("post", raw)
		if cov != CardCoveragePartial || reason != CardReasonPartialBlocks {
			t.Fatalf("got (%q, %q), want (partial, card_partial_blocks)", cov, reason)
		}
	})

	t.Run("image-only post is opaque media_only", func(t *testing.T) {
		raw := json.RawMessage(`{"content":[[{"tag":"img","image_key":"img_1"}]]}`)
		cov, reason := ExtractMessageCoverage("post", raw)
		if cov != CardCoverageOpaque || reason != CardReasonMediaOnly {
			t.Fatalf("got (%q, %q), want (opaque, media_only)", cov, reason)
		}
	})

	t.Run("text bare card placeholder is opaque card_opaque", func(t *testing.T) {
		cov, reason := ExtractMessageCoverage("text", json.RawMessage(`{"text":"[卡片]"}`))
		if cov != CardCoverageOpaque || reason != CardReasonOpaque {
			t.Fatalf("got (%q, %q), want (opaque, card_opaque)", cov, reason)
		}
	})

	t.Run("oversized text is partial card_truncated", func(t *testing.T) {
		raw, _ := json.Marshal(map[string]string{"text": strings.Repeat("a", maxCardExtractRunes+50)})
		cov, reason := ExtractMessageCoverage("text", raw)
		if cov != CardCoveragePartial || reason != CardReasonTruncated {
			t.Fatalf("got (%q, %q), want (partial, card_truncated)", cov, reason)
		}
	})

	t.Run("MergeContentCoverage keeps worst visibility and first worst reason", func(t *testing.T) {
		cov, reason := MergeContentCoverage(CardCoveragePartial, CardReasonTitleOnly, CardCoverageFull, "")
		if cov != CardCoveragePartial || reason != CardReasonTitleOnly {
			t.Fatalf("got (%q, %q), want (partial, card_title_only)", cov, reason)
		}
		cov, reason = MergeContentCoverage(CardCoveragePartial, CardReasonTitleOnly, CardCoverageOpaque, CardReasonOpaque)
		if cov != CardCoverageOpaque || reason != CardReasonOpaque {
			t.Fatalf("got (%q, %q), want (opaque, card_opaque)", cov, reason)
		}
	})
}

func TestExtractCardNestedInlineFlushAndTableNestedText(t *testing.T) {
	t.Run("nested inline slice flushes preceding text in order", func(t *testing.T) {
		card := map[string]any{
			"elements": []any{
				[]any{
					map[string]any{"tag": "text", "text": "First line"},
					[]any{map[string]any{"tag": "text", "text": "Nested second line"}},
					map[string]any{"tag": "text", "text": "Third line"},
				},
			},
		}
		text, cov, _ := ExtractCardMap(card)
		want := "First line\nNested second line\nThird line"
		if cov != CardCoverageFull || text != want {
			t.Fatalf("got (%q, %q), want (%q, full)", text, cov, want)
		}
	})

	t.Run("table cell with nested text object extracts content", func(t *testing.T) {
		card := map[string]any{
			"elements": []any{
				map[string]any{
					"tag": "table",
					"columns": []any{
						map[string]any{"name": "svc", "display_name": "Service"},
						map[string]any{"name": "state", "display_name": "State"},
					},
					"rows": []any{
						map[string]any{
							"svc":   "api",
							"state": map[string]any{"text": map[string]any{"tag": "plain_text", "content": "Degraded"}},
						},
					},
				},
			},
		}
		text, cov, _ := ExtractCardMap(card)
		want := "Service | State\napi | Degraded"
		if cov != CardCoverageFull || text != want {
			t.Fatalf("got (%q, %q), want (%q, full)", text, cov, want)
		}
	})
}
