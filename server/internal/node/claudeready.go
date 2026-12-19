package node

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/agentexec/claude"
	"github.com/nwverse/persona/server/internal/host"
	"github.com/nwverse/persona/server/internal/osproc"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/screen"
)

// The pure Claude-ready screen classification and key selection (input box,
// trust/first-run/Bypass dialogs, startup error naming, gone-look counting and
// the stalled error) live in agentexec/claude/readyscreen.go. This file keeps
// the polling orchestration (waitReady) and thin same-name wrappers so the
// node's other start/evidence/dialog call sites and white-box tests are stable.

// screenDialog is a dialog read off a pane (screen.ParseDialog); named here, where waitReady's screen variable
// shadows the screen package.
type screenDialog = screen.Dialog

// claudeStartWait is how long a new tab's shell may take to run claude: on a machine busy with a dozen agents,
// loading ~/.zshrc took most of a minute (#1396). claudeReadyWait is how long claude then has to show its input box.
// A node's claudeStart and claudeReady replace them when set (tests shorten both): fields, not package variables a
// test reassigns, since a start's goroutine reads them after the request that began it has returned (#4800).
const claudeStartWait, claudeReadyWait = 3 * time.Minute, time.Minute

// claudeGoneWait is how long herdr may go without naming the claude it saw in a starting pane, with only a shell in
// front, before the start fails as claude having exited (#1447): a wrapper that runs claude twice is back in it sooner.
const claudeGoneWait = 3 * time.Second

// bypassConfirmTries is how many times a start presses "Yes, I accept"; a confirmation still on screen after that is
// reported (bypassNotAccepted) instead of pressed again.
const bypassConfirmTries = 3

const bypassNotAccepted = "Claude Code's Bypass Permissions confirmation stayed on screen after Persona chose \"Yes, I accept\" " +
	"for this start: accept it in a terminal on this machine, or start the session in another permission mode"

// claudeWaits is how long this node's starts wait for the shell to run claude, then for claude's input box.
func (n *Node) claudeWaits() (start, ready time.Duration) {
	start, ready = claudeStartWait, claudeReadyWait
	if n.claudeStart > 0 {
		start = n.claudeStart
	}
	if n.claudeReady > 0 {
		ready = n.claudeReady
	}
	return start, ready
}

// readinessPoll keeps normal terminal starts at their existing cadence. Scripted
// hosts produce their frames and rollouts synchronously and can be observed sooner.
func (n *Node) readinessPoll() time.Duration {
	if n.readyPoll > 0 {
		return n.readyPoll
	}
	return 500 * time.Millisecond
}

// startWait bounds a whole start: the shell, claude, and the first message after.
func (n *Node) startWait() time.Duration {
	start, ready := n.claudeWaits()
	return start + ready + 30*time.Second
}

