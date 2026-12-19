package extmgr

import (
	"context"
	"errors"
	"net"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/connector"
	"github.com/nwverse/persona/server/internal/connectorwire"
	"github.com/nwverse/persona/server/internal/mailwire"
	"github.com/nwverse/persona/server/internal/rpc"
)

// readInbox reads one round's sources and always names all registered sources for the assistant.
func (h *Manager) readInbox(ctx context.Context, round inboxRound, only ...string) assistantwire.InboxRound {
	r := assistantwire.InboxRound{Round: round.wire(), Sources: []assistantwire.InboxSource{}, Names: map[string]string{}}
	if h.connectors == nil {
		return r
	}
	h.enforceIMessageVisibility()
	for _, c := range h.connectors.All() {
		r.Names[c.ID()] = connector.DisplayName(ctx, c)
	}
	if round == roundFull {
		r.Mail, r.MailReadError = h.readMail(ctx)
	}
	if round != roundChats {
		r.Sources = h.readConnectors(ctx, only...)
	}
	h.readSubscriptions(ctx, &r, round != roundChats)
	return r
}

// readMail reads the latest page of every eligible mailbox, up to inboxMailParallel accounts at once, in account
// order. An unreadable folder is left out and its account named in Failed. nil when mail is off or listing fails.
func (h *Manager) readMail(ctx context.Context) (*assistantwire.InboxMailRead, connectorwire.SyncReadCode) {
	if h.inboxVisibilityBlocksSource("mail") {
		return nil, ""
	}
	// Add to Inbox off (#5307): no mail round, so the manager keeps the mail items it has; search, replies and the
	// knowledge base go on.
	if !h.mailAvailable() || !h.connectors.Feeds(mailID, connector.FeedInbox) {
		return nil, ""
	}
	// Each folder read belongs to this run. If the process exits, discard
	// partial pages and let the next round resume from the committed state.
	ctx, release, ok := h.mail.BindRun(ctx)
	if !ok {
		return nil, ""
	}
	defer release()
	round := h.startMailSync(inboxMailPoll)
	accounts, err := h.mail.ListAccounts()
	inventoryCode := confirmedMailReadError(err)
	round.note(connectorwire.SyncInboxAccounts, "", inventoryCode)
	if err != nil {
		h.saveMailSync(ctx, round)
		return nil, inventoryCode
	}
	round.listed(accounts)
	read := make([]*assistantwire.InboxMailAccount, len(accounts))
	results := make([]mailAccountRead, len(accounts))
	slots := make(chan struct{}, inboxMailParallel)
	var wg sync.WaitGroup
	for i, a := range accounts {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			read[i], results[i] = h.readMailAccount(ctx, a)
		})
	}
	wg.Wait()
	if ctx.Err() != nil {
		return nil, ""
	}
	out := &assistantwire.InboxMailRead{Accounts: []assistantwire.InboxMailAccount{}}
	var health map[string]string // the accounts' status after the round (mail settings'), read once one failed
	checked := false
	now := time.Now()
	round.inboxBlockedSince = make(map[connectorwire.SyncSubject]time.Time, len(accounts))
	for i, acc := range read {
		a := accounts[i]
		if acc != nil {
			out.Accounts = append(out.Accounts, *acc)
		}
		result := results[i]
		var blockedSince time.Time
		if result.inboxBlocked {
			blockedSince = round.at
		}
		round.inboxBlockedSince[connectorwire.SyncSubject(a.ID)] = blockedSince
		err := result.firstError()
		code := confirmedMailReadError(err)
		if err != nil && code != connectorwire.SyncReadTimeout && code != connectorwire.SyncReadLoginRefused {
			if !checked {
				health, checked = h.mailHealth(), true
			}
			if health != nil {
				status, there := health[a.ID.String()]
				if !there {
					continue // deleted while being read
				}
				if status == "error" {
					code = connectorwire.SyncReadLoginRefused
				}
			}
		}
		folders, summaries := confirmedMailReadError(result.folders), confirmedMailReadError(result.summaries)
		if summaries == connectorwire.SyncReadLoginRefused {
			code = connectorwire.SyncReadLoginRefused
		}
		round.note(connectorwire.SyncInboxFolders, a.ID, folders)
		if summaries != "" || result.folders == nil && result.readPages {
			round.note(connectorwire.SyncInboxSummaries, a.ID, summaries)
		}
		round.note(connectorwire.SyncInboxAccount, a.ID, code)
		h.inboxReads.note("mail:"+a.ID.String(), now, string(code))
		if code != "" {
			out.Failed = append(out.Failed, assistantwire.InboxMailFailed{ID: a.ID.String(), Email: a.Email, ReadError: string(code)})
		}
	}
	saved := h.saveMailSync(ctx, round)
	for i, failure := range out.Failed {
		out.Failed[i].Notice = mailReadNotice(saved[connectorwire.SyncInboxAccount][connectorwire.SyncSubject(failure.ID)])
	}
	return out, ""
}

