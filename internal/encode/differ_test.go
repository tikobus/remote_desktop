package encode

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"testing"
)

// fillSolidRect paints a rectangle of an RGBA image, respecting a non-zero
// bounds origin (sub-images).
func fillSolidRect(img *image.RGBA, x0, y0, x1, y1 int, c color.RGBA) {
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			i := img.PixOffset(x, y)
			img.Pix[i] = c.R
			img.Pix[i+1] = c.G
			img.Pix[i+2] = c.B
			img.Pix[i+3] = c.A
		}
	}
}

func decodeJPEG(t *testing.T, data []byte) image.Image {
	t.Helper()
	img, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("decode JPEG: %v", err)
	}
	return img
}

func TestNewDifferClamps(t *testing.T) {
	for _, tc := range []struct {
		quality int
		scale   float64
		wantQ   int
		wantS   float64
	}{
		{0, 0, 65, 1},
		{120, 2, 65, 1},
		{40, 0.5, 40, 0.5},
		{-5, -1, 65, 1},
	} {
		d := NewDiffer(tc.quality, tc.scale)
		if d.Quality() != tc.wantQ || d.scale != tc.wantS {
			t.Errorf("NewDiffer(%d, %v) = (%d, %v), want (%d, %v)",
				tc.quality, tc.scale, d.Quality(), d.scale, tc.wantQ, tc.wantS)
		}
	}

	d := NewDiffer(50, 1)
	d.SetQuality(-1)
	if d.Quality() != 1 {
		t.Fatalf("SetQuality(-1) = %d, want 1", d.Quality())
	}
	d.SetQuality(101)
	if d.Quality() != 100 {
		t.Fatalf("SetQuality(101) = %d, want 100", d.Quality())
	}
	d.SetQuality(55)
	if d.Quality() != 55 {
		t.Fatalf("SetQuality(55) = %d, want 55", d.Quality())
	}
}

func TestDifferFirstFrameAndUnchanged(t *testing.T) {
	d := NewDiffer(80, 1)
	src := gradient(160, 96)

	enc, changed, err := d.Encode(src, false)
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if !changed || !enc.Full {
		t.Fatalf("first frame = changed %v full %v, want true/true", changed, enc.Full)
	}
	if enc.Width != 160 || enc.Height != 96 {
		t.Fatalf("size = %dx%d, want 160x96", enc.Width, enc.Height)
	}
	if enc.WireBytes() != len(enc.Data) {
		t.Fatalf("WireBytes = %d, want %d", enc.WireBytes(), len(enc.Data))
	}
	if !bytes.HasPrefix(enc.Data, []byte{0xFF, 0xD8}) {
		t.Fatalf("output is not a JPEG")
	}
	img := decodeJPEG(t, enc.Data)
	if b := img.Bounds(); b.Dx() != 160 || b.Dy() != 96 {
		t.Fatalf("decoded size = %v", b)
	}

	enc2, changed2, err := d.Encode(src, false)
	if err != nil {
		t.Fatalf("Encode unchanged: %v", err)
	}
	if changed2 || len(enc2.Data) != 0 || len(enc2.Tiles) != 0 {
		t.Fatalf("unchanged encode = changed %v data %d", changed2, len(enc2.Data))
	}
}

