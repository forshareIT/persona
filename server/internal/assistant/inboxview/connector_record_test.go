package inboxview

import (
	"testing"

	"github.com/nwverse/persona/server/internal/connector"
	"github.com/nwverse/persona/server/internal/connectorwire"
)

func TestConnectorRecordProjectsContentCoverage(t *testing.T) {
	thing := connector.InboxThing{
		Thread:                "chat:oc_1",
		Kind:                  "bot",
		ContentCoverage:       connectorwire.ContentCoveragePartial,
		ContentCoverageReason: "card_title_only",
	}
	got := ConnectorRecord(thing, nil)
	if got.ContentCoverage != connectorwire.ContentCoveragePartial || got.ContentCoverageReason != "card_title_only" {
		t.Fatalf("projected coverage = (%q, %q), want (partial, card_title_only)", got.ContentCoverage, got.ContentCoverageReason)
	}
}
