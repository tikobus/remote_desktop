//go:build windows

package capture

// windowsCapturer is the Windows screen-capture backend.
//
// M1 will implement DXGI Desktop Duplication here:
//   - create D3D11 device + IDXGIOutputDuplication per output
//   - AcquireNextFrame -> copy texture -> staging -> *image.RGBA
//   - fall back to GDI BitBlt on unsupported adapters
//
// For now it compiles and reports ErrUnsupported so the rest of the stack can
// be built and tested before the capture path is wired up.
type windowsCapturer struct{}

func newCapturer() (Capturer, error) { return &windowsCapturer{}, nil }

func (c *windowsCapturer) Monitors() ([]Monitor, error) { return nil, ErrUnsupported }

func (c *windowsCapturer) Capture(monitorID int) (*Frame, error) { return nil, ErrUnsupported }

func (c *windowsCapturer) Close() error { return nil }
