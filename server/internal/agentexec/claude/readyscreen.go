package claude

import (
	"errors"
	"strings"
)

// Pure classification of Claude Code's startup/ready screens and the keys that
// answer the first-run dialogs the node completes by itself. The polling loop
// that reads the pane and sends keys stays in the node; these decisions are
// independent of IO and are shared by the start path and its tests.

// InputBoxVisible reports whether Claude Code's prompt footer is rendered.
func InputBoxVisible(screen string) bool {
	return strings.Contains(screen, "shift+tab") || strings.Contains(screen, "? for shortcuts") ||
		strings.Contains(screen, "bypass permissions") || strings.Contains(screen, "esc to interrupt") ||
		// Claude Code 2.1.206 in default (manual) mode: "⏸ manual mode on · ← for agents", no shift+tab hint.
		strings.Contains(screen, "manual mode on") || strings.Contains(screen, "← for agents")
}

// TrustKeys returns the keys that select "Yes, I trust this folder" on Claude
// Code's trust dialog.
func TrustKeys(screen string) []string {
	if !strings.Contains(screen, "trust this folder") && !strings.Contains(screen, "Do you trust") {
		return nil
	}
	lines := strings.Split(screen, "\n")
	cur, yes := -1, -1
	for i, l := range lines {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "❯") {
			cur = i
		}
		if strings.Contains(t, "Yes, I trust") || strings.Contains(t, "Yes, proceed") {
			yes = i
		}
	}
	if yes < 0 {
		return nil
	}
	if cur < 0 {
		cur = yes
	}
	var keys []string
	for i := cur; i < yes; i++ {
		keys = append(keys, "down")
	}
	for i := cur; i > yes; i-- {
		keys = append(keys, "up")
	}
	return append(keys, "enter")
}

// ThemePickerQuestion is the first-run style picker's prompt.
const ThemePickerQuestion = "Choose the text style that looks best with your terminal"

// FirstRunKeys returns the keys that get past one of Claude Code's first-run
// screens the node can answer by itself: the style picker, then the security
// notes.
func FirstRunKeys(screen string) []string {
	if keys := ThemePickerKeys(screen); keys != nil {
		return keys
	}
	return SecurityNotesKeys(screen)
}

// ThemePickerKeys returns the keys that accept a theme on the style picker.
func ThemePickerKeys(screen string) []string {
	if !strings.Contains(Unframed(screen), ThemePickerQuestion) {
		return nil
	}
	cur, top, question := -1, -1, -1
	for i, l := range strings.Split(screen, "\n") {
		if question < 0 && strings.Contains(l, "Choose the text") {
			question = i
		}
		if question < 0 {
			continue // above the picker: the shell's own prompt may draw a ❯
		}
		if top < 0 && StyleChoice(l) != "" {
			top = i
		}
		if strings.Contains(l, "❯") {
			cur = i
		}
	}
	if top < 0 {
		if cur < 0 {
			return nil // unnumbered choices whose cursor is not drawn yet
		}
		return []string{"enter"}
	}
	if cur < top {
		cur = top // no cursor rendered yet: the first choice is already selected
	}
	var keys []string
	for i := cur; i > top; i-- {
		keys = append(keys, "up")
	}
	return append(keys, "enter")
}

// SecurityNotesKeys returns Enter for Claude Code's first-run "Security notes"
// page, which waits only for it.
func SecurityNotesKeys(screen string) []string {
	if !strings.Contains(screen, "Security notes:") || !strings.Contains(screen, "Press Enter to continue") {
		return nil
	}
	return []string{"enter"}
}

// Unframed is the screen with a box's borders and padding taken out and its
// wrapped lines joined, which is how the picker's question spans two lines.
func Unframed(screen string) string {
	var b strings.Builder
	for _, l := range strings.Split(screen, "\n") {
		t := strings.TrimSpace(strings.Trim(strings.TrimSpace(l), "│|╭╮╰╯─"))
		if t == "" {
			continue
		}
		b.WriteString(t)
		b.WriteByte(' ')
	}
	return b.String()
}

