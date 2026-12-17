package encode

import (
	"bytes"
	"errors"
	"image"
	"image/jpeg"
)

// DefaultTileSize is the edge length of the dirty-region grid used by Differ.
// It is a multiple of JPEG's 16x16 MCU so crops stay aligned with the codec.
const DefaultTileSize = 64

// fullFrameThreshold is the fraction of dirty tiles above which re-encoding the
// whole frame is cheaper (and compresses better) than sending independent tile
// crops.
const fullFrameThreshold = 0.45

// Rect is a pixel rectangle in an encoded frame.
type Rect struct {
	X      int
	Y      int
	Width  int
	Height int
}

// TileSpan describes one JPEG tile inside Encoded.Data.
type TileSpan struct {
	Rect   Rect
	Offset int
	Length int
}

// Encoded is the result of Differ.Encode. Data is only valid until the next
// call that writes into the Differ's buffer.
type Encoded struct {
	Full   bool
	Width  int
	Height int
	Data   []byte
	Tiles  []TileSpan
}

// WireBytes reports how many payload bytes this frame occupies on the wire
// (excluding protocol headers). For a full frame that is the JPEG; for a tile
// patch it is the sum of the tile JPEGs, which is what makes tiled updates
// cheap.
func (e Encoded) WireBytes() int {
	if e.Full {
		return len(e.Data)
	}
	n := 0
	for _, t := range e.Tiles {
		n += t.Length
	}
	return n
}

// Differ encodes only the parts of a screen that changed since the last sent
// frame. It is the JPEG equivalent of an inter-frame video codec: small changes
// (cursor, caret, clock, a single window) cost a few small JPEGs instead of a
// full-screen JPEG, while large changes fall back to one full frame.
//
// A Differ is not safe for concurrent use.
type Differ struct {
	quality       int
	scale         float64
	tileSize      int
	fullThreshold float64

	prev     *image.RGBA
	cur      *image.RGBA
	havePrev bool
	xs, ys   []int

	jpegBuf bytes.Buffer
	tileBuf bytes.Buffer
	spans   []TileSpan
	rects   []Rect
	rowRuns []Rect
}

// NewDiffer returns a Differ with JPEG quality (1-100) and scale (0 < scale <= 1).
// Out-of-range values are clamped the same way as NewJPEG.
func NewDiffer(quality int, scale float64) *Differ {
	if quality <= 0 || quality > 100 {
		quality = 65
	}
	if scale <= 0 {
		scale = 1
	}
	if scale > 1 {
		scale = 1
	}
	return &Differ{
		quality:       quality,
		scale:         scale,
		tileSize:      DefaultTileSize,
		fullThreshold: fullFrameThreshold,
	}
}

// Quality reports the JPEG quality currently used for encoding.
func (d *Differ) Quality() int { return d.quality }

// SetQuality changes the JPEG quality used for subsequent frames. It is used by
// the adaptive bitrate controller.
func (d *Differ) SetQuality(q int) {
	if q < 1 {
		q = 1
	}
	if q > 100 {
		q = 100
	}
	d.quality = q
}

// Reset forgets the previous frame so the next Encode is always a full frame.
func (d *Differ) Reset() {
	d.havePrev = false
}

// Encode compares src with the previous sent frame and returns either a full
// JPEG, a tile patch, or changed=false when the frame is identical. forceFull
// forces a full frame even when nothing changed (used to resynchronise a viewer).
func (d *Differ) Encode(src *image.RGBA, forceFull bool) (Encoded, bool, error) {
	if src == nil || src.Rect.Dx() <= 0 || src.Rect.Dy() <= 0 {
		return Encoded{}, false, errors.New("encode: empty frame")
	}
	cur := d.prepare(src)

	full := forceFull || !d.havePrev
	var rects []Rect
	if !full {
		same, fullChange, rs := d.dirtyRects(cur)
		if same {
			return Encoded{}, false, nil
		}
		if fullChange {
			full = true
		} else {
			rects = rs
		}
	}

	w, h := cur.Rect.Dx(), cur.Rect.Dy()
	if full {
		d.jpegBuf.Reset()
		if err := jpeg.Encode(&d.jpegBuf, cur, &jpeg.Options{Quality: d.quality}); err != nil {
			return Encoded{}, false, err
		}
		d.swap()
		return Encoded{Full: true, Width: w, Height: h, Data: d.jpegBuf.Bytes()}, true, nil
	}

	d.jpegBuf.Reset()
	spans := d.spans[:0]
	for _, r := range rects {
		d.tileBuf.Reset()
		crop := cur.SubImage(image.Rect(r.X, r.Y, r.X+r.Width, r.Y+r.Height)).(*image.RGBA)
		if err := jpeg.Encode(&d.tileBuf, crop, &jpeg.Options{Quality: d.quality}); err != nil {
			return Encoded{}, false, err
		}
		start := d.jpegBuf.Len()
		d.jpegBuf.Write(d.tileBuf.Bytes())
		spans = append(spans, TileSpan{Rect: r, Offset: start, Length: d.tileBuf.Len()})
	}
	d.spans = spans
	d.swap()
	return Encoded{Full: false, Width: w, Height: h, Data: d.jpegBuf.Bytes(), Tiles: spans}, true, nil
}