func TestDifferTilePatchRoundTrip(t *testing.T) {
	d := NewDiffer(80, 1)
	src := gradient(256, 192)

	first, changed, err := d.Encode(src, false)
	if err != nil || !changed || !first.Full {
		t.Fatalf("first encode: %v changed=%v full=%v", err, changed, first.Full)
	}
	baseJPEG := append([]byte(nil), first.Data...)

	// Change an 12x12 patch inside tile (1,1), leaving every other tile intact.
	fillSolidRect(src, 70, 70, 82, 82, color.RGBA{R: 250, G: 10, B: 10, A: 255})

	patch, changed, err := d.Encode(src, false)
	if err != nil || !changed {
		t.Fatalf("patch encode: %v changed=%v", err, changed)
	}
	if patch.Full {
		t.Fatal("small change produced a full frame, want tiles")
	}
	if patch.Width != 256 || patch.Height != 192 {
		t.Fatalf("patch size = %dx%d", patch.Width, patch.Height)
	}
	if len(patch.Tiles) != 1 || patch.Tiles[0].Rect != (Rect{X: 64, Y: 64, Width: 64, Height: 64}) {
		t.Fatalf("tiles = %+v, want one 64x64 tile at (64,64)", patch.Tiles)
	}
	sp := patch.Tiles[0]
	if sp.Offset != 0 || sp.Length <= 0 || sp.Offset+sp.Length > len(patch.Data) {
		t.Fatalf("span = %+v data len %d", sp, len(patch.Data))
	}
	tileJPEG := patch.Data[sp.Offset : sp.Offset+sp.Length]
	if !bytes.HasPrefix(tileJPEG, []byte{0xFF, 0xD8}) {
		t.Fatal("tile is not a JPEG")
	}
	timg := decodeJPEG(t, tileJPEG)
	if b := timg.Bounds(); b.Dx() != 64 || b.Dy() != 64 {
		t.Fatalf("tile decoded size = %v, want 64x64", b)
	}
	if patch.WireBytes() >= len(baseJPEG) {
		t.Fatalf("tile bytes = %d, want fewer than full frame %d", patch.WireBytes(), len(baseJPEG))
	}

	// The viewer must be able to rebuild the frame from base + tiles.
	comp := NewCompositor(90)
	comp.SetBase(baseJPEG)
	patches := []TilePatch{{
		Rect: sp.Rect,
		Data: append([]byte(nil), tileJPEG...),
	}}
	out, err := comp.ApplyTiles(patch.Width, patch.Height, patches)
	if err != nil {
		t.Fatalf("ApplyTiles: %v", err)
	}
	rebuilt := decodeJPEG(t, out)
	if b := rebuilt.Bounds(); b.Dx() != 256 || b.Dy() != 192 {
		t.Fatalf("rebuilt size = %v", b)
	}
	r, g, b, _ := rebuilt.At(75, 75).RGBA()
	if r>>8 < 190 || g>>8 > 70 || b>>8 > 70 {
		t.Fatalf("changed pixel = (%d,%d,%d), want red-ish", r>>8, g>>8, b>>8)
	}
	r2, g2, b2, _ := rebuilt.At(20, 20).RGBA()
	if absDiff(int(r2>>8), 20) > 28 || absDiff(int(g2>>8), 20) > 28 || absDiff(int(b2>>8), 128) > 28 {
		t.Fatalf("unchanged pixel = (%d,%d,%d), want near (20,20,128)", r2>>8, g2>>8, b2>>8)
	}

	// EncodeCurrentFull reuses the latest frame and produces a valid full JPEG.
	full, err := d.EncodeCurrentFull()
	if err != nil {
		t.Fatalf("EncodeCurrentFull: %v", err)
	}
	if !full.Full || full.Width != 256 || full.Height != 192 {
		t.Fatalf("current full = %+v", full)
	}
	curImg := decodeJPEG(t, full.Data)
	r3, g3, _, _ := curImg.At(75, 75).RGBA()
	if r3>>8 < 190 || g3>>8 > 70 {
		t.Fatalf("current full changed pixel = (%d,%d), want red-ish", r3>>8, g3>>8)
	}

	// The extra full encode must not disturb the next diff decision.
	if _, changed, err = d.Encode(src, false); err != nil || changed {
		t.Fatalf("encode after EncodeCurrentFull: err=%v changed=%v", err, changed)
	}
}

func TestDifferFallsBackToFullOnLargeChange(t *testing.T) {
	d := NewDiffer(70, 1)
	src := gradient(256, 192)
	if _, _, err := d.Encode(src, false); err != nil {
		t.Fatalf("first encode: %v", err)
	}
	fillSolidRect(src, 0, 0, 256, 192, color.RGBA{R: 10, G: 200, B: 30, A: 255})
	enc, changed, err := d.Encode(src, false)
	if err != nil || !changed {
		t.Fatalf("encode: err=%v changed=%v", err, changed)
	}
	if !enc.Full || len(enc.Tiles) != 0 {
		t.Fatalf("large change should be a full frame: full=%v tiles=%d", enc.Full, len(enc.Tiles))
	}
	decodeJPEG(t, enc.Data)
}

