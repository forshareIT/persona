package desktop

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/nwverse/persona/server/internal/proto"
)

// StartMode is the permission mode a new desktop-app session starts in for a
// requested mode (#9350). The app imports a transcript in the mode of its last
// user line that names one, else the settings' defaultMode, and always lowers
// bypassPermissions to acceptEdits for an imported session; auto it keeps,
// unless device policy withholds auto mode. So no mode, and bypassPermissions
// (which the app would not keep), start in auto, the closest mode the app runs
// an imported session in; default, acceptEdits, auto and plan are kept as asked.
func StartMode(mode string) string {
	switch mode {
	case "default", "acceptEdits", "auto", "plan":
		return mode
	}
	return "auto"
}

// TitleMax bounds how many characters of the first message name a new chat in
// the desktop/Codex app sidebar.
const TitleMax = 40

// PlaceholderTitle names a new session before the manager names it from the
// first message: its folder's base name.
func PlaceholderTitle(dir string) string { return filepath.Base(dir) }

// PromptTitle names a new chat from the first non-empty line of prompt, spaces
// folded and cut at TitleMax; with no usable line it falls back to the
// folder's base name.
func PromptTitle(prompt, dir string) string {
	line := ""
	for _, l := range strings.Split(prompt, "\n") {
		if l = strings.Join(strings.FieldsFunc(l, unicode.IsSpace), " "); l != "" {
			line = l
			break
		}
	}
	if line == "" {
		return PlaceholderTitle(dir)
	}
	if utf8.RuneCountInString(line) > TitleMax {
		line = strings.TrimSpace(string([]rune(line)[:TitleMax])) + "…"
	}
	return line
}

// SeedEnv drops the variables that would make a seeded CLI inherit another
// Claude Code's identity: its own config dir, the Codex home, the Electron
// node flag, plus the Persona-assistant-only names supplied by the node kernel.
// The input is cloned so the caller's environment slice is never mutated.
func SeedEnv(env, extraDrop []string) []string {
	drop := map[string]bool{
		"CLAUDE_CONFIG_DIR":    true,
		"CODEX_HOME":           true,
		"ELECTRON_RUN_AS_NODE": true,
	}
	for _, k := range extraDrop {
		drop[k] = true
	}
	return slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		k, _, _ := strings.Cut(kv, "=")
		if runtime.GOOS == "windows" {
			k = strings.ToUpper(k)
		}
		return drop[k]
	})
}

// StampMode rewrites the user lines of the transcript at path that name no
// permissionMode, writing mode into them, so the desktop app imports the
// session in mode. Every other line is kept byte for byte and the file is
// replaced whole through writeAtomic (the node kernel supplies its atomic
// writer). It returns the same refusals as the node original.
func StampMode(path, mode string, writeAtomic func(string, []byte) error) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	out, stamped, lastMode, err := StampModeBytes(b, mode)
	if err != nil {
		return err
	}
	if !stamped {
		if lastMode == mode {
			return nil // a retry after the mode was already written
		}
		return errors.New("the transcript has no user line to carry it")
	}
	return writeAtomic(path, out)
}

// StampModeBytes applies the permission-mode stamp to one transcript body. It
// reports whether at least one line was stamped and the mode of the last user
// line that already named one. The plan-mode rule rejects a body whose last
// named mode is not plan, matching the node behavior.
func StampModeBytes(b []byte, mode string) (out []byte, stamped bool, lastMode string, err error) {
	field := []byte(`{"permissionMode":` + strconv.Quote(mode) + `,`)
	lines := bytes.SplitAfter(b, []byte("\n"))
	for i, line := range lines {
		body := bytes.TrimRight(line, "\r\n")
		var row struct {
			Type           string  `json:"type"`
			PermissionMode *string `json:"permissionMode"`
		}
		if len(body) < 2 || body[0] != '{' || json.Unmarshal(body, &row) != nil || row.Type != "user" {
			continue
		}
		if row.PermissionMode != nil {
			if *row.PermissionMode != "" {
				lastMode = *row.PermissionMode
			}
			continue
		}
		next := append(append(slices.Clone(field), body[1:]...), line[len(body):]...)
		if !json.Valid(bytes.TrimRight(next, "\r\n")) {
			continue
		}
		lines[i] = next
		stamped, lastMode = true, mode
	}
	if mode == proto.ModePlan && lastMode != mode {
		return nil, false, lastMode, errors.New("the transcript could not be stamped in plan mode")
	}
	return bytes.Join(lines, nil), stamped, lastMode, nil
}
