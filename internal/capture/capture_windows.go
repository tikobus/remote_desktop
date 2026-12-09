//go:build windows

package capture

// Windows screen capture via GDI.
//
// Why GDI first: DXGI Desktop Duplication (IDXGIFactory1/ID3D11Device) needs a
// sizeable amount of COM plumbing and only fails at runtime on the target
// machine, whereas BitBlt is ~200 lines of pure syscall, works on every
// supported Windows version and is fast enough for a LAN MVP (one full-screen
// copy + one GetDIBits). A DXGI backend can replace this file later without
// touching the rest of the stack, because everything goes through the Capturer
// interface.
//
// Notes:
//   - Only the GDI surface stays alive between frames; the returned image is
//     reused, so callers must consume it before the next Capture call.
//   - The process is per-monitor DPI aware (see build/windows/wails.exe.manifest
//     plus the best-effort SetProcessDpiAwarenessContext below), so monitor
//     rectangles and the virtual screen are in physical pixels.

import (
	"errors"
	"fmt"
	"image"
	"sort"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32 = windows.NewLazySystemDLL("user32.dll")
	gdi32  = windows.NewLazySystemDLL("gdi32.dll")

	procEnumDisplayMonitors    = user32.NewProc("EnumDisplayMonitors")
	procGetMonitorInfoW        = user32.NewProc("GetMonitorInfoW")
	procGetDC                  = user32.NewProc("GetDC")
	procReleaseDC              = user32.NewProc("ReleaseDC")
	procGetSystemMetrics       = user32.NewProc("GetSystemMetrics")
	procSetProcessDpiAwareness = user32.NewProc("SetProcessDpiAwarenessContext")

	procCreateCompatibleDC     = gdi32.NewProc("CreateCompatibleDC")
	procCreateCompatibleBitmap = gdi32.NewProc("CreateCompatibleBitmap")
	procSelectObject           = gdi32.NewProc("SelectObject")
	procDeleteObject           = gdi32.NewProc("DeleteObject")
	procDeleteDC               = gdi32.NewProc("DeleteDC")
	procBitBlt                 = gdi32.NewProc("BitBlt")
	procGetDIBits              = gdi32.NewProc("GetDIBits")
)

const (
	srcCopy    = 0x00CC0020
	captureBLT = 0x40000000

	dibRGBColors = 0 // DIB_RGB_COLORS

	smXVirtualScreen = 76
	smYVirtualScreen = 77

	monitorInfoFPrimary = 0x00000001

	// DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 is (HANDLE)-4.
	dpiAwarenessPerMonitorV2 = ^uintptr(3)

	// monitorRefreshInterval bounds how often the display list is re-read while
	// capturing, so resolution/monitor changes are picked up without paying for
	// EnumDisplayMonitors on every frame.
	monitorRefreshInterval = 2 * time.Second
)

type rect32 struct {
	Left, Top, Right, Bottom int32
}

// monitorInfoEx mirrors MONITORINFOEXW (104 bytes on both 386 and amd64).
type monitorInfoEx struct {
	Size    uint32
	Monitor rect32
	Work    rect32
	Flags   uint32
	Device  [32]uint16
}

// bitmapInfoHeader mirrors BITMAPINFOHEADER (40 bytes).
type bitmapInfoHeader struct {
	Size          uint32
	Width         int32
	Height        int32
	Planes        uint16
	BitCount      uint16
	Compression   uint32
	SizeImage     uint32
	XPelsPerMeter int32
	YPelsPerMeter int32
	ClrUsed       uint32
	ClrImportant  uint32
}

// surface holds the GDI objects and buffers reused for one monitor.
type surface struct {
	monitorID     int
	width, height int
	hdcMem        uintptr
	hbmp          uintptr
	prevObj       uintptr
	bgra          []byte
	img           *image.RGBA
	bi            bitmapInfoHeader
}

type windowsCapturer struct {
	mu        sync.Mutex
	hdcScreen uintptr // DC of the whole virtual screen
	vx, vy    int32   // virtual screen origin
	monitors  []Monitor
	lastEnum  time.Time
	surf      *surface
	closed    bool

	// enumCb is created once: windows.NewCallback leaks the callback stub
	// forever, so re-creating it on every refresh (every 2s while capturing)
	// would exhaust the callback table.
	enumCb  uintptr
	enumBuf []monitorInfoEx
}

func newCapturer() (Capturer, error) {
	// No-op when the manifest already requested per-monitor v2 awareness.
	if err := procSetProcessDpiAwareness.Find(); err == nil {
		_, _, _ = procSetProcessDpiAwareness.Call(dpiAwarenessPerMonitorV2)
	}
	c := &windowsCapturer{}
	c.enumCb = windows.NewCallback(c.collectMonitor)
	if err := c.refreshMonitors(); err != nil {
		return nil, err
	}
	return c, nil
}