// waitReady polls until claude's input box is on screen, accepting the folder-trust dialog on the way.
// herdr reports the trust dialog as idle, so the screen is the source of truth. The wait for the input box starts
// once claude runs in the pane: a slow shell before it is not claude being slow. A wait in a herdr pane that ends with
// the input box on screen and herdr knowing no agent there (agent_not_found, or none named) says so: herdr does not
// know that program as Claude (#3454). probe (nil: none) is a start's command: while claude has not come, the tab's
// shell saying it cannot run it ends the wait at once with a coded refusal (shellmiss.go, #1642). A start in a pane
// whose host's word is not enough (startNeedsEvidence) takes claude as come only with evidence of its own, and ends
// as not delivered when its line never reached the tab (#10588).
func (n *Node) waitReady(ctx context.Context, pane string, probe *startProbe) (*host.Agent, error) {
	startWait, readyWait := n.claudeWaits()
	poll := n.readinessPoll()
	deadline := time.Now().Add(startWait)
	running := false
	h, _, _ := n.paneHost(pane)
	_, onHerdr := h.(*herdrHost)
	ownEvidence := probe != nil && startNeedsEvidence(h)
	echoed := false // ownEvidence: the start's line has shown in the pane at some look
	started := func() {
		if !running {
			running = true
			deadline = time.Now().Add(readyWait)
		}
	}
	readyStreak := 0
	unrecognised := false   // at the last look herdr knew no claude in the pane while its input box was on screen
	sawClaude := false      // herdr has named claude in the pane
	var goneSince time.Time // since when herdr has named no agent there after sawClaude, with only a shell in front
	shellSaid := ""         // a not-found line the tab's shell printed after the command, of something else than it
	bypassTries := 0        // times the Bypass Permissions confirmation was accepted (acceptBypass)
	gone := 0               // looks in a row at which the pane's host listed no such pane (errNoOrcaTerminal)
	dialogLooks := 0        // looks in a row at which a dialog none of claudeStartDialogs is was on screen
	autoCompactAnswers := 0
	var dialog *screenDialog
	var exited paneStartExit
	policy := startDialogPolicy{
		AcceptBypass:           probe != nil && probe.acceptBypass,
		DeclineExternalImports: probe != nil && probe.declineExternalImports,
	}
	if probe != nil {
		exited.file = probe.startFile
	}
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(poll):
		}
		screen, err := n.readPane(ctx, pane, "visible", 60)
		if gone = goneLooks(gone, err); gone >= paneGoneLooks && !running {
			return nil, errPaneGone()
		}
		if err != nil {
			continue
		}
		if ownEvidence && !echoed {
			echoed = probe.echoed(screen)
		}
		// The start-up dialogs the node answers by itself (startdialogs.go claudeStartDialogs): the folder's trust, the
		// first-run style picker and security notes, the offer to make auto mode the default (declined: the user's
		// settings stay as they are), and Claude Code's Bypass Permissions confirmation, on a start Persona itself asked
		// for bypass because the user chose it (Allow all on the task or the New session sheet): "Yes, I accept" is that
		// same choice. The external imports dialog is declined for disposable plugin worktrees.
		if d, keys := matchStartDialog(claudeStartDialogs, screen, policy); d != nil {
			if d.Name == startDialogBypass {
				if bypassTries >= bypassConfirmTries {
					return nil, errors.New(bypassNotAccepted)
				}
				bypassTries++
				log.Printf("start in pane %s: accepting Claude Code's Bypass Permissions confirmation (the start asked for bypass)", pane)
			} else if d.Name == startDialogAutoMode {
				log.Printf("start in pane %s: declining Claude Code's offer to make auto mode the default (keys %v)", pane, keys)
			} else if d.Name == startDialogAutoCompact {
				const answerLimit = 3
				if autoCompactAnswers == answerLimit {
					return nil, claude.NewStalled(fmt.Errorf("Claude Code's /autocompact notice is still on screen after %d attempts to keep the current threshold", answerLimit))
				}
				autoCompactAnswers++
			} else if d.Name == startDialogExternalImports {
				log.Printf("start in pane %s: declining Claude Code's external instructions import (keys %v)", pane, keys)
			}
			if d.Started {
				started()
			}
			_ = n.sendKeys(ctx, pane, keys...)
			readyStreak, dialogLooks = 0, 0
			time.Sleep(time.Second)
			continue
		}
		if reason := claudeStartupError(screen); reason != "" {
			return nil, errors.New(reason)
		}
		// A dialog the node does not know, on a start (probe: not a wait for a running claude's box again): counted
		// here, reported below once it stayed unknownDialogLooks looks with Claude running. An external imports
		// confirmation proves Claude started even if the host has yet to recognize it.
		externalImports := false
		if probe != nil {
			if dialog = unknownStartDialog(screen, policy); dialog != nil {
				dialogLooks++
				externalImports = externalImportsShown(screen)
				if externalImports {
					started()
				}
			} else {
				dialogLooks = 0
			}
		}
		stuck := func() error {
			if running && dialog != nil && dialogLooks >= unknownDialogLooks {
				log.Printf("start in pane %s: an unrecognized dialog blocks it: %q", pane, dialog.Question)
				return unknownDialogError(dialog)
			}
			return nil
		}
		a, err := n.paneAgent(ctx, pane)
		if gone = goneLooks(gone, err); gone >= paneGoneLooks && !running {
			return nil, errPaneGone()
		}
		claude := err == nil && a != nil && a.Agent == "claude"
		if claude && ownEvidence && !running && !probe.claudeCame(screen) {
			claude = false // the host's word alone: looked at as a tab where claude has not come
		}
		if !claude {
			// The tab's shell could not run the command (a launcher its rc files do not define, a claude not on its
			// PATH): it said so right after it and is back at its prompt, and claude will not come (#1642).
			// Or it did not take the typed line at all: a startup question ate its head (#2570). The start types it again.
			if probe != nil && !sawClaude && !running && (mayHaveShellMiss(screen) || probe.mayBeRejected(screen)) {
				if full, rerr := n.readPane(ctx, pane, "recent-unwrapped", 60); rerr == nil {
					refused, other := probe.verdict(full, func() bool { return n.shellBackOrUnknown(ctx, pane) })
					if refused != nil {
						return nil, refused
					}
					if line := probe.rejectedLine(full); line != "" {
						return nil, &startLineRejected{line: line}
					}
					shellSaid = other
				}
			}
			if !sawClaude {
				if err := exited.check(ctx, n, pane, "Claude Code", screen); err != nil {
					return nil, err
				}
			}
			if onHerdr && (err == nil || errors.Is(err, host.ErrNoAgent)) {
				unrecognised = inputBoxVisible(screen)
				// claude came up and exited (a launcher's bad config, a failed login): no input box will come, so the
				// start ends now rather than at the deadline; the caller shows the pane's last lines, which say why.
				switch {
				case !sawClaude || !n.shellInFront(ctx, pane):
					goneSince = time.Time{}
				case goneSince.IsZero():
					goneSince = time.Now()
				case time.Since(goneSince) >= claudeGoneWait:
					return nil, errors.New("claude exited before showing its input box")
				}
			}
			if err := stuck(); err != nil {
				return nil, err
			}
			readyStreak = 0
			continue
		}
		sawClaude, goneSince = true, time.Time{}
		unrecognised = false
		started()
		if a.AgentStatus == proto.StatusBlocked && !externalImports {
			return a, nil // some other dialog; the phone shows it as a screen interaction
		}
		if err := stuck(); err != nil {
			return nil, err
		}
		// An Orca fork that cannot read claude's title once the tab is renamed reports no state until claude's first hook
		// (#4438): with claude in front, the screen decides, as long as it does not show a turn running.
		quiet := a.AgentStatus == proto.StatusIdle || a.AgentStatus == proto.StatusDone ||
			a.AgentStatus == proto.StatusUnknown && !strings.Contains(screen, "esc to interrupt")
		if quiet && inputBoxVisible(screen) {
			readyStreak++
			if readyStreak >= 2 {
				return a, nil
			}
			continue
		}
		readyStreak = 0
	}
	if unrecognised {
		wait := startWait
		if running { // the trust dialog was answered: the wait after it
			wait = readyWait
		}
		return nil, n.unrecognisedClaude(ctx, pane, wait)
	}
	if !running && shellSaid != "" {
		return nil, fmt.Errorf("claude did not start within %s: after the command the tab's shell printed %q", startWait, shellSaid)
	}
	if !running && gone > 0 {
		return nil, errPaneGone()
	}
	if !running && ownEvidence && !echoed && probe.unread() {
		return nil, startNotDelivered(startWait)
	}
	if !running {
		return nil, fmt.Errorf("claude did not start within %s: the tab's shell had not run it yet (is the machine busy?)", startWait)
	}
	// A start stuck on first-run screens the screen matching does not name: say so from the onboarding flag instead
	// of leaving only the generic timeout (claudeonboarding.go).
	if hint := n.onboardingBlockHint(ctx); hint != "" {
		return nil, claude.NewStalled(fmt.Errorf("claude did not become ready within %s of starting: %s", readyWait, hint))
	}
	return nil, claude.NewStalled(fmt.Errorf("claude did not become ready within %s of starting", readyWait))
}