type mailAccountRead struct {
	inboxBlocked       bool
	folders, summaries error
	readPages          bool
}

func (r mailAccountRead) firstError() error {
	if r.folders != nil {
		return r.folders
	}
	return r.summaries
}

// readMailAccount keeps INBOX on the original wire field so an older assistant only processes that mailbox.
// A failed folder's page is left out. Other pages can be applied while the account reports that it is behind.
func (h *Manager) readMailAccount(ctx context.Context, a mailwire.MailAccount) (*assistantwire.InboxMailAccount, mailAccountRead) {
	boxes, err := h.mail.IntakeMailboxes(ctx, a.ID.String())
	result := mailAccountRead{folders: err, readPages: len(boxes) > 0}
	if err != nil {
		boxes = []string{"INBOX"}
	}
	acc := &assistantwire.InboxMailAccount{ID: a.ID.String(), Email: a.Email, Messages: []assistantwire.InboxMailSummary{}}
	for _, box := range boxes {
		res, err := h.mail.ListMessages(ctx, mailwire.ListOptions{AccountID: a.ID, Mailbox: box, Limit: 40})
		if err != nil {
			if box == "INBOX" {
				acc.InboxUnavailable = true
				result.inboxBlocked = true
			}
			if result.summaries == nil || errors.Is(err, mailwire.ErrLoginRefused) {
				result.summaries = err
			}
			continue
		}
		msgs := make([]assistantwire.InboxMailSummary, 0, len(res.Messages))
		for _, m := range res.Messages {
			msgs = append(msgs, assistantwire.InboxMailSummary{Mailbox: box, UID: m.UID, MessageID: m.MessageID.String(),
				Subject: m.Subject, From: mailAddress(m.From), To: mailAddresses(m.To), Date: m.Date, Snippet: m.Snippet, Seen: m.Seen, Answered: m.Answered})
		}
		if box == "INBOX" {
			acc.UIDValidity, acc.Messages = res.UIDValidity, msgs
		} else {
			acc.Folders = append(acc.Folders, assistantwire.InboxMailFolder{Name: box, UIDValidity: res.UIDValidity, Messages: msgs})
		}
	}

	if acc.InboxUnavailable && len(acc.Folders) == 0 {
		return nil, result
	}
	return acc, result
}

// mailHealth is each mail account's status by id as mail settings show it ("error": its server refuses the login;
// a failed read just now has set it); nil when the accounts can't be listed.
func (h *Manager) mailHealth() map[string]string {
	accounts, err := h.mail.ListAccounts()
	if err != nil {
		h.logf("inbox: mail account status unavailable: %s", mailReadErrorOf(err))
		return nil
	}
	out := map[string]string{}
	for _, a := range accounts {
		out[a.ID.String()] = string(a.Status)
	}
	return out
}

// mailReadErrorOf is a failed read of a mail account as a short code, as readErrorOf: the mail service's own
// deadline and the network's are timeouts too.
func mailReadErrorOf(err error) string {
	var ne net.Error
	if errors.Is(err, mailwire.ErrTimedOut) || errors.As(err, &ne) && ne.Timeout() {
		return assistantwire.ReadTimeout
	}
	return readErrorOf(err)
}

func mailAddress(a mailwire.Address) assistantwire.MailAddress {
	return assistantwire.MailAddress{Name: a.Name, Email: a.Email}
}

func mailAddresses(list []mailwire.Address) []assistantwire.MailAddress {
	out := []assistantwire.MailAddress{}
	for _, a := range list {
		out = append(out, mailAddress(a))
	}
	return out
}

// readConnectors reads the things and abilities of the selected Inbox connectors, or all of them when only is empty.
// One the user turned "Add to Inbox" off for, not signed in, or a hub.json plugin's waiting for the triage model is
// read with nothing (nothing of it waits). A failed Collect reports the error and keeps what the source had.
// A connector whose Inbox feed moved to its default subscription gets its rows from that subscription (#6265).
func (h *Manager) readConnectors(ctx context.Context, only ...string) []assistantwire.InboxSource {
	out := []assistantwire.InboxSource{}
	h.reconcileIMessageAI(ctx)
	migrated := map[string]bool{}
	if subs := h.subsLive.Load(); subs != nil {
		var err error
		if migrated, err = subs.Migrated(ctx); err != nil {
			h.logf("inbox: migrated sources: %v", err)
			return out // which built-ins to read is not known: none this round, rather than one twice
		}
	}
	for _, c := range h.connectors.All() {
		if len(only) > 0 && !slices.Contains(only, c.ID()) {
			continue
		}
		if migrated[c.ID()] {
			continue
		}
		in, ok := connector.As[connector.Inbox](c)
		if !ok {
			continue
		}
		src := assistantwire.InboxSource{ID: c.ID(), Name: connector.DisplayName(ctx, c), Extension: fromExtension(c.ID()), Migrated: isMigrated(c.ID()),
			Things: []connector.InboxThing{}}
		if h.inboxVisibilityBlocksSource(c.ID()) {
			src.Off = true
			out = append(out, src)
			continue
		}
		state := connector.StatusOf(ctx, c).State
		if !h.connectors.Feeds(c.ID(), connector.FeedInbox) || state != connector.StateOK && state != connector.StateRateLimited ||
			h.waitsForTriageModel(ctx, c) { // a hub.json plugin's that needs the triage model (extension_inbox.go)
			src.Off = true
			out = append(out, src)
			continue
		}
		things, err := in.Collect(ctx)
		if err != nil {
			h.logf("inbox: %s: %v", c.ID(), err)
			src.ReadError = readErrorOf(err) // the manager keeps what it had and the apps say it is behind
			h.inboxReads.note(c.ID(), time.Now(), src.ReadError)
			out = append(out, src)
			continue
		}
		h.inboxReads.note(c.ID(), time.Now(), "")
		h.vetThings(c, things)
		src.Things = things
		withAbilities(&src, c)
		out = append(out, src)
	}
	return out
}