func (c *windowsCapturer) Monitors() ([]Monitor, error) {
	if err := c.refreshMonitors(); err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]Monitor, len(c.monitors))
	copy(out, c.monitors)
	return out, nil
}

func (c *windowsCapturer) Capture(monitorID int) (*Frame, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.closed {
		return nil, errors.New("capture: capturer closed")
	}
	if time.Since(c.lastEnum) > monitorRefreshInterval {
		// Cheap enough (~sub-millisecond) and keeps capture working after
		// resolution changes or a monitor is plugged in.
		_ = c.enumerateLocked()
	}
	if err := c.ensureScreenDCLocked(); err != nil {
		return nil, err
	}
	mon, err := c.monitorLocked(monitorID)
	if err != nil {
		return nil, err
	}
	surf, err := c.surfaceLocked(mon)
	if err != nil {
		return nil, err
	}
	if err := c.grabLocked(surf, int32(mon.X)-c.vx, int32(mon.Y)-c.vy); err != nil {
		return nil, err
	}
	return &Frame{
		MonitorID:   mon.ID,
		Image:       surf.img,
		TimestampNS: time.Now().UnixNano(),
	}, nil
}

func (c *windowsCapturer) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	c.freeSurfaceLocked()
	if c.hdcScreen != 0 {
		procReleaseDC.Call(0, c.hdcScreen)
		c.hdcScreen = 0
	}
	return nil
}

func (c *windowsCapturer) refreshMonitors() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.enumerateLocked()
}

// collectMonitor is the EnumDisplayMonitors callback; the capturer mutex is
// held while it runs.
func (c *windowsCapturer) collectMonitor(hMonitor, _, _, _ uintptr) uintptr {
	var mi monitorInfoEx
	mi.Size = uint32(unsafe.Sizeof(mi))
	if r, _, _ := procGetMonitorInfoW.Call(hMonitor, uintptr(unsafe.Pointer(&mi))); r != 0 {
		c.enumBuf = append(c.enumBuf, mi)
	}
	return 1
}

func (c *windowsCapturer) enumerateLocked() error {
	c.enumBuf = c.enumBuf[:0]
	if r, _, err := procEnumDisplayMonitors.Call(0, 0, c.enumCb, 0); r == 0 {
		return fmt.Errorf("capture: EnumDisplayMonitors failed: %w", err)
	}
	c.lastEnum = time.Now()
	if len(c.enumBuf) == 0 {
		return errors.New("capture: no displays found")
	}
	infos := c.enumBuf
	sort.Slice(infos, func(i, j int) bool {
		if infos[i].Monitor.Left != infos[j].Monitor.Left {
			return infos[i].Monitor.Left < infos[j].Monitor.Left
		}
		return infos[i].Monitor.Top < infos[j].Monitor.Top
	})
	mons := make([]Monitor, len(infos))
	for i, mi := range infos {
		mons[i] = Monitor{
			ID:      i,
			Name:    windows.UTF16ToString(mi.Device[:]),
			X:       int(mi.Monitor.Left),
			Y:       int(mi.Monitor.Top),
			Width:   int(mi.Monitor.Right - mi.Monitor.Left),
			Height:  int(mi.Monitor.Bottom - mi.Monitor.Top),
			Primary: mi.Flags&monitorInfoFPrimary != 0,
		}
	}
	c.monitors = mons
	return nil
}

func (c *windowsCapturer) ensureScreenDCLocked() error {
	if c.hdcScreen != 0 {
		return nil
	}
	h, _, err := procGetDC.Call(0)
	if h == 0 {
		return fmt.Errorf("capture: GetDC(NULL) failed: %w", err)
	}
	c.hdcScreen = h
	x, _, _ := procGetSystemMetrics.Call(smXVirtualScreen)
	y, _, _ := procGetSystemMetrics.Call(smYVirtualScreen)
	c.vx, c.vy = int32(x), int32(y)
	return nil
}

// monitorLocked resolves monitorID, where -1 means the primary display.
func (c *windowsCapturer) monitorLocked(monitorID int) (Monitor, error) {
	if len(c.monitors) == 0 {
		return Monitor{}, errors.New("capture: no displays found")
	}
	if monitorID < 0 {
		for _, m := range c.monitors {
			if m.Primary {
				return m, nil
			}
		}
		return c.monitors[0], nil
	}
	for _, m := range c.monitors {
		if m.ID == monitorID {
			return m, nil
		}
	}
	return Monitor{}, fmt.Errorf("capture: unknown monitor %d", monitorID)
}