// claudeStalled is the node-visible alias for the extracted stalled error, so
// control and evidence tests keep their errors.As target.
type claudeStalled = claude.Stalled

// unrecognisedClaude is why a start in a herdr pane failed whose claude showed its input box while herdr never
// reported it, with the programs herdr sees in front of the pane.
func (n *Node) unrecognisedClaude(ctx context.Context, pane string, wait time.Duration) error {
	sees := ""
	if h, ref, err := n.paneHost(pane); err == nil {
		if f, ok := h.(host.ForegroundNamer); ok {
			if names, err := f.PaneForeground(ctx, ref); err == nil && len(names) > 0 {
				sees = " (herdr sees " + strings.Join(names, ", ") + " in front)"
			}
		}
	}
	return fmt.Errorf("claude's input box is on screen but herdr did not recognise the agent within %s%s: is claude a wrapper? "+
		"herdr knows Claude by its process name, or by HERDR_AGENT=claude, which the node types in front of the launcher "+
		"in a bash, zsh, fish, sh, dash or ksh pane; herdr on Windows and before 0.7.1 (0.7.5 on macOS) ignores it, and a "+
		"launcher that runs another command first (an alias starting with export or cd) does not pass it on to claude", wait, sees)
}

// shellInFront: the pane's host names its foreground programs and they are all shells (the agent in it has exited).
func (n *Node) shellInFront(ctx context.Context, pane string) bool {
	h, ref, err := n.paneHost(pane)
	if err != nil {
		return false
	}
	f, ok := h.(host.ForegroundNamer)
	if !ok {
		return false
	}
	names, err := f.PaneForeground(ctx, ref)
	if err != nil || len(names) == 0 {
		return false
	}
	for _, name := range names {
		if !shellProgram(name) {
			return false
		}
	}
	return true
}

