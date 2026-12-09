// Package capture provides screen capture behind a platform-neutral interface.
//
// Implementations are selected at build time:
//   - capture_windows.go — Windows (GDI BitBlt, M1; DXGI backend later)
//   - capture_other.go   — macOS/Linux placeholders (v1.x)
package capture

import (
	"errors"
	"image"
)

// ErrUnsupported is returned when the current platform has no capturer yet.
var ErrUnsupported = errors.New("capture: unsupported platform")

// Monitor describes a display.
type Monitor struct {
	ID      int    `json:"id"`
	Name    string `json:"name"`
	X       int    `json:"x"`
	Y       int    `json:"y"`
	Width   int    `json:"width"`
	Height  int    `json:"height"`
	Primary bool   `json:"primary"`
}

// Frame is a captured screen image for one monitor.
//
// Image is owned by the Capturer and reused across calls: consumers must
// finish reading (or copy) it before the next Capture call.
type Frame struct {
	MonitorID   int
	Image       *image.RGBA
	TimestampNS int64
}

// Capturer grabs screen frames from a monitor.
type Capturer interface {
	// Monitors enumerates available displays.
	Monitors() ([]Monitor, error)
	// Capture returns the current frame for monitorID. A negative id means
	// "the primary display". Implementations may block briefly (e.g. waiting
	// for the next DXGI frame).
	Capture(monitorID int) (*Frame, error)
	// Close releases platform resources.
	Close() error
}

// New returns the Capturer for the current platform.
func New() (Capturer, error) { return newCapturer() }
