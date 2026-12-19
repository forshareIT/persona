package extmgr

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/nwverse/persona/server/internal/connector"
	"github.com/nwverse/persona/server/internal/connectorwire"
)

func TestVetThingsValidatesContentCoverageAndSanitizesReason(t *testing.T) {
	m := &Manager{opts: Options{Logf: func(string, ...any) {}}}
	c := &inboxConnector{}
	longReason := "card_partial\n\t" + strings.Repeat("a", 200)
	things := []connector.InboxThing{
		{
			Thread:                "t1",
			Kind:                  "review_requested",
			ContentCoverage:       connectorwire.ContentCoveragePartial,
			ContentCoverageReason: longReason,
		},
		{
			Thread:                "t2",
			Kind:                  "review_requested",
			ContentCoverage:       connectorwire.ContentCoverage("bogus"),
			ContentCoverageReason: "should_be_cleared",
		},
		{
			Thread:                "t3",
			Kind:                  "review_requested",
			ContentCoverage:       connectorwire.ContentCoverageFull,
			ContentCoverageReason: "stale_reason_must_clear",
		},
		{
			Thread:                "t4",
			Kind:                  "review_requested",
			ContentCoverage:       "",
			ContentCoverageReason: "orphan_reason_must_clear",
		},
	}

	m.vetThings(c, things)

	if things[0].ContentCoverage != connectorwire.ContentCoveragePartial {
		t.Fatalf("t1 coverage = %q, want partial", things[0].ContentCoverage)
	}
	if strings.ContainsAny(things[0].ContentCoverageReason, "\n\r\t") {
		t.Fatalf("t1 reason still has control whitespace: %q", things[0].ContentCoverageReason)
	}
	if got := utf8.RuneCountInString(things[0].ContentCoverageReason); got > thingCoverageReasonMost {
		t.Fatalf("t1 reason rune count = %d, want <= %d", got, thingCoverageReasonMost)
	}

	if things[1].ContentCoverage != "" || things[1].ContentCoverageReason != "" {
		t.Fatalf("invalid coverage was not reset: (%q, %q)", things[1].ContentCoverage, things[1].ContentCoverageReason)
	}

	if things[2].ContentCoverage != connectorwire.ContentCoverageFull || things[2].ContentCoverageReason != "" {
		t.Fatalf("t3 full coverage kept stale reason: (%q, %q)", things[2].ContentCoverage, things[2].ContentCoverageReason)
	}

	if things[3].ContentCoverage != "" || things[3].ContentCoverageReason != "" {
		t.Fatalf("t4 empty coverage kept orphan reason: (%q, %q)", things[3].ContentCoverage, things[3].ContentCoverageReason)
	}
}
