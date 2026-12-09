// Package encode turns captured frames into network-ready payloads.
//
// v1 ships a JPEG encoder (fast, universally decodable, no dependencies) with
// an optional box-filter downscale so a 4K display can be sent at 1080p
// without spending CPU on a high quality resampler. Hardware H.264 encoding is
// planned for a later milestone; the Encoder-shaped API keeps that swap local.
package encode

import (
	"bytes"
	"image"
	"image/jpeg"
)

// Result is one encoded frame. Data is only valid until the next Encode call.
type Result struct {
	Data   []byte
	Width  int
	Height int
}

// JPEG encodes RGBA frames as JPEG, optionally downscaling by Scale.
// A JPEG value is not safe for concurrent use.
type JPEG struct {
	quality int
	scale   float64

	buf bytes.Buffer
	dst *image.RGBA
	xs  []int
	ys  []int
}

// NewJPEG returns an encoder with quality (1-100) and scale (0 < scale <= 1).
// Out-of-range values are clamped rather than rejected.
func NewJPEG(quality int, scale float64) *JPEG {
	if quality <= 0 || quality > 100 {
		quality = 65
	}
	if scale <= 0 {
		scale = 1
	}
	if scale > 1 {
		scale = 1
	}
	return &JPEG{quality: quality, scale: scale}
}

// Encode encodes src, which is only read and never modified.
func (e *JPEG) Encode(src *image.RGBA) (Result, error) {
	img := image.Image(src)
	if e.scale < 0.999 {
		img = e.downscale(src)
	}
	e.buf.Reset()
	if err := jpeg.Encode(&e.buf, img, &jpeg.Options{Quality: e.quality}); err != nil {
		return Result{}, err
	}
	b := img.Bounds()
	return Result{Data: e.buf.Bytes(), Width: b.Dx(), Height: b.Dy()}, nil
}

// downscale performs a box filter (average over the source pixels that map to
// each destination pixel). It allocates only when the target size changes.
func (e *JPEG) downscale(src *image.RGBA) *image.RGBA {
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	if sw == 0 || sh == 0 {
		return src
	}
	dw := int(float64(sw)*e.scale + 0.5)
	dh := int(float64(sh)*e.scale + 0.5)
	if dw < 1 {
		dw = 1
	}
	if dh < 1 {
		dh = 1
	}
	if dw == sw && dh == sh {
		return src
	}

	if e.dst == nil || e.dst.Rect.Dx() != dw || e.dst.Rect.Dy() != dh {
		e.dst = image.NewRGBA(image.Rect(0, 0, dw, dh))
		e.xs = make([]int, dw+1)
		e.ys = make([]int, dh+1)
		for i := 0; i <= dw; i++ {
			e.xs[i] = i * sw / dw
		}
		for j := 0; j <= dh; j++ {
			e.ys[j] = j * sh / dh
		}
	}

	dst := e.dst
	srcOffY := sb.Min.Y * src.Stride
	for dy := 0; dy < dh; dy++ {
		y0, y1 := e.ys[dy], e.ys[dy+1]
		if y1 <= y0 {
			y1 = y0 + 1
		}
		rowOff := dy * dst.Stride
		for dx := 0; dx < dw; dx++ {
			x0, x1 := e.xs[dx], e.xs[dx+1]
			if x1 <= x0 {
				x1 = x0 + 1
			}
			var r, g, b, n uint32
			for y := y0; y < y1; y++ {
				off := srcOffY + y*src.Stride + (sb.Min.X+x0)*4
				for x := x0; x < x1; x++ {
					r += uint32(src.Pix[off])
					g += uint32(src.Pix[off+1])
					b += uint32(src.Pix[off+2])
					off += 4
				}
				n += uint32(x1 - x0)
			}
			if n == 0 {
				n = 1
			}
			o := rowOff + dx*4
			dst.Pix[o] = uint8(r / n)
			dst.Pix[o+1] = uint8(g / n)
			dst.Pix[o+2] = uint8(b / n)
			dst.Pix[o+3] = 0xff
		}
	}
	return dst
}
