package larkcli

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/connectorwire"
	adapter "github.com/nwverse/persona/server/internal/modules/lark/larkcli"
)

func TestThingForGroupPopulatesContentCoverage(t *testing.T) {
	auth := adapter.AuthStatus{OpenID: "ou_example_owner", AppID: "cli_example_persona", UserName: "Example Owner"}
	botSender := adapter.Sender{ID: "cli_example_bot", AppID: "cli_example_bot", SenderType: "app", Name: "Alert Bot"}

	cases := []struct {
		name       string
		msgType    string
		content    string
		wantCov    connectorwire.ContentCoverage
		wantReason string
	}{
		{
			name:    "schema 2.0 interactive card with header and body is full",
			msgType: "interactive",
			content: `{"schema":"2.0","header":{"title":{"tag":"plain_text","content":"Alert"}},"body":{"elements":[{"tag":"markdown","content":"Disk 95% on node-1"}]}}`,
			wantCov: connectorwire.ContentCoverageFull,
		},
		{
			name:       "xml title-only interactive card is partial card_title_only",
			msgType:    "interactive",
			content:    `"<card title=\"Oncall Notice\"></card>"`,
			wantCov:    connectorwire.ContentCoveragePartial,
			wantReason: "card_title_only",
		},
		{
			name:       "image-only interactive card is opaque card_opaque",
			msgType:    "interactive",
			content:    `{"elements":[{"tag":"img","img_key":"img_v2_abc"}]}`,
			wantCov:    connectorwire.ContentCoverageOpaque,
			wantReason: "card_opaque",
		},
		{
			name:    "non-empty text message is full",
			msgType: "text",
			content: `{"text":"Please take a look"}`,
			wantCov: connectorwire.ContentCoverageFull,
		},
		{
			name:       "image message with no text is opaque media_only",
			msgType:    "image",
			content:    `{"image_key":"img_v2_only"}`,
			wantCov:    connectorwire.ContentCoverageOpaque,
			wantReason: "media_only",
		},
		{
			name:       "post with text and embedded image is partial card_partial_blocks",
			msgType:    "post",
			content:    `{"title":"Update","content":[[{"tag":"text","text":"Details"},{"tag":"img","image_key":"img_1"}]]}`,
			wantCov:    connectorwire.ContentCoveragePartial,
			wantReason: "card_partial_blocks",
		},
		{
			name:       "image-only post is opaque media_only",
			msgType:    "post",
			content:    `{"content":[[{"tag":"img","image_key":"img_1"}]]}`,
			wantCov:    connectorwire.ContentCoverageOpaque,
			wantReason: "media_only",
		},
		{
			name:       "oversized text message is partial card_truncated",
			msgType:    "text",
			content:    `{"text":"` + strings.Repeat("x", 4050) + `"}`,
			wantCov:    connectorwire.ContentCoveragePartial,
			wantReason: "card_truncated",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			msg := adapter.Message{
				MessageID:  "om_cov_1",
				ChatID:     "oc_cov_chat",
				ChatType:   "p2p",
				MsgType:    tc.msgType,
				CreateTime: "2030-01-01T00:00:00Z",
				Sender:     botSender,
				Content:    json.RawMessage(tc.content),
			}
			c := followupConnector(t, []adapter.Message{msg}, []adapter.Message{msg})
			groups := c.groupMessages([]adapter.Message{msg}, auth, nil)
			if len(groups) != 1 {
				t.Fatalf("expected 1 group, got %d", len(groups))
			}
			thing := c.thingForGroup(context.Background(), groups[0], auth)
			if thing.ContentCoverage != tc.wantCov || thing.ContentCoverageReason != tc.wantReason {
				t.Fatalf("coverage = (%q, %q), want (%q, %q)", thing.ContentCoverage, thing.ContentCoverageReason, tc.wantCov, tc.wantReason)
			}
		})
	}

	t.Run("P2-8 batch aggregates worst coverage across currentMessages without background history", func(t *testing.T) {
		cardMsg := adapter.Message{
			MessageID:       "om_batch_1",
			MessagePosition: "10",
			ChatID:          "oc_batch_chat",
			ChatType:        "group",
			MsgType:         "interactive",
			CreateTime:      "2030-01-01T00:00:00Z",
			Sender:          botSender,
			Content:         json.RawMessage(`"<card title=\"Oncall Notice\"></card>"`),
		}
		followMsg := adapter.Message{
			MessageID:       "om_batch_2",
			MessagePosition: "11",
			ChatID:          "oc_batch_chat",
			ChatType:        "group",
			MsgType:         "text",
			CreateTime:      "2030-01-01T00:00:30Z",
			Sender:          adapter.Sender{ID: "ou_peer", Name: "Peer"},
			Mentions:        []adapter.Mention{{ID: auth.OpenID, Name: auth.UserName}},
			Content:         json.RawMessage(`{"text":"@Example Owner 麻烦看一下"}`),
		}
		c := followupConnector(t, []adapter.Message{cardMsg, followMsg}, []adapter.Message{cardMsg, followMsg})
		c.inboxAllChats = map[string]struct{}{"oc_batch_chat": {}}
		groups := c.groupMessages([]adapter.Message{cardMsg, followMsg}, auth, nil)
		if len(groups) != 1 || len(groups[0].messages) != 2 {
			t.Fatalf("expected 1 group with 2 messages, got %d groups", len(groups))
		}
		thing := c.thingForGroup(context.Background(), groups[0], auth)
		if thing.ContentCoverage != connectorwire.ContentCoveragePartial || thing.ContentCoverageReason != "card_title_only" {
			t.Fatalf("batch coverage = (%q, %q), want (partial, card_title_only)", thing.ContentCoverage, thing.ContentCoverageReason)
		}

		// Background history with an opaque card must NOT downgrade a clean current text message.
		oldOpaque := cardMsg
		oldOpaque.MessageID, oldOpaque.MessagePosition, oldOpaque.CreateTime = "om_old_0", "5", "2029-12-31T23:00:00Z"
		oldOpaque.Content = json.RawMessage(`{"elements":[{"tag":"img","img_key":"img_v2_old"}]}`)
		c2 := followupConnector(t, []adapter.Message{followMsg}, []adapter.Message{oldOpaque, followMsg})
		groups2 := c2.groupMessages([]adapter.Message{followMsg}, auth, nil)
		thing2 := c2.thingForGroup(context.Background(), groups2[0], auth)
		if thing2.ContentCoverage != connectorwire.ContentCoverageFull || thing2.ContentCoverageReason != "" {
			t.Fatalf("background history polluted coverage: (%q, %q)", thing2.ContentCoverage, thing2.ContentCoverageReason)
		}
	})
}
