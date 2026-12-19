package desktop

import (
	"strconv"
	"time"

	"github.com/nwverse/persona/server/internal/lazyre"
)

// BundleID is Claude Desktop's application bundle id (the value lsappinfo
// reports for the front app).
const BundleID = "com.anthropic.claudefordesktop"

// AttendIdle is how long someone may be idle before the app counts them away:
// the app's own rule for attending a session.
const AttendIdle = 5 * time.Minute

var (
	bundleIDLine = lazyre.New(`"CFBundleIdentifier"\s*=\s*"([^"]*)"`)
	hidIdleLine  = lazyre.New(`"HIDIdleTime"\s*=\s*(\d+)`)
)

// FrontBundleID is the bundle id in `lsappinfo info -only bundleid` output; ""
// when the output names none.
func FrontBundleID(out string) string {
	if m := bundleIDLine.FindStringSubmatch(out); m != nil {
		return m[1]
	}
	return ""
}

// HIDIdle reads how long the person did nothing from `ioreg -c IOHIDSystem`
// output (HIDIdleTime, in nanoseconds).
func HIDIdle(out string) (time.Duration, bool) {
	m := hidIdleLine.FindStringSubmatch(out)
	if m == nil {
		return 0, false
	}
	ns, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil {
		return 0, false
	}
	return time.Duration(ns), true
}
