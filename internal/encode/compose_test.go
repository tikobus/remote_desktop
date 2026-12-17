package encode

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"testing"
)

func encodeTestJPEG(t *testing.T, img image.Image, quality int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		t.Fatalf("encode JPEG: %v", err)
	}
	return buf.Bytes()
}

func solidImage(w, h int, c color.RGBA) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	fillSolidRect(img, 0, 0, w, h, c)
	return img
}

func TestNewCompositorClampsQuality(t *testing.T) {
	for _, tc := range []struct {
		in, want int
	}{{0, 70}, {-10, 70}, {120, 70}, {1, 1}, {55, 55}, {100, 100}} {
		if got := NewCompositor(tc.in).quality; got != tc.want {
			t.Errorf("NewCompositor(%d).quality = %d, want %d", tc.in, got, tc.want)
		}
	}
}

func TestCompositorRequiresBase(t *testing.T) {
	c := NewCompositor(70)
	if c.HasBase() {
		t.Fatal("new compositor should have no base")
	}
	if w, h := c.Size(); w != 0 || h != 0 {
		t.Fatalf("Size = %dx%d, want 0x0", w, h)
	}
	tile := encodeTestJPEG(t, solidImage(16, 16, color.RGBA{R: 255, A: 255}), 80)
	_, err := c.ApplyTiles(64, 64, []TilePatch{{Rect: Rect{0, 0, 16, 16}, Data: tile}})
	if !errors.Is(err, ErrNoCanvas) {
		t.Fatalf("ApplyTiles without base: %v, want ErrNoCanvas", err)
	}
}

func TestCompositorSetBaseAndApplyTiles(t *testing.T) {
	baseImg := solidImage(128, 128, color.RGBA{R: 20, G: 100, B: 200, A: 255})
	base := encodeTestJPEG(t, baseImg, 95)

	c := NewCompositor(90)
	c.SetBase(base)
	if !c.HasBase() {
		t.Fatal("HasBase should be true after SetBase")
	}
	// Base decoding is lazy.
	if w, h := c.Size(); w != 0 || h != 0 {
		t.Fatalf("Size before any tile = %dx%d, want 0x0", w, h)
	}

	red := encodeTestJPEG(t, solidImage(32, 32, color.RGBA{R: 250, G: 10, B: 10, A: 255}), 95)
	out, err := c.ApplyTiles(128, 128, []TilePatch{{Rect: Rect{32, 32, 32, 32}, Data: red}})
	if err != nil {
		t.Fatalf("ApplyTiles red: %v", err)
	}
	if w, h := c.Size(); w != 128 || h != 128 {
		t.Fatalf("Size = %dx%d, want 128x128", w, h)
	}
	got := decodeJPEG(t, out)
	if b := got.Bounds(); b.Dx() != 128 || b.Dy() != 128 {
		t.Fatalf("output bounds = %v", b)
	}
	r, g, bl, _ := got.At(40, 40).RGBA()
	if r>>8 < 190 || g>>8 > 70 || bl>>8 > 70 {
		t.Fatalf("patched pixel = (%d,%d,%d), want red-ish", r>>8, g>>8, bl>>8)
	}
	r, g, bl, _ = got.At(10, 10).RGBA()
	if absDiff(int(r>>8), 20) > 25 || absDiff(int(g>>8), 100) > 25 || absDiff(int(bl>>8), 200) > 25 {
		t.Fatalf("base pixel = (%d,%d,%d), want near (20,100,200)", r>>8, g>>8, bl>>8)
	}

	// A second patch must layer on top of the first (canvas state persists).
	blue := encodeTestJPEG(t, solidImage(32, 32, color.RGBA{R: 10, G: 10, B: 250, A: 255}), 95)
	out2, err := c.ApplyTiles(128, 128, []TilePatch{{Rect: Rect{96, 96, 32, 32}, Data: blue}})
	if err != nil {
		t.Fatalf("ApplyTiles blue: %v", err)
	}
	got2 := decodeJPEG(t, out2)
	r, g, bl, _ = got2.At(110, 110).RGBA()
	if bl>>8 < 190 || r>>8 > 70 || g>>8 > 70 {
		t.Fatalf("second patched pixel = (%d,%d,%d), want blue-ish", r>>8, g>>8, bl>>8)
	}
	r, g, bl, _ = got2.At(40, 40).RGBA()
	if r>>8 < 190 || g>>8 > 70 || bl>>8 > 70 {
		t.Fatalf("first patch lost after second ApplyTiles: (%d,%d,%d)", r>>8, g>>8, bl>>8)
	}
}

