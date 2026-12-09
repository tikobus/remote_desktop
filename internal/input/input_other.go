//go:build !windows

package input

// newInjector is a placeholder for non-Windows platforms (v1.x).
func newInjector() (Injector, error) { return nil, ErrUnsupported }