func TestDifferForceFullWhenUnchanged(t *testing.T) {
	d := NewDiffer(70, 1)
	src := gradient(128, 96)
	if _, _, err := d.Encode(src, false); err != nil {
		t.Fatalf("first encode: %v", err)
	}
	if _, changed, err := d.Encode(src, false); err != nil || changed {
		t.Fatalf("unchanged encode: err=%v changed=%v", err, changed)
	}
	forced, changed, err := d.Encode(src, true)
	if err != nil || !changed || !forced.Full {
		t.Fatalf("force full: err=%v changed=%v full=%v", err, changed, forced.Full)
	}
	decodeJPEG(t, forced.Data)
}

func TestDifferResetForcesFull(t *testing.T) {
	d := NewDiffer(70, 1)
	src := gradient(160, 128)
	if _, _, err := d.Encode(src, false); err != nil {
		t.Fatalf("first encode: %v", err)
	}
	fillSolidRect(src, 8, 8, 16, 16, color.RGBA{R: 240, G: 0, B: 0, A: 255})
	if enc, changed, err := d.Encode(src, false); err != nil || !changed || enc.Full {
		t.Fatalf("small change: err=%v changed=%v full=%v", err, changed, enc.Full)
	}
	d.Reset()
	enc, changed, err := d.Encode(src, false)
	if err != nil || !changed || !enc.Full {
		t.Fatalf("after Reset: err=%v changed=%v full=%v", err, changed, enc.Full)
	}
	decodeJPEG(t, enc.Data)
}

func TestDifferDownscaleAndSubImage(t *testing.T) {
	// A sub-image with a non-zero origin must be downscaled from the right
	// pixel offset, and changes must map back into the scaled tile grid.
	full := gradient(300, 300)
	sub := image.NewRGBA(image.Rect(5, 7, 261, 263)) // 256x256
	for y := 0; y < 256; y++ {
		copy(
			sub.Pix[sub.PixOffset(5, 7+y):sub.PixOffset(5, 7+y)+256*4],
			full.Pix[full.PixOffset(0, y):full.PixOffset(0, y)+256*4],
		)
	}

	d := NewDiffer(80, 0.5)
	enc, changed, err := d.Encode(sub, false)
	if err != nil || !changed || !enc.Full {
		t.Fatalf("first downscaled encode: err=%v changed=%v full=%v", err, changed, enc.Full)
	}
	if enc.Width != 128 || enc.Height != 128 {
		t.Fatalf("downscaled size = %dx%d, want 128x128", enc.Width, enc.Height)
	}
	img := decodeJPEG(t, enc.Data)
	if b := img.Bounds(); b.Dx() != 128 || b.Dy() != 128 {
		t.Fatalf("decoded size = %v, want 128x128", b)
	}
	if _, changed, err := d.Encode(sub, false); err != nil || changed {
		t.Fatalf("identical downscaled frame: err=%v changed=%v", err, changed)
	}

	fillSolidRect(sub, 20, 20, 60, 60, color.RGBA{R: 250, G: 20, B: 20, A: 255})
	patch, changed, err := d.Encode(sub, false)
	if err != nil || !changed {
		t.Fatalf("downscaled patch: err=%v changed=%v", err, changed)
	}
	if patch.Full {
		t.Fatal("small changed area should stay tiled after downscale")
	}
	for _, sp := range patch.Tiles {
		r := sp.Rect
		if r.X < 0 || r.Y < 0 || r.Width <= 0 || r.Height <= 0 || r.X+r.Width > 128 || r.Y+r.Height > 128 {
			t.Fatalf("tile rect out of scaled bounds: %+v", r)
		}
	}
}