// EncodeCurrentFull encodes the most recently sent frame as one full JPEG. The
// host uses it for the local preview when the remote frame was sent as tiles.
// It overwrites the data returned by the last Encode call, so callers must
// finish using that data first.
func (d *Differ) EncodeCurrentFull() (Encoded, error) {
	if !d.havePrev || d.prev == nil {
		return Encoded{}, errors.New("encode: no frame available")
	}
	d.jpegBuf.Reset()
	if err := jpeg.Encode(&d.jpegBuf, d.prev, &jpeg.Options{Quality: d.quality}); err != nil {
		return Encoded{}, err
	}
	b := d.prev.Bounds()
	return Encoded{Full: true, Width: b.Dx(), Height: b.Dy(), Data: d.jpegBuf.Bytes()}, nil
}

// prepare scales or copies src into the Differ's reusable current-frame buffer.
func (d *Differ) prepare(src *image.RGBA) *image.RGBA {
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	dw, dh := sw, sh
	if d.scale < 0.999 {
		dw = int(float64(sw)*d.scale + 0.5)
		dh = int(float64(sh)*d.scale + 0.5)
		if dw < 1 {
			dw = 1
		}
		if dh < 1 {
			dh = 1
		}
	}
	if d.cur == nil || d.cur.Rect.Dx() != dw || d.cur.Rect.Dy() != dh {
		d.cur = image.NewRGBA(image.Rect(0, 0, dw, dh))
		d.prev = image.NewRGBA(image.Rect(0, 0, dw, dh))
		d.xs = make([]int, dw+1)
		d.ys = make([]int, dh+1)
		for i := 0; i <= dw; i++ {
			d.xs[i] = i * sw / dw
		}
		for j := 0; j <= dh; j++ {
			d.ys[j] = j * sh / dh
		}
		d.havePrev = false
	}

	if dw == sw && dh == sh {
		// Fast path: copy row by row. This also covers scale=1 and rounding
		// that lands on the source dimensions.
		dst := d.cur
		for y := 0; y < dh; y++ {
			copy(dst.Pix[y*dst.Stride:y*dst.Stride+dw*4], src.Pix[y*src.Stride:y*src.Stride+dw*4])
		}
		return dst
	}

	dst := d.cur
	for dy := 0; dy < dh; dy++ {
		y0, y1 := d.ys[dy], d.ys[dy+1]
		if y1 <= y0 {
			y1 = y0 + 1
		}
		rowOff := dy * dst.Stride
		for dx := 0; dx < dw; dx++ {
			x0, x1 := d.xs[dx], d.xs[dx+1]
			if x1 <= x0 {
				x1 = x0 + 1
			}
			var r, g, b, n uint32
			for y := y0; y < y1; y++ {
				off := y*src.Stride + x0*4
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

// dirtyRects compares prev and cur on a tile grid. Adjacent dirty tiles in the
// same row are merged into horizontal runs, and runs with identical spans are
// merged vertically across rows, which keeps JPEG header overhead low.
func (d *Differ) dirtyRects(cur *image.RGBA) (same, fullChange bool, rects []Rect) {
	prev := d.prev
	w, h := cur.Rect.Dx(), cur.Rect.Dy()
	if prev.Rect.Dx() != w || prev.Rect.Dy() != h || prev.Stride != cur.Stride {
		return false, true, nil
	}
	tile := d.tileSize
	if tile <= 0 {
		tile = DefaultTileSize
	}

	d.rects = d.rects[:0]
	d.rowRuns = d.rowRuns[:0]
	totalTiles, dirtyTiles := 0, 0

	for ty := 0; ty < h; ty += tile {
		y1 := ty + tile
		if y1 > h {
			y1 = h
		}
		d.rowRuns = d.rowRuns[:0]
		runStart := -1
		tileCols := (w + tile - 1) / tile
		for ti := 0; ti < tileCols; ti++ {
			tx := ti * tile
			tw := tile
			if tx+tw > w {
				tw = w - tx
			}
			totalTiles++
			changed := tileChanged(prev, cur, tx, ty, tw, y1-ty)
			if changed {
				dirtyTiles++
				if runStart < 0 {
					runStart = ti
				}
			}
			if runStart >= 0 && (!changed || ti == tileCols-1) {
				end := ti
				if changed {
					end = ti + 1
				}
				x0 := runStart * tile
				x1 := end * tile
				if x1 > w {
					x1 = w
				}
				d.rowRuns = append(d.rowRuns, Rect{X: x0, Y: ty, Width: x1 - x0, Height: y1 - ty})
				runStart = -1
			}
		}
		for _, r := range d.rowRuns {
			merged := false
			for i := len(d.rects) - 1; i >= 0; i-- {
				p := &d.rects[i]
				if p.X == r.X && p.Width == r.Width && p.Y+p.Height == r.Y {
					p.Height += r.Height
					merged = true
					break
				}
			}
			if !merged {
				d.rects = append(d.rects, r)
			}
		}
	}

	if dirtyTiles == 0 {
		return true, false, nil
	}
	if float64(dirtyTiles)/float64(totalTiles) > d.fullThreshold {
		return false, true, nil
	}
	return false, false, d.rects
}

// tileChanged reports whether the tile at (x, y) differs between a and b.
func tileChanged(a, b *image.RGBA, x, y, width, height int) bool {
	for row := 0; row < height; row++ {
		off := (y+row)*a.Stride + x*4
		if !bytes.Equal(a.Pix[off:off+width*4], b.Pix[off:off+width*4]) {
			return true
		}
	}
	return false
}

// swap makes the freshly sent frame the new reference and recycles the old
// reference buffer as the next staging buffer.
func (d *Differ) swap() {
	d.prev, d.cur = d.cur, d.prev
	d.havePrev = true
}