// withAbilities gives a connector's round entry what the Inbox does with its things besides taking them: grouping
// (group, meta), settling, and its kinds as it describes them. A built-in read through its default subscription
// gets the same (#6381), so nothing it does is lost at the switch.
func withAbilities(src *assistantwire.InboxSource, c connector.Connector) {
	_, src.Group = connector.As[connector.Grouper](c)
	_, src.Meta = connector.As[connector.EventWriter](c)
	src.MetaDescription = strings.TrimSpace(c.Manifest().MetaDescription)
	_, src.Settles = connector.As[connector.InboxSettler](c)
	for _, kind := range c.Manifest().Kinds {
		if d, ok := extensionKinds.Load(c.ID() + "/" + kind); ok {
			if src.Kinds == nil {
				src.Kinds = map[string]string{}
			}
			src.Kinds[kind] = d.(string)
		}
	}
}

// readErrorOf is a failed Collect as a short code: its text may hold an address or a token, the code does not.
func readErrorOf(err error) string {
	var re *rpc.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return assistantwire.ReadTimeout
	case errors.As(err, &re) && re.Code == "rate_limited":
		return assistantwire.ReadRateLimited
	}
	return assistantwire.ReadFailed
}

func isMigrated(id string) bool { return slices.Contains(connector.MigratableConnectors, id) }

// thingRulesMost is the most of a thing's rules the model gets (runes; the rest is cut): what the convention's
// triage_rules setting allows (docs/extensions/extensions.md "Conventional settings").
const (
	thingRulesMost          = 4000
	thingCoverageReasonMost = 120
)

// vetThings holds a connector's things to its manifest: a tier the inbox does not know is dropped (the model
// decides), a kind it did not declare is logged once (prompts/inbox/kinds/<id>.md may not say what it means); rules
// are cut to thingRulesMost; content coverage is validated against the closed enum and its reason is sanitized.
func (h *Manager) vetThings(c connector.Connector, things []connector.InboxThing) {
	kinds := c.Manifest().Kinds
	for i := range things {
		t := &things[i]
		t.Rules = clip(strings.TrimSpace(t.Rules), thingRulesMost)
		if t.Tier != "" && !t.Tier.Known() {
			h.logf("inbox: %s: unknown tier %q", c.ID(), t.Tier)
			t.Tier = ""
		}
		if t.ContentCoverage != "" && !t.ContentCoverage.Known() {
			h.logf("inbox: %s: unknown content_coverage %q", c.ID(), t.ContentCoverage)
			t.ContentCoverage = ""
			t.ContentCoverageReason = ""
		} else if t.ContentCoverage == "" || t.ContentCoverage == connectorwire.ContentCoverageFull {
			t.ContentCoverageReason = ""
		} else {
			t.ContentCoverageReason = sanitizeCoverageReason(t.ContentCoverageReason)
		}
		if t.Kind != "" && !slices.Contains(kinds, t.Kind) {
			if _, logged := undeclaredKinds.LoadOrStore(c.ID()+"\x00"+t.Kind, true); !logged {
				h.logf("inbox: %s: kind %q is not in its manifest", c.ID(), t.Kind)
			}
		}
	}
}

func sanitizeCoverageReason(raw string) string {
	var b strings.Builder
	lastSpace := false
	runes := 0
	for _, r := range strings.TrimSpace(raw) {
		if unicode.IsSpace(r) || r == '\u2028' || r == '\u2029' {
			if !lastSpace && b.Len() > 0 && runes < thingCoverageReasonMost {
				b.WriteByte(' ')
				lastSpace = true
				runes++
			}
			continue
		}
		if unicode.IsControl(r) {
			continue
		}
		if runes >= thingCoverageReasonMost {
			break
		}
		b.WriteRune(r)
		lastSpace = false
		runes++
	}
	return strings.TrimSpace(b.String())
}

var undeclaredKinds sync.Map
