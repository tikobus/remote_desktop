package app

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mogu/remotedesk/internal/capture"
	"github.com/mogu/remotedesk/internal/encode"
	"github.com/mogu/remotedesk/internal/preview"
	"github.com/mogu/remotedesk/internal/protocol"
	"github.com/mogu/remotedesk/internal/session"
	"github.com/mogu/remotedesk/internal/viewer"
)

// mutableCapturer serves a mutable RGBA frame so tests can create static
// screens, small incremental edits and full-screen changes deterministically.
type mutableCapturer struct {
	mu       sync.Mutex
	img      *image.RGBA
	monitors []capture.Monitor
	lastID   int
	n        int
}

func newMutableCapturer(w, h int, c color.RGBA) *mutableCapturer {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	fillRGBA(img, 0, 0, w, h, c)
	return &mutableCapturer{
		img:      img,
		monitors: []capture.Monitor{{ID: 0, Name: "mutable", Width: w, Height: h, Primary: true}},
	}
}

func (c *mutableCapturer) Monitors() ([]capture.Monitor, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]capture.Monitor(nil), c.monitors...), nil
}

func (c *mutableCapturer) Capture(monitorID int) (*capture.Frame, error) {
	c.mu.Lock()
	c.n++
	c.lastID = monitorID
	w, h := c.img.Rect.Dx(), c.img.Rect.Dy()
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		copy(out.Pix[y*out.Stride:y*out.Stride+w*4], c.img.Pix[y*c.img.Stride:y*c.img.Stride+w*4])
	}
	c.mu.Unlock()
	id := monitorID
	if id < 0 {
		id = 0
	}
	return &capture.Frame{MonitorID: id, Image: out, TimestampNS: time.Now().UnixNano()}, nil
}

func (c *mutableCapturer) modify(fn func(*image.RGBA)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	fn(c.img)
}

func (c *mutableCapturer) Close() error { return nil }

func fillRGBA(img *image.RGBA, x0, y0, x1, y1 int, c color.RGBA) {
	b := img.Bounds()
	if x0 < b.Min.X {
		x0 = b.Min.X
	}
	if y0 < b.Min.Y {
		y0 = b.Min.Y
	}
	if x1 > b.Max.X {
		x1 = b.Max.X
	}
	if y1 > b.Max.Y {
		y1 = b.Max.Y
	}
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			off := img.PixOffset(x, y)
			img.Pix[off] = c.R
			img.Pix[off+1] = c.G
			img.Pix[off+2] = c.B
			img.Pix[off+3] = 0xff
		}
	}
}

func newStreamService(t *testing.T, c *mutableCapturer) *Service {
	t.Helper()
	svc := NewService(preview.NewHub())
	svc.certDir = t.TempDir()
	svc.newCapturer = func() (capture.Capturer, error) { return c, nil }
	t.Cleanup(func() { _ = svc.ServiceShutdown() })
	return svc
}

func packEncodedTiles(t *testing.T, enc encode.Encoded) []byte {
	t.Helper()
	if enc.Full || len(enc.Tiles) == 0 {
		t.Fatalf("expected tile encoding, got full=%v tiles=%d", enc.Full, len(enc.Tiles))
	}
	tiles := make([]protocol.Tile, len(enc.Tiles))
	parts := make([][]byte, len(enc.Tiles))
	for i, sp := range enc.Tiles {
		tiles[i] = protocol.Tile{
			X:      sp.Rect.X,
			Y:      sp.Rect.Y,
			Width:  sp.Rect.Width,
			Height: sp.Rect.Height,
		}
		parts[i] = enc.Data[sp.Offset : sp.Offset+sp.Length]
	}
	payload, err := protocol.PackTiles(tiles, parts)
	if err != nil {
		t.Fatalf("pack tiles: %v", err)
	}
	return payload
}

