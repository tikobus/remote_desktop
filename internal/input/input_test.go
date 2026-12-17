package input

import "testing"

func TestClampRelativeDelta(t *testing.T) {
	for _, tc := range []struct {
		name         string
		dx, dy       int
		wantX, wantY int
	}{
		{"zero", 0, 0, 0, 0},
		{"in range", 12, -34, 12, -34},
		{"at limit", MaxRelativeDelta, -MaxRelativeDelta, MaxRelativeDelta, -MaxRelativeDelta},
		{"over limit", MaxRelativeDelta + 1, -MaxRelativeDelta - 100, MaxRelativeDelta, -MaxRelativeDelta},
		{"large", 999999, 123456, MaxRelativeDelta, MaxRelativeDelta},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x, y := ClampRelativeDelta(tc.dx, tc.dy)
			if x != tc.wantX || y != tc.wantY {
				t.Fatalf("ClampRelativeDelta(%d,%d) = (%d,%d), want (%d,%d)", tc.dx, tc.dy, x, y, tc.wantX, tc.wantY)
			}
		})
	}
}
