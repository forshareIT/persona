//go:build !darwin

package desktop

// AttendedNow: only macOS's front application and idle time are read, so
// elsewhere (Windows, whose index is read: DefaultDirs) a session the app
// shows counts as attended, and only one it does not show can be unread.
func AttendedNow() bool { return true }