func waitForCondition(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

func waitForRemoteStats(t *testing.T, svc *Service, desc string, cond func(RemoteStats) bool) RemoteStats {
	t.Helper()
	var last RemoteStats
	waitForCondition(t, 5*time.Second, desc, func() bool {
		last = svc.RemoteStats()
		return cond(last)
	})
	return last
}

func TestRemoteFrameTileCompositionAndIdle(t *testing.T) {
	svc := newTestService(t)
	const w, h = 128, 128
	baseColor := color.RGBA{R: 30, G: 120, B: 200, A: 255}
	red := color.RGBA{R: 240, G: 20, B: 20, A: 255}

	img := image.NewRGBA(image.Rect(0, 0, w, h))
	fillRGBA(img, 0, 0, w, h, baseColor)
	enc := encode.NewDiffer(80, 1)

	first, changed, err := enc.Encode(img, false)
	if err != nil || !changed || !first.Full {
		t.Fatalf("first encode: changed=%v full=%v err=%v", changed, first.Full, err)
	}
	baseJPEG := append([]byte(nil), first.Data...)
	svc.onRemoteFrame(protocol.VideoFrameHeader{
		MonitorID: 1, Codec: protocol.CodecJPEG, Width: w, Height: h, KeyFrame: true, TimestampNS: 11,
	}, baseJPEG)

	st := svc.RemoteStats()
	if st.Frames != 1 || st.Width != w || st.Height != h || st.DecodeTarget != protocol.CodecJPEG {
		t.Fatalf("after full frame: %+v", st)
	}
	if st.LastBytes != len(baseJPEG) || st.TotalBytes != uint64(len(baseJPEG)) {
		t.Fatalf("byte stats after full: %+v", st)
	}
	latest, ok := svc.remoteHub.Latest()
	if !ok || !bytes.Equal(latest.JPEG, baseJPEG) {
		t.Fatalf("hub did not publish full frame")
	}

	// Small edit inside one 64x64 tile must produce a tile patch, not a full frame.
	fillRGBA(img, 70, 70, 74, 74, red)
	patch, changed, err := enc.Encode(img, false)
	if err != nil || !changed || patch.Full {
		t.Fatalf("patch encode: changed=%v full=%v err=%v", changed, patch.Full, err)
	}
	payload := packEncodedTiles(t, patch)
	svc.onRemoteFrame(protocol.VideoFrameHeader{
		MonitorID: 1, Codec: protocol.CodecJPEGTiles, Width: w, Height: h, Seq: 1, TimestampNS: 22,
	}, payload)

	st = svc.RemoteStats()
	if st.Frames != 2 || st.DecodeTarget != protocol.CodecJPEGTiles {
		t.Fatalf("after tiles: %+v", st)
	}
	if st.LastBytes != len(payload) || st.TotalBytes != uint64(len(baseJPEG)+len(payload)) {
		t.Fatalf("byte stats after tiles: %+v", st)
	}
	if st.LastError != "" || st.LastFrameMS == 0 {
		t.Fatalf("after tiles error/frameMS: %+v", st)
	}
	latest, ok = svc.remoteHub.Latest()
	if !ok {
		t.Fatal("hub has no composited frame")
	}
	got, err := jpeg.Decode(bytes.NewReader(latest.JPEG))
	if err != nil {
		t.Fatalf("decode composited frame: %v", err)
	}
	if got.Bounds().Dx() != w || got.Bounds().Dy() != h {
		t.Fatalf("composited size = %v", got.Bounds())
	}
	r, g, b, _ := got.At(71, 71).RGBA()
	if r>>8 < 180 || g>>8 > 90 || b>>8 > 90 {
		t.Fatalf("patched pixel = %d,%d,%d, want red-ish", r>>8, g>>8, b>>8)
	}
	r, g, b, _ = got.At(10, 10).RGBA()
	if r>>8 > 90 || g>>8 < 80 || b>>8 < 140 {
		t.Fatalf("untouched pixel = %d,%d,%d, want base color", r>>8, g>>8, b>>8)
	}

	// Idle heartbeat keeps the stream alive but sends/publishes no pixels.
	before := svc.RemoteStats()
	time.Sleep(5 * time.Millisecond)
	svc.onRemoteFrame(protocol.VideoFrameHeader{
		MonitorID: 1, Codec: protocol.CodecIdle, Width: w, Height: h, TimestampNS: 33,
	}, nil)
	after := svc.RemoteStats()
	if after.Frames != before.Frames || after.TotalBytes != before.TotalBytes || after.LastBytes != before.LastBytes {
		t.Fatalf("idle heartbeat changed frame stats: before=%+v after=%+v", before, after)
	}
	if after.DecodeTarget != protocol.CodecJPEGTiles {
		t.Fatalf("idle heartbeat changed decode target: %q", after.DecodeTarget)
	}
	if after.LastFrameMS < before.LastFrameMS {
		t.Fatalf("idle heartbeat did not refresh LastFrameMS: before=%d after=%d", before.LastFrameMS, after.LastFrameMS)
	}
	latest2, _ := svc.remoteHub.Latest()
	if !bytes.Equal(latest2.JPEG, latest.JPEG) {
		t.Fatal("idle heartbeat republished pixels")
	}
}

func TestRemoteFrameSequenceGapDiscardsTilesUntilFull(t *testing.T) {
	svc := newTestService(t)
	const w, h = 128, 128
	baseColor := color.RGBA{R: 40, G: 80, B: 160, A: 255}
	red := color.RGBA{R: 230, G: 30, B: 30, A: 255}

	img := image.NewRGBA(image.Rect(0, 0, w, h))
	fillRGBA(img, 0, 0, w, h, baseColor)
	enc := encode.NewDiffer(75, 1)

	first, _, err := enc.Encode(img, false)
	if err != nil {
		t.Fatalf("first encode: %v", err)
	}
	baseJPEG := append([]byte(nil), first.Data...)
	svc.onRemoteFrame(protocol.VideoFrameHeader{
		Codec: protocol.CodecJPEG, Width: w, Height: h, KeyFrame: true, Seq: 0,
	}, baseJPEG)
	if st := svc.RemoteStats(); st.Frames != 1 {
		t.Fatalf("frames after base = %d", st.Frames)
	}

	// Produce a valid patch for seq 1, but deliver it as seq 3 (a gap).
	fillRGBA(img, 10, 10, 14, 14, red)
	patch, _, err := enc.Encode(img, false)
	if err != nil {
		t.Fatalf("patch encode: %v", err)
	}
	payload := packEncodedTiles(t, patch)
	svc.onRemoteFrame(protocol.VideoFrameHeader{
		Codec: protocol.CodecJPEGTiles, Width: w, Height: h, Seq: 3,
	}, payload)

	st := svc.RemoteStats()
	if st.Frames != 1 {
		t.Fatalf("frame with seq gap was applied: frames=%d", st.Frames)
	}
	svc.remoteMu.Lock()
	needFull, lastSeq, haveSeq := svc.remoteNeedFull, svc.remoteSeq, svc.remoteHaveSeq
	svc.remoteMu.Unlock()
	if !needFull || !haveSeq || lastSeq != 0 {
		t.Fatalf("gap state: needFull=%v haveSeq=%v seq=%d", needFull, haveSeq, lastSeq)
	}

	// Even a contiguous tile is ignored while waiting for a keyframe.
	svc.onRemoteFrame(protocol.VideoFrameHeader{
		Codec: protocol.CodecJPEGTiles, Width: w, Height: h, Seq: 1,
	}, payload)
	if st := svc.RemoteStats(); st.Frames != 1 {
		t.Fatalf("tile applied while needFull: frames=%d", st.Frames)
	}

	// A forced full frame resynchronises; the pixel has the edit in it.
	full, changed, err := enc.Encode(img, true)
	if err != nil || !changed || !full.Full {
		t.Fatalf("forced full encode: changed=%v full=%v err=%v", changed, full.Full, err)
	}
	fullJPEG := append([]byte(nil), full.Data...)
	svc.onRemoteFrame(protocol.VideoFrameHeader{
		Codec: protocol.CodecJPEG, Width: w, Height: h, KeyFrame: true, Seq: 4,
	}, fullJPEG)

	st = svc.RemoteStats()
	if st.Frames != 2 || st.DecodeTarget != protocol.CodecJPEG || st.LastError != "" {
		t.Fatalf("after keyframe recovery: %+v", st)
	}
	svc.remoteMu.Lock()
	needFull, lastSeq, haveSeq = svc.remoteNeedFull, svc.remoteSeq, svc.remoteHaveSeq
	svc.remoteMu.Unlock()
	if needFull || !haveSeq || lastSeq != 4 {
		t.Fatalf("recovery state: needFull=%v haveSeq=%v seq=%d", needFull, haveSeq, lastSeq)
	}

	// The next contiguous tile patch applies cleanly again.
	fillRGBA(img, 70, 70, 74, 74, red)
	patch2, _, err := enc.Encode(img, false)
	if err != nil {
		t.Fatalf("second patch: %v", err)
	}
	payload2 := packEncodedTiles(t, patch2)
	svc.onRemoteFrame(protocol.VideoFrameHeader{
		Codec: protocol.CodecJPEGTiles, Width: w, Height: h, Seq: 5,
	}, payload2)
	st = svc.RemoteStats()
	if st.Frames != 3 || st.DecodeTarget != protocol.CodecJPEGTiles || st.LastError != "" {
		t.Fatalf("after post-recovery tile: %+v", st)
	}
	latest, ok := svc.remoteHub.Latest()
	if !ok {
		t.Fatal("hub has no frame after recovery")
	}
	got, err := jpeg.Decode(bytes.NewReader(latest.JPEG))
	if err != nil {
		t.Fatalf("decode recovered frame: %v", err)
	}
	r, g, b, _ := got.At(71, 71).RGBA()
	if r>>8 < 170 || g>>8 > 100 || b>>8 > 100 {
		t.Fatalf("recovered pixel = %d,%d,%d, want red-ish", r>>8, g>>8, b>>8)
	}
}

func TestRemoteFrameTileErrorsRecoverWithFull(t *testing.T) {
	const w, h = 64, 64
	tileJPEG := func(label string) []byte {
		t.Helper()
		img := image.NewRGBA(image.Rect(0, 0, 16, 16))
		fillRGBA(img, 0, 0, 16, 16, color.RGBA{R: 200, G: 10, B: 10, A: 255})
		if label == "bad" {
			return []byte("not a jpeg")
		}
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 80}); err != nil {
			t.Fatalf("encode tile: %v", err)
		}
		return buf.Bytes()
	}
	baseJPEG := func() []byte {
		t.Helper()
		img := image.NewRGBA(image.Rect(0, 0, w, h))
		fillRGBA(img, 0, 0, w, h, color.RGBA{R: 20, G: 100, B: 220, A: 255})
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 80}); err != nil {
			t.Fatalf("encode base: %v", err)
		}
		return buf.Bytes()
	}
	badPayload, err := protocol.PackTiles(
		[]protocol.Tile{{X: 0, Y: 0, Width: 16, Height: 16}},
		[][]byte{tileJPEG("bad")},
	)
	if err != nil {
		t.Fatalf("pack bad tile: %v", err)
	}
	mismatchPayload, err := protocol.PackTiles(
		[]protocol.Tile{{X: 0, Y: 0, Width: 32, Height: 32}},
		[][]byte{tileJPEG("good")},
	)
	if err != nil {
		t.Fatalf("pack mismatched tile: %v", err)
	}

	t.Run("tile before base", func(t *testing.T) {
		svc := newTestService(t)
		svc.onRemoteFrame(protocol.VideoFrameHeader{
			Codec: protocol.CodecJPEGTiles, Width: w, Height: h, Seq: 1,
		}, mismatchPayload)
		st := svc.RemoteStats()
		if st.Frames != 0 || st.LastError == "" {
			t.Fatalf("stats = %+v, want error and no frames", st)
		}
		if _, ok := svc.remoteHub.Latest(); ok {
			t.Fatal("tile before base published a frame")
		}
		svc.remoteMu.Lock()
		needFull := svc.remoteNeedFull
		svc.remoteMu.Unlock()
		if !needFull {
			t.Fatal("tile before base did not request a full frame")
		}
		// A full frame provides the base and clears the error.
		svc.onRemoteFrame(protocol.VideoFrameHeader{
			Codec: protocol.CodecJPEG, Width: w, Height: h, KeyFrame: true, Seq: 2,
		}, baseJPEG())
		st = svc.RemoteStats()
		if st.Frames != 1 || st.LastError != "" {
			t.Fatalf("after base recovery: %+v", st)
		}
		if _, ok := svc.remoteHub.Latest(); !ok {
			t.Fatal("recovered base not published")
		}
	})

	t.Run("corrupt tiles envelope", func(t *testing.T) {
		svc := newTestService(t)
		svc.onRemoteFrame(protocol.VideoFrameHeader{
			Codec: protocol.CodecJPEG, Width: w, Height: h, KeyFrame: true, Seq: 0,
		}, baseJPEG())
		before, _ := svc.remoteHub.Latest()
		svc.onRemoteFrame(protocol.VideoFrameHeader{
			Codec: protocol.CodecJPEGTiles, Width: w, Height: h, Seq: 1,
		}, []byte{0, 0, 0, 1})
		st := svc.RemoteStats()
		if st.Frames != 1 || st.LastError == "" {
			t.Fatalf("after malformed tiles: %+v", st)
		}
		svc.remoteMu.Lock()
		needFull := svc.remoteNeedFull
		svc.remoteMu.Unlock()
		if !needFull {
			t.Fatal("malformed tiles did not request a keyframe")
		}
		after, _ := svc.remoteHub.Latest()
		if !bytes.Equal(before.JPEG, after.JPEG) {
			t.Fatal("malformed tiles overwrote the published frame")
		}
		svc.onRemoteFrame(protocol.VideoFrameHeader{
			Codec: protocol.CodecJPEG, Width: w, Height: h, KeyFrame: true, Seq: 2,
		}, baseJPEG())
		if st := svc.RemoteStats(); st.Frames != 2 || st.LastError != "" {
			t.Fatalf("after full recovery: %+v", st)
		}
	})

	t.Run("corrupt tile jpeg", func(t *testing.T) {
		svc := newTestService(t)
		svc.onRemoteFrame(protocol.VideoFrameHeader{
			Codec: protocol.CodecJPEG, Width: w, Height: h, KeyFrame: true, Seq: 0,
		}, baseJPEG())
		svc.onRemoteFrame(protocol.VideoFrameHeader{
			Codec: protocol.CodecJPEGTiles, Width: w, Height: h, Seq: 1,
		}, badPayload)
		st := svc.RemoteStats()
		if st.Frames != 1 || st.LastError == "" {
			t.Fatalf("after corrupt tile: %+v", st)
		}
		svc.remoteMu.Lock()
		needFull := svc.remoteNeedFull
		svc.remoteMu.Unlock()
		if !needFull {
			t.Fatal("corrupt tile did not request a keyframe")
		}
		svc.onRemoteFrame(protocol.VideoFrameHeader{
			Codec: protocol.CodecJPEG, Width: w, Height: h, KeyFrame: true, Seq: 2,
		}, baseJPEG())
		if st := svc.RemoteStats(); st.Frames != 2 || st.LastError != "" {
			t.Fatalf("after full recovery: %+v", st)
		}
	})

	t.Run("tile dimensions mismatch", func(t *testing.T) {
		svc := newTestService(t)
		svc.onRemoteFrame(protocol.VideoFrameHeader{
			Codec: protocol.CodecJPEG, Width: w, Height: h, KeyFrame: true, Seq: 0,
		}, baseJPEG())
		svc.onRemoteFrame(protocol.VideoFrameHeader{
			Codec: protocol.CodecJPEGTiles, Width: w, Height: h, Seq: 1,
		}, mismatchPayload)
		st := svc.RemoteStats()
		if st.Frames != 1 || st.LastError == "" || !strings.Contains(st.LastError, "does not match") {
			t.Fatalf("after mismatched tile: %+v", st)
		}
		svc.onRemoteFrame(protocol.VideoFrameHeader{
			Codec: protocol.CodecJPEG, Width: w, Height: h, KeyFrame: true, Seq: 2,
		}, baseJPEG())
		if st := svc.RemoteStats(); st.Frames != 2 || st.LastError != "" {
			t.Fatalf("after full recovery: %+v", st)
		}
	})

	t.Run("unsupported codec", func(t *testing.T) {
		svc := newTestService(t)
		svc.onRemoteFrame(protocol.VideoFrameHeader{
			Codec: protocol.CodecJPEG, Width: w, Height: h, KeyFrame: true, Seq: 0,
		}, baseJPEG())
		svc.onRemoteFrame(protocol.VideoFrameHeader{
			Codec: "h264", Width: w, Height: h, Seq: 1,
		}, []byte{0, 1, 2})
		st := svc.RemoteStats()
		if st.Frames != 1 || !strings.Contains(st.LastError, "unsupported video codec") {
			t.Fatalf("after unsupported codec: %+v", st)
		}
		svc.onRemoteFrame(protocol.VideoFrameHeader{
			Codec: protocol.CodecJPEG, Width: w, Height: h, KeyFrame: true, Seq: 2,
		}, baseJPEG())
		if st := svc.RemoteStats(); st.Frames != 2 || st.LastError != "" {
			t.Fatalf("after full recovery: %+v", st)
		}
	})
}

