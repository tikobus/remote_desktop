//go:build !windows

package clipboard

// New reports ErrUnsupported on platforms without a clipboard backend. The app
// still runs; the UI shows clipboard sync as unavailable.
func New() (Clipboard, error) { return nil, ErrUnsupported }
