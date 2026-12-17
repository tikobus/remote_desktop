// Package input injects mouse/keyboard events on the controlled machine behind
// a platform-neutral interface.
//
// Coordinate convention: normalized [0,1] relative to the target monitor.
package input

import "errors"

// ErrUnsupported is returned when the current platform has no injector yet.
var ErrUnsupported = errors.New("input: unsupported platform")

// Button identifies a mouse button.
type Button uint8

const (
	ButtonLeft Button = iota
	ButtonRight
	ButtonMiddle
)

// Modifier bit flags.
const (
	ModShift uint32 = 1 << iota
	ModControl
	ModAlt
	ModMeta
)

// Screen is a monitor in virtual-desktop pixel coordinates.
type Screen struct {
	ID     int
	X      int
	Y      int
	Width  int
	Height int
}

// ScreenAware is implemented by injectors that must map normalized coordinates
// onto the virtual desktop. Without geometry they can only approximate by using
// the primary display.
type ScreenAware interface {
	SetScreens(screens []Screen)
}

// MaxRelativeDelta bounds one relative mouse injection per axis, protecting
// the host from malformed or hostile events that would jump the camera.
const MaxRelativeDelta = 4096

// ClampRelativeDelta limits a relative mouse delta to ±MaxRelativeDelta per
// axis. It is pure so the bounds logic can be tested on any platform even
// though the only injector implementation is Windows-only.
func ClampRelativeDelta(dx, dy int) (int, int) {
	return clampDelta(dx), clampDelta(dy)
}

func clampDelta(v int) int {
	if v > MaxRelativeDelta {
		return MaxRelativeDelta
	}
	if v < -MaxRelativeDelta {
		return -MaxRelativeDelta
	}
	return v
}

// Injector applies remote input events to the local machine.
type Injector interface {
	// Move moves the cursor to normalized (x,y) on monitorID.
	Move(monitorID int, x, y float64) error
	// MoveRelative injects a signed relative mouse movement (positive X right,
	// positive Y down). It is used by mouse-look / camera rotation mode.
	MoveRelative(dx, dy int) error
	// Button presses or releases a mouse button.
	Button(btn Button, down bool) error
	// Wheel scrolls by dx, dy.
	Wheel(dx, dy int) error
	// Key presses or releases a key identified by keyCode with modifiers.
	Key(keyCode uint16, down bool, mods uint32) error
}

// New returns the Injector for the current platform.
func New() (Injector, error) { return newInjector() }
