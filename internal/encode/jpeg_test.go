package encode

import (
	"bytes"
	"image"
	"image/jpeg"
	"testing"
)

func gradient(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := y*img.Stride + x*4
			img.Pix[i] = uint8(x * 255 / max(w-1, 1))
			img.Pix[i+1] = uint8(y * 255 / max(h-1, 1))
			img.Pix[i+2] = 128
			img.Pix[i+3] = 0xff
		}
	}
	return img
}

func TestJPEGEncodeFullSize(t *testing.T) {
	enc := NewJPEG(80, 1)
	src := gradient(64, 48)

	res, err := enc.Encode(src)
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if res.Width != 64 || res.Height != 48 {
		t.Fatalf("size = %dx%d, want 64x48", res.Width, res.Height)
	}
	if !bytes.HasPrefix(res.Data, []byte{0xFF, 0xD8}) {
		t.Fatalf("output is not a JPEG (prefix % x)", res.Data[:2])
	}
	if _, err := jpeg.Decode(bytes.NewReader(res.Data)); err != nil {
		t.Fatalf("decode: %v", err)
	}
}

func TestJPEGEncodeDownscale(t *testing.T) {
	enc := NewJPEG(80, 0.5)

	res, err := enc.Encode(gradient(64, 48))
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if res.Width != 32 || res.Height != 24 {
		t.Fatalf("size = %dx%d, want 32x24", res.Width, res.Height)
	}

	img, err := jpeg.Decode(bytes.NewReader(res.Data))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if b := img.Bounds(); b.Dx() != 32 || b.Dy() != 24 {
		t.Fatalf("decoded size = %v, want 32x24", b)
	}
}

// Downscale must reuse its buffer and still produce identical output.
func TestJPEGEncodeReusesBuffer(t *testing.T) {
	enc := NewJPEG(70, 0.25)
	src := gradient(40, 40)

	first, err := enc.Encode(src)
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	firstCopy := append([]byte(nil), first.Data...)

	res, err := enc.Encode(src)
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if res.Width != 10 || res.Height != 10 {
		t.Fatalf("size = %dx%d, want 10x10", res.Width, res.Height)
	}
	if !bytes.Equal(firstCopy, res.Data) {
		t.Fatal("repeated encodes of the same frame differ")
	}
}

func TestNewJPEGClamps(t *testing.T) {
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
		e := NewJPEG(tc.quality, tc.scale)
		if e.quality != tc.wantQ || e.scale != tc.wantS {
			t.Errorf("NewJPEG(%d, %v) = (%d, %v), want (%d, %v)",
				tc.quality, tc.scale, e.quality, e.scale, tc.wantQ, tc.wantS)
		}
	}
}

func BenchmarkEncode1080p(b *testing.B) {
	src := gradient(1920, 1080)
	enc := NewJPEG(70, 1)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := enc.Encode(src); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkEncode1080pHalfScale(b *testing.B) {
	src := gradient(1920, 1080)
	enc := NewJPEG(70, 0.5)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := enc.Encode(src); err != nil {
			b.Fatal(err)
		}
	}
}
