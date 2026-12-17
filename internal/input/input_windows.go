//go:build windows

package input

import (
	"fmt"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Windows injection via user32!SendInput / SetCursorPos.
//
// This must run in the interactive user session (not Session 0) so events reach
// the desktop. UIPI blocks injection into windows owned by a higher integrity
// level (elevated apps, UAC secure desktop); those calls fail silently and the
// affected keystrokes are simply lost.

var (
	user32         = windows.NewLazySystemDLL("user32.dll")
	procSendInput  = user32.NewProc("SendInput")
	procSetCursor  = user32.NewProc("SetCursorPos")
	procGetMetrics = user32.NewProc("GetSystemMetrics")
)

const (
	inputMouse    = 0
	inputKeyboard = 1

	mouseMove       = 0x0001
	mouseLeftDown   = 0x0002
	mouseLeftUp     = 0x0004
	mouseRightDown  = 0x0008
	mouseRightUp    = 0x0010
	mouseMiddleDown = 0x0020
	mouseMiddleUp   = 0x0040
	mouseWheel      = 0x0800
	mouseHWheel     = 0x1000

	keyEventExtended = 0x0001
	keyEventUp       = 0x0002

	wheelDelta = 120

	smCXScreen = 0
	smCYScreen = 1
)

// mouseInput mirrors the Win32 INPUT struct with the MOUSEINPUT union member.
// Both structs are exactly 40 bytes so a pointer can be handed to SendInput.
type mouseInput struct {
	Type      uint32
	_         uint32
	Dx        int32
	Dy        int32
	MouseData uint32
	Flags     uint32
	Time      uint32
	_         uint32
	ExtraInfo uintptr
}

// keyInput mirrors INPUT with the KEYBDINPUT union member.
type keyInput struct {
	Type      uint32
	_         uint32
	VK        uint16
	Scan      uint16
	Flags     uint32
	Time      uint32
	_         uint32
	ExtraInfo uintptr
	_         uintptr // union tail padding to sizeof(INPUT)
}

// Compile-time guard: SendInput reads cbSize bytes per element, so the Go struct
// must match sizeof(INPUT) exactly (40 bytes on windows/amd64 and arm64).
var (
	_ [0]struct{} = [unsafe.Sizeof(mouseInput{}) - 40]struct{}{}
	_ [0]struct{} = [unsafe.Sizeof(keyInput{}) - 40]struct{}{}
)

// extendedKeys are the virtual keys that require KEYEVENTF_EXTENDEDKEY,
// otherwise they are interpreted as their numpad twins.
var extendedKeys = map[uint16]bool{
	0x21: true, // page up
	0x22: true, // page down
	0x23: true, // end
	0x24: true, // home
	0x25: true, // left
	0x26: true, // up
	0x27: true, // right
	0x28: true, // down
	0x2C: true, // print screen
	0x2D: true, // insert
	0x2E: true, // delete
	0x5B: true, // left win
	0x5C: true, // right win
	0x5D: true, // context menu
	0x6F: true, // numpad divide
	0x90: true, // num lock
	0xA3: true, // right control
	0xA5: true, // right alt
}

type windowsInjector struct {
	mu      sync.Mutex
	screens []Screen
}

func newInjector() (Injector, error) {
	// Fail early when user32 cannot be resolved at all.
	if err := procSendInput.Find(); err != nil {
		return nil, fmt.Errorf("input: SendInput unavailable: %w", err)
	}
	return &windowsInjector{}, nil
}

// SetScreens updates the monitor geometry used to translate normalized
// coordinates into virtual-desktop pixels.
func (i *windowsInjector) SetScreens(screens []Screen) {
	i.mu.Lock()
	i.screens = screens
	i.mu.Unlock()
}

func (i *windowsInjector) screenFor(monitorID int) Screen {
	i.mu.Lock()
	defer i.mu.Unlock()
	for _, sc := range i.screens {
		if sc.ID == monitorID && sc.Width > 0 && sc.Height > 0 {
			return sc
		}
	}
	// Fall back to the primary display so a stale monitor list still works.
	w, _, _ := procGetMetrics.Call(smCXScreen)
	h, _, _ := procGetMetrics.Call(smCYScreen)
	return Screen{ID: monitorID, Width: int(w), Height: int(h)}
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func (i *windowsInjector) Move(monitorID int, x, y float64) error {
	sc := i.screenFor(monitorID)
	if sc.Width <= 0 || sc.Height <= 0 {
		return ErrUnsupported
	}
	px := sc.X + int(clamp01(x)*float64(sc.Width-1))
	py := sc.Y + int(clamp01(y)*float64(sc.Height-1))
	if r, _, err := procSetCursor.Call(uintptr(px), uintptr(py)); r == 0 {
		return fmt.Errorf("input: SetCursorPos(%d,%d): %w", px, py, err)
	}
	return nil
}

// MoveRelative injects a signed relative mouse movement via
// SendInput(MOUSEEVENTF_MOVE). It deliberately does not reposition the cursor:
// this matches Sunshine's Windows relative-mouse path and avoids injecting a
// large fake delta into programs that track cursor movement.
func (i *windowsInjector) MoveRelative(dx, dy int) error {
	if dx == 0 && dy == 0 {
		return nil
	}
	dx, dy = ClampRelativeDelta(dx, dy)
	return i.sendMouse(int32(dx), int32(dy), 0, mouseMove)
}

func (i *windowsInjector) Button(btn Button, down bool) error {
	var flags uint32
	switch btn {
	case ButtonLeft:
		flags = mouseLeftDown
		if !down {
			flags = mouseLeftUp
		}
	case ButtonRight:
		flags = mouseRightDown
		if !down {
			flags = mouseRightUp
		}
	case ButtonMiddle:
		flags = mouseMiddleDown
		if !down {
			flags = mouseMiddleUp
		}
	default:
		return fmt.Errorf("input: unknown button %d", btn)
	}
	return i.sendMouse(0, 0, 0, flags)
}

// Wheel scrolls by whole notches; positive dy scrolls up (away from the user),
// positive dx scrolls right.
func (i *windowsInjector) Wheel(dx, dy int) error {
	if dy != 0 {
		if err := i.sendMouse(0, 0, uint32(int32(dy*wheelDelta)), mouseWheel); err != nil {
			return err
		}
	}
	if dx != 0 {
		if err := i.sendMouse(0, 0, uint32(int32(dx*wheelDelta)), mouseHWheel); err != nil {
			return err
		}
	}
	return nil
}

// Key injects a virtual-key press. Modifiers are ordinary keys and are sent by
// the viewer as their own events, so mods is only used as a hint here.
func (i *windowsInjector) Key(keyCode uint16, down bool, mods uint32) error {
	in := keyInput{Type: inputKeyboard, VK: keyCode}
	if extendedKeys[keyCode] {
		in.Flags |= keyEventExtended
	}
	if !down {
		in.Flags |= keyEventUp
	}
	r, _, err := procSendInput.Call(1, uintptr(unsafe.Pointer(&in)), unsafe.Sizeof(in))
	if r == 0 {
		return fmt.Errorf("input: SendInput key 0x%02x: %w", keyCode, err)
	}
	return nil
}

func (i *windowsInjector) sendMouse(dx, dy int32, data, flags uint32) error {
	in := mouseInput{Type: inputMouse, Dx: dx, Dy: dy, MouseData: data, Flags: flags}
	r, _, err := procSendInput.Call(1, uintptr(unsafe.Pointer(&in)), unsafe.Sizeof(in))
	if r == 0 {
		return fmt.Errorf("input: SendInput mouse flags 0x%04x: %w", flags, err)
	}
	return nil
}