func inputBoxVisible(screen string) bool { return claude.InputBoxVisible(screen) }

func trustKeys(screen string) []string { return claude.TrustKeys(screen) }

const themePickerQuestion = claude.ThemePickerQuestion

func firstRunKeys(screen string) []string { return claude.FirstRunKeys(screen) }

func themePickerKeys(screen string) []string { return claude.ThemePickerKeys(screen) }

func securityNotesKeys(screen string) []string { return claude.SecurityNotesKeys(screen) }

func unframed(screen string) string { return claude.Unframed(screen) }

func styleChoice(line string) string { return claude.StyleChoice(line) }

const bypassConfirmQuestion = claude.BypassConfirmQuestion

func bypassConfirmKeys(screen string) []string { return claude.BypassConfirmKeys(screen) }

func firstRunScreen(screen string) string { return claude.FirstRunScreen(screen) }

// claudeStartupError names a fatal startup line the shell or claude printed, or
// the first-run screen the node cannot complete; "" when the screen is fine.
func claudeStartupError(text string) string {
	if reason := startupErrorLine(text, "There's an issue with the selected model", "There’s an issue with the selected model",
		"Warning: Unknown --effort value", "No conversation found with session ID", "Error: No conversation found"); reason != "" {
		return reason
	}
	return firstRunScreen(unframed(text))
}

func lastLines(s string, n int) string { return osproc.LastLines(s, n) }

// paneGoneLooks: this many looks in a row (500 ms apart) at which the pane's host lists no such pane end a start
// whose claude has not come: a pane that is gone does not come back.
const paneGoneLooks = 6

// goneLooks counts the looks in a row whose error says the pane's host lists no such pane (Orca's errNoOrcaTerminal),
// rather than failing to answer: n+1 then, else 0.
func goneLooks(n int, err error) int {
	return claude.GoneLooks(n, errors.Is(err, errNoOrcaTerminal))
}

// errPaneGone: not a slow shell, the node lost the pane (closed, or its engine moved it where the node does not find
// it, #5547).
func errPaneGone() error {
	return errors.New("claude did not start: the new tab's pane could not be found any more")
}