func (c *windowsCapturer) surfaceLocked(mon Monitor) (*surface, error) {
	if s := c.surf; s != nil && s.monitorID == mon.ID && s.width == mon.Width && s.height == mon.Height {
		return s, nil
	}
	c.freeSurfaceLocked()

	w, h := mon.Width, mon.Height
	if w <= 0 || h <= 0 {
		return nil, fmt.Errorf("capture: monitor %d has invalid size %dx%d", mon.ID, w, h)
	}

	hdcMem, _, err := procCreateCompatibleDC.Call(c.hdcScreen)
	if hdcMem == 0 {
		return nil, fmt.Errorf("capture: CreateCompatibleDC failed: %w", err)
	}
	hbmp, _, err := procCreateCompatibleBitmap.Call(c.hdcScreen, uintptr(w), uintptr(h))
	if hbmp == 0 {
		procDeleteDC.Call(hdcMem)
		return nil, fmt.Errorf("capture: CreateCompatibleBitmap failed: %w", err)
	}
	prev, _, err := procSelectObject.Call(hdcMem, hbmp)
	if prev == 0 {
		procDeleteObject.Call(hbmp)
		procDeleteDC.Call(hdcMem)
		return nil, fmt.Errorf("capture: SelectObject failed: %w", err)
	}

	surf := &surface{
		monitorID: mon.ID,
		width:     w,
		height:    h,
		hdcMem:    hdcMem,
		hbmp:      hbmp,
		prevObj:   prev,
		bgra:      make([]byte, w*h*4),
		img: &image.RGBA{
			Pix:    make([]byte, w*h*4),
			Stride: w * 4,
			Rect:   image.Rect(0, 0, w, h),
		},
		bi: bitmapInfoHeader{
			Size:        uint32(unsafe.Sizeof(bitmapInfoHeader{})),
			Width:       int32(w),
			Height:      int32(-h), // negative = top-down rows
			Planes:      1,
			BitCount:    32,
			Compression: 0, // BI_RGB
		},
	}
	c.surf = surf
	return surf, nil
}

func (c *windowsCapturer) freeSurfaceLocked() {
	s := c.surf
	if s == nil {
		return
	}
	if s.hdcMem != 0 && s.prevObj != 0 {
		procSelectObject.Call(s.hdcMem, s.prevObj) // deselect before deleting
	}
	if s.hbmp != 0 {
		procDeleteObject.Call(s.hbmp)
	}
	if s.hdcMem != 0 {
		procDeleteDC.Call(s.hdcMem)
	}
	c.surf = nil
}

func (c *windowsCapturer) grabLocked(s *surface, srcX, srcY int32) error {
	flags := uintptr(srcCopy | captureBLT)
	r, _, err := procBitBlt.Call(s.hdcMem, 0, 0, uintptr(s.width), uintptr(s.height),
		c.hdcScreen, uintptr(srcX), uintptr(srcY), flags)
	if r == 0 {
		// CAPTUREBLT can be rejected by some remote/virtual display drivers.
		r, _, err = procBitBlt.Call(s.hdcMem, 0, 0, uintptr(s.width), uintptr(s.height),
			c.hdcScreen, uintptr(srcX), uintptr(srcY), uintptr(srcCopy))
		if r == 0 {
			return fmt.Errorf("capture: BitBlt failed: %w", err)
		}
	}

	// GetDIBits must not be called with the bitmap selected into a DC.
	procSelectObject.Call(s.hdcMem, s.prevObj)
	defer procSelectObject.Call(s.hdcMem, s.hbmp)

	r, _, err = procGetDIBits.Call(s.hdcMem, s.hbmp, 0, uintptr(s.height),
		uintptr(unsafe.Pointer(&s.bgra[0])),
		uintptr(unsafe.Pointer(&s.bi)),
		dibRGBColors)
	if r == 0 {
		return fmt.Errorf("capture: GetDIBits failed: %w", err)
	}

	bgraToRGBA(s.bgra, s.img.Pix)
	return nil
}

// bgraToRGBA converts a BGRA DIB into RGBA and forces opaque alpha.
// Working on 32-bit words keeps this at roughly 1-2 ms for 1080p.
func bgraToRGBA(src, dst []byte) {
	n := len(src) / 4
	if n == 0 || len(dst) < n*4 {
		return
	}
	s := unsafe.Slice((*uint32)(unsafe.Pointer(&src[0])), n)
	d := unsafe.Slice((*uint32)(unsafe.Pointer(&dst[0])), n)
	for i, p := range s {
		// p = A<<24 | R<<16 | G<<8 | B  ->  A<<24 | B<<16 | G<<8 | R
		d[i] = 0xff000000 |
			(p&0x000000ff)<<16 |
			(p & 0x0000ff00) |
			(p&0x00ff0000)>>16
	}
}
