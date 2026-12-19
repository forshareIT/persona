//go:build darwin

package desktop

import (
	"context"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// attendCache keeps the answer briefly: one list asks for every desktop
// session that rests.
var attendCache struct {
	sync.Mutex
	at time.Time
	v  bool
}

// AttendedNow reports whether Claude's desktop app is the application in front
// (lsappinfo) and the person did something within AttendIdle (the HID system's
// idle time, ioreg). Both commands come with macOS and read nothing of the
// app's.
func AttendedNow() bool {
	attendCache.Lock()
	defer attendCache.Unlock()
	if time.Since(attendCache.at) < 2*time.Second {
		return attendCache.v
	}
	attendCache.at, attendCache.v = time.Now(), askAttended()
	return attendCache.v
}

func askAttended() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	front, err := exec.CommandContext(ctx, "lsappinfo", "front").Output()
	if err != nil {
		return true
	}
	info, err := exec.CommandContext(ctx, "lsappinfo", "info", "-only", "bundleid", strings.TrimSpace(string(front))).Output()
	if err != nil {
		return true
	}
	if FrontBundleID(string(info)) != BundleID {
		return false
	}
	out, err := exec.CommandContext(ctx, "ioreg", "-c", "IOHIDSystem", "-d", "4", "-r", "-k", "HIDIdleTime").Output()
	if err != nil {
		return true
	}
	idle, ok := HIDIdle(string(out))
	return !ok || idle < AttendIdle
}