func TestRemoteStatsResetClearsCompositorState(t *testing.T) {
	svc := newTestService(t)
	const w, h = 64, 64
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	fillRGBA(img, 0, 0, w, h, color.RGBA{R: 10, G: 20, B: 30, A: 255})
	enc := encode.NewDiffer(75, 1)
	first, _, err := enc.Encode(img, false)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	svc.onRemoteFrame(protocol.VideoFrameHeader{
		Codec: protocol.CodecJPEG, Width: w, Height: h, KeyFrame: true, Seq: 9,
	}, append([]byte(nil), first.Data...))
	svc.remoteMu.Lock()
	svc.remoteNeedFull = true
	svc.remoteMu.Unlock()
	svc.resetRemoteStats()

	st := svc.RemoteStats()
	if st.Frames != 0 || st.TotalBytes != 0 || st.LastBytes != 0 || st.LastError != "" || st.DecodeTarget != "" {
		t.Fatalf("stats after reset = %+v", st)
	}
	svc.remoteMu.Lock()
	needFull, haveSeq, seq, comp := svc.remoteNeedFull, svc.remoteHaveSeq, svc.remoteSeq, svc.remoteComp
	svc.remoteMu.Unlock()
	if needFull || haveSeq || seq != 0 || comp != nil {
		t.Fatalf("compositor state after reset: needFull=%v haveSeq=%v seq=%d comp=%v", needFull, haveSeq, seq, comp)
	}
}