// StyleChoice is the option text of one line of the picker, or "" when the line
// is not one. The picker may be drawn inside a box, so the choice is found
// anywhere in the line.
func StyleChoice(line string) string {
	t := strings.TrimSpace(strings.Trim(strings.TrimSpace(line), "│|"))
	for i := 0; i < len(t); i++ {
		if t[i] < '0' || t[i] > '9' {
			continue
		}
		j := i
		for j < len(t) && t[j] >= '0' && t[j] <= '9' {
			j++
		}
		if j+1 < len(t) && t[j] == '.' && t[j+1] == ' ' {
			return strings.TrimSpace(strings.TrimRight(t[j+1:], "│| "))
		}
		i = j
	}
	return ""
}

// BypassConfirmQuestion is the warning that opens Claude Code's Bypass
// Permissions confirmation.
const BypassConfirmQuestion = "Claude Code running in Bypass Permissions mode"

// BypassConfirmKeys returns the keys that choose "Yes, I accept" on the Bypass
// Permissions confirmation, nil on any other screen. Only the confirmation's
// own lines count: the warning, then both choices below it, the cursor on one.
func BypassConfirmKeys(screen string) []string {
	lines := strings.Split(strings.ReplaceAll(screen, "\r", ""), "\n")
	warn, cur, yes, no := -1, -1, -1, -1
	for i, l := range lines {
		t := strings.TrimSpace(strings.ReplaceAll(l, "\u00a0", " "))
		if strings.Contains(t, BypassConfirmQuestion) {
			warn, cur, yes, no = i, -1, -1, -1 // the last one drawn is the one on screen
			continue
		}
		if warn < 0 {
			continue
		}
		label := strings.TrimSpace(strings.TrimPrefix(t, "❯"))
		switch label {
		case "Yes, I accept", "2. Yes, I accept":
			yes = i
		case "No, exit", "1. No, exit":
			no = i
		default:
			continue
		}
		if strings.HasPrefix(t, "❯") {
			cur = i
		}
	}
	if warn < 0 || yes < 0 || no < 0 || cur < 0 {
		return nil
	}
	var keys []string
	for i := cur; i < yes; i++ {
		keys = append(keys, "down")
	}
	for i := cur; i > yes; i-- {
		keys = append(keys, "up")
	}
	return append(keys, "enter")
}

// FirstRunScreen names the first-run screen the node cannot complete on its own,
// or "" when the screen is not one. These wait for a person, so the caller
// reports them at once instead of polling until the timeout.
func FirstRunScreen(screen string) string {
	switch {
	case strings.Contains(screen, "WARNING: Claude Code running in Bypass Permissions mode") && strings.Contains(screen, "Yes, I accept"):
		return "Claude Code is waiting for its first Bypass Permissions confirmation: choose default permission mode, " +
			"or review and confirm that mode in a terminal on this machine before retrying"
	case strings.Contains(screen, "Select login method:"):
		return "this machine's Claude Code has not been set up yet: it is showing the sign-in screen, run claude once in a terminal there"
	case strings.Contains(screen, "Welcome to Claude Code") && strings.Contains(screen, "Select"):
		return "this machine's Claude Code has not been set up yet: it is showing its first-run screen, run claude once in a terminal there"
	}
	return ""
}

// GoneLooks counts consecutive looks whose pane host reported the pane as gone.
// gone is whether this look's error is the host's no-such-pane error.
func GoneLooks(n int, gone bool) int {
	if gone {
		return n + 1
	}
	return 0
}

// Stalled is the error of a start whose claude ran but never showed its input
// box: its own screen stopped somewhere (a first-run screen, a dialog the node
// does not know). The start ends with agent_start_stalled and keeps the tab.
type Stalled struct{ err error }

// NewStalled wraps the underlying stall reason.
func NewStalled(err error) *Stalled { return &Stalled{err: err} }

func (e *Stalled) Error() string { return e.err.Error() }
func (e *Stalled) Unwrap() error { return e.err }

// IsStalled reports whether err is a Stalled start error.
func IsStalled(err error) bool {
	var s *Stalled
	return errors.As(err, &s)
}
