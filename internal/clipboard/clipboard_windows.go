//go:build windows

package clipboard

import (
	"fmt"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	cfUnicodeText = 13
	gmemMoveable  = 0x0002
	// openRetries/openRetryDelay handle the common case of another process
	// holding the clipboard open for a few milliseconds.
	openRetries    = 10
	openRetryDelay = 15 * time.Millisecond
)

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procOpenClipboard       = user32.NewProc("OpenClipboard")
	procCloseClipboard      = user32.NewProc("CloseClipboard")
	procEmptyClipboard      = user32.NewProc("EmptyClipboard")
	procGetClipboardData    = user32.NewProc("GetClipboardData")
	procSetClipboardData    = user32.NewProc("SetClipboardData")
	procClipboardSequenceNo = user32.NewProc("GetClipboardSequenceNumber")
	procGlobalAlloc         = kernel32.NewProc("GlobalAlloc")
	procGlobalFree          = kernel32.NewProc("GlobalFree")
	procGlobalLock          = kernel32.NewProc("GlobalLock")
	procGlobalUnlock        = kernel32.NewProc("GlobalUnlock")
	procGlobalSize          = kernel32.NewProc("GlobalSize")
	// RtlMoveMemory copies between raw addresses, so the HGLOBAL returned by
	// GlobalLock can stay a uintptr and never be turned back into a Go pointer.
	procRtlMoveMemory = kernel32.NewProc("RtlMoveMemory")
)

// winClipboard is the user32-backed implementation.
type winClipboard struct{}

// New returns the clipboard backend for this platform.
func New() (Clipboard, error) {
	for _, p := range []*windows.LazyProc{
		procOpenClipboard, procCloseClipboard, procEmptyClipboard,
		procGetClipboardData, procSetClipboardData, procClipboardSequenceNo,
		procGlobalAlloc, procGlobalFree, procGlobalLock, procGlobalUnlock,
		procGlobalSize, procRtlMoveMemory,
	} {
		if err := p.Find(); err != nil {
			return nil, err
		}
	}
	return winClipboard{}, nil
}

// Sequence returns the clipboard sequence number, which Windows bumps on every
// change. Reading it does not open the clipboard, so it never contends.
func (winClipboard) Sequence() uint32 {
	r, _, _ := procClipboardSequenceNo.Call()
	return uint32(r)
}

func (winClipboard) ReadText() (string, error) {
	if err := open(); err != nil {
		return "", err
	}
	defer procCloseClipboard.Call()

	h, _, _ := procGetClipboardData.Call(cfUnicodeText)
	if h == 0 {
		return "", ErrEmpty
	}
	ptr, _, _ := procGlobalLock.Call(h)
	if ptr == 0 {
		return "", fmt.Errorf("clipboard: GlobalLock failed")
	}
	defer procGlobalUnlock.Call(h)

	size, _, _ := procGlobalSize.Call(h)
	if size < 2 {
		return "", ErrEmpty
	}
	if size > 4<<20 {
		return "", ErrTooLarge
	}
	// The HGLOBAL size is authoritative; the string ends at the first NUL
	// because Windows does not promise to size the buffer exactly.
	buf := make([]uint16, size/2)
	procRtlMoveMemory.Call(uintptr(unsafe.Pointer(&buf[0])), ptr, size)
	n := 0
	for n < len(buf) && buf[n] != 0 {
		n++
	}
	if n == 0 {
		return "", ErrEmpty
	}
	return string(utf16.Decode(buf[:n])), nil
}

func (winClipboard) WriteText(text string) error {
	units := utf16.Encode([]rune(text))
	if len(units)*2 > MaxTextBytes {
		return ErrTooLarge
	}

	if err := open(); err != nil {
		return err
	}
	defer procCloseClipboard.Call()

	procEmptyClipboard.Call()

	h, _, _ := procGlobalAlloc.Call(gmemMoveable, uintptr((len(units)+1)*2))
	if h == 0 {
		return fmt.Errorf("clipboard: GlobalAlloc failed")
	}
	ptr, _, _ := procGlobalLock.Call(h)
	if ptr == 0 {
		procGlobalFree.Call(h)
		return fmt.Errorf("clipboard: GlobalLock failed")
	}
	// CF_UNICODETEXT must be NUL terminated, so the payload is one unit longer
	// than the text.
	mem := make([]uint16, len(units)+1)
	copy(mem, units)
	procRtlMoveMemory.Call(ptr, uintptr(unsafe.Pointer(&mem[0])), uintptr(len(mem)*2))
	procGlobalUnlock.Call(h)

	// On success the system takes ownership of h and frees it itself.
	if r, _, _ := procSetClipboardData.Call(cfUnicodeText, h); r == 0 {
		procGlobalFree.Call(h)
		return fmt.Errorf("clipboard: SetClipboardData failed")
	}
	return nil
}

func open() error {
	for i := 0; i < openRetries; i++ {
		if r, _, _ := procOpenClipboard.Call(0); r != 0 {
			return nil
		}
		time.Sleep(openRetryDelay)
	}
	return ErrLocked
}