type capturedVideo struct {
	hdr  protocol.VideoFrameHeader
	data []byte
}

func waitCaptured(t *testing.T, ch <-chan capturedVideo, timeout time.Duration, desc string, pred func(protocol.VideoFrameHeader) bool) capturedVideo {
	t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case f := <-ch:
			if pred(f.hdr) {
				return f
			}
		case <-deadline:
			t.Fatalf("timed out waiting for %s", desc)
		}
	}
}

func TestPreviewStreamSendsKeyFrameTileDeltaAndIdle(t *testing.T) {
	cap := newMutableCapturer(128, 128, color.RGBA{R: 20, G: 40, B: 60, A: 255})
	hostSvc := newStreamService(t, cap)

	if err := hostSvc.StartPreview(PreviewOptions{MonitorID: 0, TargetFPS: 30}); err != nil {
		t.Fatalf("start preview: %v", err)
	}
	waitForCondition(t, 3*time.Second, "initial preview frame", func() bool {
		return hostSvc.PreviewStats().Frames > 0
	})

	code, err := hostSvc.StartHost(0)
	if err != nil {
		t.Fatalf("start host: %v", err)
	}

	frames := make(chan capturedVideo, 64)
	v, err := viewer.Connect(viewer.Options{
		Version:    "test",
		DeviceName: "viewer-pc",
		Platform:   "linux/amd64",
		Addr:       hostSvc.host.Addr().String(),
		Code:       code,
		Manager:    session.NewManager(),
		OnFrame: func(hdr protocol.VideoFrameHeader, data []byte) {
			cp := append([]byte(nil), data...)
			select {
			case frames <- capturedVideo{hdr: hdr, data: cp}:
			default:
			}
		},
	})
	if err != nil {
		t.Fatalf("connect viewer: %v", err)
	}
	defer v.Close()

	// The viewer requests a keyframe as soon as it connects; even though the
	// screen is static the host must send a full JPEG.
	first := waitCaptured(t, frames, 5*time.Second, "keyframe full JPEG", func(h protocol.VideoFrameHeader) bool {
		return h.Codec == protocol.CodecJPEG
	})
	if !first.hdr.KeyFrame || first.hdr.Width != 128 || first.hdr.Height != 128 {
		t.Fatalf("keyframe header = %+v", first.hdr)
	}
	if img, err := jpeg.Decode(bytes.NewReader(first.data)); err != nil || img.Bounds().Dx() != 128 || img.Bounds().Dy() != 128 {
		t.Fatalf("keyframe decode: err=%v bounds=%v", err, img.Bounds())
	}
	lastSeq := first.hdr.Seq

	// Allow any duplicate keyframe request to settle before editing the screen.
	waitForCondition(t, 2*time.Second, "forceFull consumed", func() bool {
		return !hostSvc.forceFull.Load()
	})
	waitForCondition(t, 2*time.Second, "preview skipped a frame", func() bool {
		return hostSvc.PreviewStats().Skipped > 0
	})
	time.Sleep(120 * time.Millisecond)
	for {
		select {
		case f := <-frames:
			if f.hdr.Codec == protocol.CodecJPEG && f.hdr.Seq > lastSeq {
				lastSeq = f.hdr.Seq
			}
		default:
			goto drained
		}
	}
drained:

	// A small edit is sent as a tile patch with the next sequence number.
	cap.modify(func(img *image.RGBA) {
		fillRGBA(img, 10, 10, 14, 14, color.RGBA{R: 250, G: 15, B: 15, A: 255})
	})
	tileFrame := waitCaptured(t, frames, 5*time.Second, "tile patch", func(h protocol.VideoFrameHeader) bool {
		return h.Codec == protocol.CodecJPEGTiles
	})
	if tileFrame.hdr.KeyFrame || tileFrame.hdr.Width != 128 || tileFrame.hdr.Height != 128 {
		t.Fatalf("tile header = %+v", tileFrame.hdr)
	}
	if tileFrame.hdr.Seq != lastSeq+1 {
		t.Fatalf("tile seq = %d, want %d", tileFrame.hdr.Seq, lastSeq+1)
	}
	tiles, parts, err := protocol.UnpackTiles(tileFrame.data)
	if err != nil {
		t.Fatalf("unpack tiles: %v", err)
	}
	if len(tiles) != 1 || tiles[0] != (protocol.Tile{X: 0, Y: 0, Width: 64, Height: 64}) {
		t.Fatalf("tiles = %+v", tiles)
	}
	tileImg, err := jpeg.Decode(bytes.NewReader(parts[0]))
	if err != nil {
		t.Fatalf("decode tile JPEG: %v", err)
	}
	if tileImg.Bounds().Dx() != 64 || tileImg.Bounds().Dy() != 64 {
		t.Fatalf("tile JPEG bounds = %v", tileImg.Bounds())
	}
	r, g, b, _ := tileImg.At(11, 11).RGBA()
	if r>>8 < 180 || g>>8 > 90 || b>>8 > 90 {
		t.Fatalf("tile pixel = %d,%d,%d, want red-ish", r>>8, g>>8, b>>8)
	}

	// Once the screen is static the host sends lightweight idle heartbeats and
	// stops spending encode time on duplicate frames.
	idle := waitCaptured(t, frames, 3*time.Second, "idle heartbeat", func(h protocol.VideoFrameHeader) bool {
		return h.Codec == protocol.CodecIdle
	})
	if idle.hdr.Width != 128 || idle.hdr.Height != 128 || len(idle.data) != 0 || idle.hdr.KeyFrame {
		t.Fatalf("idle header/data = %+v len=%d", idle.hdr, len(idle.data))
	}
	st := hostSvc.PreviewStats()
	if st.Skipped == 0 || st.Frames < 2 || st.LastBytes != len(tileFrame.data) {
		t.Fatalf("preview stats = %+v", st)
	}
	if st.Quality != 65 {
		t.Fatalf("quality = %d, want 65 for small traffic", st.Quality)
	}
}

