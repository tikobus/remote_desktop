// Package clipboard reads and writes the local text clipboard.
//
// Changes are detected by polling the clipboard sequence number instead of
// listening for WM_CLIPBOARDUPDATE: a listener needs a window and a message
// loop on the same thread, which would drag a Win32 window into the Wails app
// just to notice that the user pressed Ctrl+C.
package clipboard

import "errors"

var (
	// ErrUnsupported means this platform has no clipboard backend.
	ErrUnsupported = errors.New("clipboard: not supported on this platform")
	// ErrEmpty means the clipboard holds no text.
	ErrEmpty = errors.New("clipboard: no text on clipboard")
	// ErrLocked means another process kept the clipboard open. It is transient:
	// callers should retry on the next poll rather than treat it as fatal.
	ErrLocked = errors.New("clipboard: clipboard is locked by another process")
	// ErrTooLarge means the text exceeds MaxTextBytes.
	ErrTooLarge = errors.New("clipboard: text too large")
)

// MaxTextBytes caps the text pushed over the wire. A 1 MiB paste would arrive
// as a single frame and stall the video stream behind it for hundreds of ms.
const MaxTextBytes = 256 << 10

// Clipboard is one platform's text clipboard.
type Clipboard interface {
	// Sequence changes whenever the clipboard contents change. It is cheap and
	// needs no clipboard access, so it is safe to poll.
	Sequence() uint32
	// ReadText returns the clipboard's text, or ErrEmpty when there is none.
	ReadText() (string, error)
	// WriteText replaces the clipboard contents with text.
	WriteText(text string) error
}
