package node

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nwverse/persona/server/internal/agentexec/claude"
	"github.com/nwverse/persona/server/internal/host"
	"github.com/nwverse/persona/server/internal/proto"
)

// The live status-line parser and the change/retry merge decision live in
// agentexec/claude/statusline.go. This file keeps the watch-pump orchestration,
// the one-read-at-a-time goroutine and the wire push, plus same-name wrappers
// for the white-box tests and the live-pane diagnostic.

// statusLineRE stays available to the herdrlive diagnostic test.
var statusLineRE = claude.StatusLineRE

func parseClaudeStatus(text string) (proto.SessionLive, bool) {
	return claude.ParseStatus(text)
}

func sameLive(a, b *proto.SessionLive) bool { return claude.SameLive(a, b) }

// liveEvery is how often a watched, working Claude's status line is read (in whole ticks of the watch pump,
// session_watch.go); liveReadTimeout bounds one read. liveEvery is atomic because a pump goroutine can read it
// while a test overrides it after a prior test's pump is still starting.
var (
	liveEveryNanos  atomic.Int64
	liveReadTimeout = 3 * time.Second
)

func init() { liveEveryNanos.Store(int64(time.Second)) }

// liveEvery is the current status-line cadence.
func liveEvery() time.Duration { return time.Duration(liveEveryNanos.Load()) }

// liveLines is how much of the visible screen is read: the status line sits right above the input box at the bottom.
const liveLines = 60

// liveTicks is liveEvery in ticks of the watch pump (at least one).
func liveTicks() int { return max(1, int(liveEvery()/watchEvery)) }

// liveWatch is a watch's status line: whether a read is under way, and what went out last.
type liveWatch struct {
	reading atomic.Bool // a read is under way: the pump does not start another
	mu      sync.Mutex  // orders the pushes, so a read that ends after the watch did sends nothing
	last    *proto.SessionLive
	ended   bool
}

// pumpLive is a watch's status line, read once every liveTicks ticks of the pump: about once a second while the agent
// works, pushed as session.live only when it changed (At aside), and live: null once the turn stops or the line goes
// (when something was sent; endLive sends it when the watch ends). The read runs in a goroutine of its own, one at a
// time per watch, so a slow screen read holds up neither the transcript nor another session; an agent at rest with
// nothing out costs no goroutine.
func (n *Node) pumpLive(w *watch) {
	lw := &w.live
	if lw.reading.Load() {
		return // the last read is still under way: this one is skipped, as a busy ticker's was
	}
	pane := n.livePane(w.id)
	if pane == "" {
		if live := n.pluginCompactionLive(w.id, time.Now()); live != nil {
			n.setLive(w, live)
			return
		}
		lw.mu.Lock()
		shown := lw.last != nil
		lw.mu.Unlock()
		if !shown {
			return
		}
	}
	lw.reading.Store(true)
	go func() {
		defer lw.reading.Store(false)
		var l *proto.SessionLive
		if pane != "" {
			var ok bool
			if l, ok = n.readLive(w.ctx, pane); !ok {
				return
			}
		}
		n.setLive(w, l)
	}()
}

// pluginCompactionLive is what Persona's plugin reported a pane-less outside Claude is compacting, refreshed every
// few seconds so clients keep the line. The pump calls it only when no readable pane exists. A report whose process
// exited, or whose end was lost past ccPluginCompactionTTL, is no live line.
func (n *Node) pluginCompactionLive(id string, now time.Time) *proto.SessionLive {
	c, ok := n.ccPlugins.compaction(id)
	if !ok {
		return nil
	}
	if now.Sub(c.started) >= ccPluginCompactionTTL || !processAlive(c.pid, c.procStart) {
		n.ccPlugins.endCompaction(id, c.pid)
		return nil
	}
	elapsed := int(now.Sub(c.started) / time.Second)
	every := max(1, ccPluginCompactionEveryS)
	if elapsed < every {
		elapsed = 1
	} else {
		elapsed -= elapsed % every
	}
	return &proto.SessionLive{
		Verb:     "Compacting conversation",
		ElapsedS: elapsed,
		At:       now.UTC().Format(time.RFC3339),
	}
}

// wakeCompactionLive lets a compaction report update its watched session now, rather than at the next live tick.
func (n *Node) wakeCompactionLive(id string) {
	n.mu.Lock()
	w := n.watches[id]
	n.mu.Unlock()
	if w != nil {
		go n.pumpLive(w)
	}
}

// setLive pushes l as the watch's status line, unless it is the one that went out last (At aside) or the watch ended.
// The retry carry-over and change gate are the extracted claude.MergeLive decision; this holds the ordering lock and
// does the wire push.
func (n *Node) setLive(w *watch, l *proto.SessionLive) {
	lw := &w.live
	lw.mu.Lock()
	defer lw.mu.Unlock()
	emit := claude.MergeLive(lw.last, l, lw.ended)
	if emit == nil {
		return
	}
	lw.last = emit
	n.pushLive(w.id, emit)
}

// endLive: the watch ended (session.unwatch, or its connection closed). A line that went out ends with null.
func (n *Node) endLive(w *watch) {
	lw := &w.live
	lw.mu.Lock()
	defer lw.mu.Unlock()
	lw.ended = true
	if lw.last != nil {
		lw.last = nil
		n.pushLive(w.id, nil)
	}
}

func (n *Node) pushLive(id string, l *proto.SessionLive) {
	if n.peer != nil {
		_ = n.peer.Notify("session.live", map[string]any{"session_id": id, "live": l})
	}
}

// liveHosts are the hosts whose screens readLive reads, each as plain text through readPane, which parseClaudeStatus
// takes as it is (the previous tracker's #3904; tmux since #17413). botmux has no screen of its own.
var liveHosts = map[string]bool{host.Herdr: true, host.HerdrCore: true, host.Orca: true, host.Tmux: true}

// livePane is the pane whose status line is read for session id: "" when it is not a working Claude on a screen
// readLive can read (then the line is null).
func (n *Node) livePane(id string) string {
	a, found := n.agent(id)
	if !found || a.Agent != "claude" || a.AgentStatus != proto.StatusWorking || a.PaneID == "" ||
		!liveHosts[n.hosts.Ref(a.PaneID).Kind] || n.isAssistantSession(id) {
		return ""
	}
	return a.PaneID
}

// readLive is the status line on pane now: nil when it shows none; ok is false when the screen could not be read (keep
// what was sent; a failing read is not logged, it would be every second).
func (n *Node) readLive(ctx context.Context, pane string) (*proto.SessionLive, bool) {
	rctx, cancel := context.WithTimeout(ctx, liveReadTimeout)
	defer cancel()
	text, err := n.readPane(rctx, pane, "visible", liveLines)
	if err != nil {
		return nil, false
	}
	l, ok := parseClaudeStatus(text)
	if !ok {
		return nil, true
	}
	l.At = time.Now().UTC().Format(time.RFC3339)
	return &l, true
}
