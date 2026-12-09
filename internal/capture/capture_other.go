//go:build !windows

package capture

// newCapturer is a placeholder for non-Windows platforms.
// macOS/Linux support is planned for v1.x.
func newCapturer() (Capturer, error) { return nil, ErrUnsupported }
