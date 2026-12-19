package claude

import "context"

// ComputerWaitKey is where sendOutside leaves, for session.send's answer,
// that the session took the message while waiting on a dialog only the computer
// can answer.
type ComputerWaitKey struct{}

// WithComputerWait gives a send somewhere to record that the message waits
// behind a dialog on the computer. The returned pointer is the flag the send
// sets; the caller reads it after the send returns.
func WithComputerWait(ctx context.Context) (context.Context, *bool) {
	w := new(bool)
	return context.WithValue(ctx, ComputerWaitKey{}, w), w
}