func TestCompositorApplyFull(t *testing.T) {
	base := encodeTestJPEG(t, solidImage(64, 48, color.RGBA{R: 30, G: 180, B: 90, A: 255}), 90)
	c := NewCompositor(80)
	out, err := c.ApplyFull(base)
	if err != nil {
		t.Fatalf("ApplyFull: %v", err)
	}
	if !bytes.Equal(out, base) {
		t.Fatal("ApplyFull should forward the original JPEG unchanged")
	}
	if w, h := c.Size(); w != 64 || h != 48 {
		t.Fatalf("Size = %dx%d, want 64x48", w, h)
	}
	if !c.HasBase() {
		t.Fatal("HasBase should be true after ApplyFull")
	}

	// Tiles can be applied directly on the decoded canvas.
	patch := encodeTestJPEG(t, solidImage(16, 16, color.RGBA{R: 250, G: 0, B: 0, A: 255}), 95)
	out, err = c.ApplyTiles(64, 48, []TilePatch{{Rect: Rect{0, 0, 16, 16}, Data: patch}})
	if err != nil {
		t.Fatalf("ApplyTiles after ApplyFull: %v", err)
	}
	img := decodeJPEG(t, out)
	r, g, _, _ := img.At(4, 4).RGBA()
	if r>>8 < 190 || g>>8 > 70 {
		t.Fatalf("patched pixel = (%d,%d), want red-ish", r>>8, g>>8)
	}

	// Invalid full frame clears the compositor.
	if _, err := c.ApplyFull([]byte("not a jpeg")); err == nil {
		t.Fatal("ApplyFull accepted corrupt JPEG")
	}
	if c.HasBase() {
		t.Fatal("compositor should be reset after corrupt full frame")
	}
}

