package encode

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
)

// ErrNoCanvas is returned when a tile patch arrives before any full frame (or
// after the frame size changed). The caller should request a fresh full frame.
var ErrNoCanvas = errors.New("encode: no base frame for tile patch")

// ErrCanvasSize is returned when a tile patch or base frame has dimensions that
// do not match the current canvas.
var ErrCanvasSize = errors.New("encode: frame size does not match canvas")

// ErrTileOutOfBounds is returned when a tile rectangle falls outside the
// current frame.
var ErrTileOutOfBounds = errors.New("encode: tile outside frame bounds")

// TilePatch is one JPEG-compressed dirty region to composite onto a frame.
type TilePatch struct {
	Rect Rect
	Data []byte
}

// Compositor rebuilds full JPEG frames from a full base frame plus tile patches.
// It runs on the viewer: the network carries only dirty tiles, while the
// existing loopback MJPEG <img> transport still receives complete frames.
//
// The base frame is retained as compressed JPEG and only decoded when the first
// tile patch actually needs it. On a stream of full frames the viewer therefore
// never pays a JPEG decode; it just forwards the bytes it received.
//
// A Compositor is not safe for concurrent use.
type Compositor struct {
	quality int
	base    []byte // latest full JPEG, retained without copying
	canvas  *image.RGBA
	width   int
	height  int
	buf     bytes.Buffer
}

// NewCompositor returns a Compositor whose output JPEG uses quality (1-100).
func NewCompositor(quality int) *Compositor {
	if quality <= 0 || quality > 100 {
		quality = 70
	}
	return &Compositor{quality: quality}
}

// Reset drops the current base frame and canvas, forcing the next frame to be a
// full one.
func (c *Compositor) Reset() {
	c.base = nil
	c.canvas = nil
	c.width, c.height = 0, 0
}

// HasBase reports whether a base frame is available for tile patches.
func (c *Compositor) HasBase() bool { return len(c.base) > 0 || c.canvas != nil }

// Size returns the current canvas dimensions, or 0,0 when it has not been
// decoded yet.
func (c *Compositor) Size() (int, int) { return c.width, c.height }

// SetBase records a full JPEG frame. The slice is retained without copying, so
// the caller must not modify or reuse it until the next SetBase/Reset call.
// Decoding is deferred until ApplyTiles needs the pixels.
func (c *Compositor) SetBase(jpegData []byte) {
	c.base = jpegData
	c.canvas = nil
	c.width, c.height = 0, 0
}

// ApplyFull decodes jpegData immediately into the canvas and returns it. It is
// the eager counterpart to SetBase, mostly useful in tests.
func (c *Compositor) ApplyFull(jpegData []byte) ([]byte, error) {
	c.SetBase(jpegData)
	if err := c.ensureCanvasFromBase(0, 0); err != nil {
		return nil, err
	}
	return jpegData, nil
}

// ApplyTiles composites the patches onto the current frame and encodes the
// result as a full JPEG for the UI. width/height are the frame dimensions from
// the video header. On error the caller should request a fresh full frame.
func (c *Compositor) ApplyTiles(width, height int, patches []TilePatch) ([]byte, error) {
	if len(patches) == 0 {
		return nil, errors.New("encode: empty tile patch")
	}
	if width <= 0 || height <= 0 {
		return nil, ErrCanvasSize
	}
	for _, p := range patches {
		r := p.Rect
		if r.Width <= 0 || r.Height <= 0 || r.X < 0 || r.Y < 0 ||
			r.X+r.Width > width || r.Y+r.Height > height {
			return nil, ErrTileOutOfBounds
		}
	}
	if err := c.ensureCanvasFromBase(width, height); err != nil {
		return nil, err
	}
	for _, p := range patches {
		img, err := jpeg.Decode(bytes.NewReader(p.Data))
		if err != nil {
			// The canvas may now be partially updated; force a new base frame.
			c.Reset()
			return nil, err
		}
		r := p.Rect
		if b := img.Bounds(); b.Dx() != r.Width || b.Dy() != r.Height {
			c.Reset()
			return nil, fmt.Errorf("encode: tile %dx%d does not match rect %dx%d", b.Dx(), b.Dy(), r.Width, r.Height)
		}
		draw.Draw(c.canvas, image.Rect(r.X, r.Y, r.X+r.Width, r.Y+r.Height), img, img.Bounds().Min, draw.Src)
	}
	c.buf.Reset()
	if err := jpeg.Encode(&c.buf, c.canvas, &jpeg.Options{Quality: c.quality}); err != nil {
		return nil, err
	}
	return c.buf.Bytes(), nil
}

// ensureCanvasFromBase lazily decodes the retained base frame. When wantW and
// wantH are positive the decoded size must match them.
func (c *Compositor) ensureCanvasFromBase(wantW, wantH int) error {
	if c.canvas != nil {
		if (wantW > 0 && c.width != wantW) || (wantH > 0 && c.height != wantH) {
			w, h := c.width, c.height
			c.Reset()
			return fmt.Errorf("%w: canvas %dx%d, want %dx%d", ErrCanvasSize, w, h, wantW, wantH)
		}
		return nil
	}
	if len(c.base) == 0 {
		return ErrNoCanvas
	}
	img, err := jpeg.Decode(bytes.NewReader(c.base))
	if err != nil {
		c.Reset()
		return err
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if (wantW > 0 && w != wantW) || (wantH > 0 && h != wantH) {
		c.Reset()
		return fmt.Errorf("%w: base %dx%d, want %dx%d", ErrCanvasSize, w, h, wantW, wantH)
	}
	c.canvas = image.NewRGBA(image.Rect(0, 0, w, h))
	c.width, c.height = w, h
	draw.Draw(c.canvas, c.canvas.Bounds(), img, b.Min, draw.Src)
	c.base = nil
	return nil
}