func TestDifferMergesAdjacentTiles(t *testing.T) {
	t.Run("horizontal", func(t *testing.T) {
		d := NewDiffer(80, 1)
		src := gradient(256, 128) // 4x2 tiles
		if _, _, err := d.Encode(src, false); err != nil {
			t.Fatalf("first encode: %v", err)
		}
		fillSolidRect(src, 60, 10, 120, 20, color.RGBA{R: 255, G: 255, B: 0, A: 255})
		enc, changed, err := d.Encode(src, false)
		if err != nil || !changed || enc.Full {
			t.Fatalf("encode: err=%v changed=%v full=%v", err, changed, enc.Full)
		}
		if len(enc.Tiles) != 1 || enc.Tiles[0].Rect != (Rect{X: 0, Y: 0, Width: 128, Height: 64}) {
			t.Fatalf("tiles = %+v, want one merged 128x64 tile", enc.Tiles)
		}
	})

	t.Run("vertical", func(t *testing.T) {
		d := NewDiffer(80, 1)
		src := gradient(256, 128)
		if _, _, err := d.Encode(src, false); err != nil {
			t.Fatalf("first encode: %v", err)
		}
		fillSolidRect(src, 10, 60, 20, 70, color.RGBA{R: 255, G: 0, B: 255, A: 255})
		enc, changed, err := d.Encode(src, false)
		if err != nil || !changed || enc.Full {
			t.Fatalf("encode: err=%v changed=%v full=%v", err, changed, enc.Full)
		}
		if len(enc.Tiles) != 1 || enc.Tiles[0].Rect != (Rect{X: 0, Y: 0, Width: 64, Height: 128}) {
			t.Fatalf("tiles = %+v, want one merged 64x128 tile", enc.Tiles)
		}
	})
}

func TestEncodeCurrentFullBeforeFirstFrame(t *testing.T) {
	d := NewDiffer(70, 1)
	if _, err := d.EncodeCurrentFull(); err == nil {
		t.Fatal("expected error before any frame was encoded")
	}
}

func TestDifferInvalidInput(t *testing.T) {
	d := NewDiffer(70, 1)
	if _, changed, err := d.Encode(nil, false); err == nil || changed {
		t.Fatalf("Encode(nil) = changed %v err %v, want error", changed, err)
	}
	if _, changed, err := d.Encode(image.NewRGBA(image.Rect(0, 0, 0, 0)), false); err == nil || changed {
		t.Fatalf("Encode(empty) = changed %v err %v, want error", changed, err)
	}
}

func absDiff(a, b int) int {
	if a < b {
		return b - a
	}
	return a - b
}

func BenchmarkDifferEncode1080p(b *testing.B) {
	src := gradient(1920, 1080)
	// Paint mostly-uniform regions so a full JPEG is representative rather than
	// a pathological per-pixel gradient.
	for y := 0; y < 1080; y++ {
		for x := 0; x < 1920; x++ {
			i := y*src.Stride + x*4
			src.Pix[i] = uint8((x / 16) % 256)
			src.Pix[i+1] = uint8((y / 16) % 256)
			src.Pix[i+2] = 128
			src.Pix[i+3] = 0xff
		}
	}

	b.Run("Full", func(b *testing.B) {
		d := NewDiffer(65, 1)
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			d.Reset()
			if _, _, err := d.Encode(src, false); err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("Static", func(b *testing.B) {
		d := NewDiffer(65, 1)
		if _, _, err := d.Encode(src, false); err != nil {
			b.Fatal(err)
		}
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if _, changed, err := d.Encode(src, false); err != nil {
				b.Fatal(err)
			} else if changed {
				b.Fatal("static frame reported changed")
			}
		}
	})

	b.Run("SmallPatch", func(b *testing.B) {
		// Establish a known pixel value before the baseline encode: benchmark
		// invocations reuse src, and a leftover toggle value would make the
		// first edit a no-op.
		idx := 100*src.Stride + 100*4
		src.Pix[idx] = 10
		src.Pix[idx+1] = 20
		d := NewDiffer(65, 1)
		if _, _, err := d.Encode(src, false); err != nil {
			b.Fatal(err)
		}
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if i%2 == 0 {
				src.Pix[idx] = 200
				src.Pix[idx+1] = 100
			} else {
				src.Pix[idx] = 10
				src.Pix[idx+1] = 20
			}
			if _, changed, err := d.Encode(src, false); err != nil {
				b.Fatal(err)
			} else if !changed {
				b.Fatal("small patch reported unchanged")
			}
		}
	})
}