func TestCompositorErrorsResetState(t *testing.T) {
	tile16 := encodeTestJPEG(t, solidImage(16, 16, color.RGBA{R: 255, A: 255}), 80)

	t.Run("empty patches", func(t *testing.T) {
		c := NewCompositor(70)
		if _, err := c.ApplyTiles(64, 64, nil); err == nil {
			t.Fatal("expected error for empty patch list")
		}
	})

	t.Run("invalid frame size", func(t *testing.T) {
		c := NewCompositor(70)
		if _, err := c.ApplyTiles(0, 64, []TilePatch{{Rect: Rect{0, 0, 16, 16}, Data: tile16}}); !errors.Is(err, ErrCanvasSize) {
			t.Fatalf("err = %v, want ErrCanvasSize", err)
		}
	})

	t.Run("tile out of bounds", func(t *testing.T) {
		c := NewCompositor(70)
		c.SetBase(encodeTestJPEG(t, solidImage(64, 64, color.RGBA{A: 255}), 80))
		for _, r := range []Rect{
			{X: -1, Y: 0, Width: 16, Height: 16},
			{X: 0, Y: -1, Width: 16, Height: 16},
			{X: 50, Y: 0, Width: 16, Height: 16},
			{X: 0, Y: 50, Width: 16, Height: 16},
			{X: 0, Y: 0, Width: 0, Height: 16},
			{X: 0, Y: 0, Width: 16, Height: 0},
		} {
			_, err := c.ApplyTiles(64, 64, []TilePatch{{Rect: r, Data: tile16}})
			if !errors.Is(err, ErrTileOutOfBounds) {
				t.Fatalf("rect %+v: err = %v, want ErrTileOutOfBounds", r, err)
			}
		}
	})

	t.Run("base size mismatch", func(t *testing.T) {
		c := NewCompositor(70)
		c.SetBase(encodeTestJPEG(t, solidImage(32, 32, color.RGBA{A: 255}), 80))
		_, err := c.ApplyTiles(64, 64, []TilePatch{{Rect: Rect{0, 0, 16, 16}, Data: tile16}})
		if !errors.Is(err, ErrCanvasSize) {
			t.Fatalf("err = %v, want ErrCanvasSize", err)
		}
		if c.HasBase() {
			t.Fatal("mismatched base should reset the compositor")
		}
	})

	t.Run("canvas size mismatch resets canvas", func(t *testing.T) {
		c := NewCompositor(70)
		c.SetBase(encodeTestJPEG(t, solidImage(64, 64, color.RGBA{A: 255}), 80))
		if _, err := c.ApplyTiles(64, 64, []TilePatch{{Rect: Rect{0, 0, 16, 16}, Data: tile16}}); err != nil {
			t.Fatalf("prime canvas: %v", err)
		}
		_, err := c.ApplyTiles(128, 128, []TilePatch{{Rect: Rect{0, 0, 16, 16}, Data: tile16}})
		if !errors.Is(err, ErrCanvasSize) {
			t.Fatalf("err = %v, want ErrCanvasSize", err)
		}
		if c.HasBase() {
			t.Fatal("mismatched canvas should reset the compositor")
		}
		if w, h := c.Size(); w != 0 || h != 0 {
			t.Fatalf("Size after reset = %dx%d", w, h)
		}
	})

	t.Run("corrupt tile resets canvas", func(t *testing.T) {
		c := NewCompositor(70)
		c.SetBase(encodeTestJPEG(t, solidImage(64, 64, color.RGBA{A: 255}), 80))
		// Prime the canvas with one good patch first.
		if _, err := c.ApplyTiles(64, 64, []TilePatch{{Rect: Rect{0, 0, 16, 16}, Data: tile16}}); err != nil {
			t.Fatalf("prime canvas: %v", err)
		}
		if _, err := c.ApplyTiles(64, 64, []TilePatch{{Rect: Rect{16, 0, 16, 16}, Data: []byte("garbage")}}); err == nil {
			t.Fatal("expected error for corrupt tile JPEG")
		}
		if c.HasBase() {
			t.Fatal("compositor should be reset after corrupt tile")
		}
		if w, h := c.Size(); w != 0 || h != 0 {
			t.Fatalf("Size after reset = %dx%d", w, h)
		}
	})

	t.Run("tile dimension mismatch resets canvas", func(t *testing.T) {
		c := NewCompositor(70)
		c.SetBase(encodeTestJPEG(t, solidImage(64, 64, color.RGBA{A: 255}), 80))
		_, err := c.ApplyTiles(64, 64, []TilePatch{{Rect: Rect{0, 0, 32, 32}, Data: tile16}})
		if err == nil {
			t.Fatal("expected error when tile JPEG size does not match rect")
		}
		if c.HasBase() {
			t.Fatal("compositor should be reset after tile size mismatch")
		}
	})

	t.Run("reset", func(t *testing.T) {
		c := NewCompositor(70)
		c.SetBase(encodeTestJPEG(t, solidImage(64, 64, color.RGBA{A: 255}), 80))
		if _, err := c.ApplyTiles(64, 64, []TilePatch{{Rect: Rect{0, 0, 16, 16}, Data: tile16}}); err != nil {
			t.Fatalf("ApplyTiles: %v", err)
		}
		c.Reset()
		if c.HasBase() {
			t.Fatal("HasBase after Reset")
		}
		if w, h := c.Size(); w != 0 || h != 0 {
			t.Fatalf("Size after Reset = %dx%d", w, h)
		}
		if _, err := c.ApplyTiles(64, 64, []TilePatch{{Rect: Rect{0, 0, 16, 16}, Data: tile16}}); !errors.Is(err, ErrNoCanvas) {
			t.Fatalf("ApplyTiles after Reset: %v, want ErrNoCanvas", err)
		}
	})
}
