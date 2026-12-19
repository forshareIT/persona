package claude

import (
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// TranscriptProfile returns the Claude config profile a transcript lives under:
// the parent of its "projects" directory. It returns "" for a path outside a
// projects layout or a relative path.
func TranscriptProfile(path string) string {
	projects := filepath.Dir(filepath.Dir(path))
	if !filepath.IsAbs(path) || filepath.Base(projects) != "projects" {
		return ""
	}
	return filepath.Dir(projects)
}

// WriterStartMatches tells whether a sessions-file writer record and the
// kernel process-start mark identify the same process. fileMark is the
// platform-parsed procStart from the file ("" when that platform writes none);
// start is the kernel mark. On macOS the registry has a wall-clock startedAt
// but no native procStart, so the "darwin:" mark is compared against it.
func WriterStartMatches(start, fileMark string, startedAt int64) bool {
	if fileMark != "" {
		return fileMark == start
	}
	darwin, ok := strings.CutPrefix(start, "darwin:")
	if !ok || startedAt <= 0 {
		return false
	}
	sec, usec, _ := strings.Cut(darwin, ".")
	s, err := strconv.ParseInt(sec, 10, 64)
	us, usErr := strconv.ParseInt(usec, 10, 64)
	return err == nil && usErr == nil && time.Unix(s, us*1000).UnixMilli() <= startedAt
}

// ResumeArgvOverrides reads the model and permission mode a claude writer was
// launched with from its argv. The first value each option names wins, matching
// the node's first-non-empty composition; the bare --dangerously-skip-permissions
// flag contributes bypassPermissions at its position.
func ResumeArgvOverrides(argv []string) (model, mode string) {
	for i, arg := range argv {
		key, value, inline := strings.Cut(arg, "=")
		if !inline && i+1 < len(argv) && !strings.HasPrefix(argv[i+1], "--") {
			value = argv[i+1]
		}
		switch key {
		case "--model":
			if model == "" {
				model = value
			}
		case "--permission-mode":
			if mode == "" {
				mode = value
			}
		case "--dangerously-skip-permissions":
			if mode == "" {
				mode = "bypassPermissions"
			}
		}
	}
	return model, mode
}