func TestPreviewSkipsStaticFramesAndDefersLocalTileEncode(t *testing.T) {
	blue := color.RGBA{R: 10, G: 50, B: 200, A: 255}
	red := color.RGBA{R: 240, G: 20, B: 20, A: 255}
	cap := newMutableCapturer(128, 128, blue)
	svc := newStreamService(t, cap)

	if err := svc.StartPreview(PreviewOptions{MonitorID: 0, TargetFPS: 30}); err != nil {
		t.Fatalf("start preview: %v", err)
	}
	var firstFrame preview.Frame
	waitForCondition(t, 3*time.Second, "first local frame", func() bool {
		f, ok := svc.hub.Latest()
		if ok {
			firstFrame = f
		}
		return ok && svc.PreviewStats().Frames >= 1
	})
	firstJPEG := append([]byte(nil), firstFrame.JPEG...)

	// Static screen must be skipped, not re-encoded every tick.
	waitForCondition(t, 3*time.Second, "static frames skipped", func() bool {
		return svc.PreviewStats().Skipped >= 3
	})
	if st := svc.PreviewStats(); st.Frames != 1 {
		t.Fatalf("static preview kept encoding: frames=%d", st.Frames)
	}

	// Small tile update with no local preview subscriber: stats advance but the
	// full local JPEG is not synthesized yet.
	cap.modify(func(img *image.RGBA) {
		fillRGBA(img, 10, 10, 14, 14, red)
	})
	waitForCondition(t, 3*time.Second, "tile update counted", func() bool {
		return svc.PreviewStats().Frames >= 2
	})
	if svc.hub.SubscriberCount() != 0 {
		t.Fatalf("unexpected local subscribers: %d", svc.hub.SubscriberCount())
	}
	latest, ok := svc.hub.Latest()
	if !ok || !bytes.Equal(latest.JPEG, firstJPEG) {
		t.Fatal("local preview synthesized a full frame while nobody was subscribed")
	}

	// Once a local viewer subscribes, the deferred tile frame is turned into a
	// complete JPEG even while the screen stays static.
	resp, err := httpGet(svc.PreviewURL())
	if err != nil {
		t.Fatalf("subscribe local preview: %v", err)
	}
	defer resp.Body.Close()
	waitForCondition(t, 2*time.Second, "local preview subscriber", func() bool {
		return svc.hub.SubscriberCount() > 0
	})
	var composed preview.Frame
	waitForCondition(t, 3*time.Second, "deferred full local frame", func() bool {
		f, ok := svc.hub.Latest()
		if !ok || bytes.Equal(f.JPEG, firstJPEG) {
			return false
		}
		composed = f
		return true
	})
	got, err := jpeg.Decode(bytes.NewReader(composed.JPEG))
	if err != nil {
		t.Fatalf("decode deferred local frame: %v", err)
	}
	r, g, b, _ := got.At(11, 11).RGBA()
	if r>>8 < 180 || g>>8 > 90 || b>>8 > 90 {
		t.Fatalf("deferred local frame pixel = %d,%d,%d, want red-ish", r>>8, g>>8, b>>8)
	}
}

// httpGet opens a streaming GET; the caller must close the response body to
// release the preview subscription.
func httpGet(u string) (*http.Response, error) {
	resp, err := http.Get(u)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("unexpected status: %s", resp.Status)
	}
	return resp, nil
}
