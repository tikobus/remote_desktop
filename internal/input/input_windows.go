//go:build windows

package input

// windowsInjector is the Windows input backend.
//
// M4 will implement injection via user32.SendInput using INPUT structures
// (MOUSEEVENTF_* / KEYEVENTF_*). Must run in the interactive user session
// (not Session 0) so events reach the desktop.
type windowsInjector struct{}

func newInjector() (Injector, error) { return &windowsInjector{}, nil }

func (i *windowsInjector) Move(monitorID int, x, y float64) error { return ErrUnsupported }

func (i *windowsInjector) Button(btn Button, down bool) error { return ErrUnsupported }

func (i *windowsInjector) Wheel(dx, dy int) error { return ErrUnsupported }

func (i *windowsInjector) Key(keyCode uint16, down bool, mods uint32) error { return ErrUnsupported }
