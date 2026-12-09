package app

import (
	"image"
	"image/color"
	"net/http"
	"testing"
	"time"

	"github.com/mogu/remotedesk/internal/capture"
	"github.com/mogu/remotedesk/internal/preview"
	"github.com/mogu/remotedesk/internal/protocol"
)

// fakeCapturer produces a solid colour frame, so the whole capture → encode →
// broadcast → receive pipeline can run without a real display.
type fakeCapturer struct {
	w, h int
	n    int
}

func (f *fakeCapturer) Monitors() ([]capture.Monitor, error) {
	return []capture.Monitor{{ID: 0, Name: "fake", Width: f.w, Height: f.h, Primary: true}}, nil
}

func (f *fakeCapturer) Capture(int) (*capture.Frame, error) {
	f.n++
	img := image.NewRGBA(image.Rect(0, 0, f.w, f.h))
	c := color.RGBA{R: uint8(f.n * 8), G: 40, B: 90, A: 255}
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = c.R, c.G, c.B, c.A
	}
	return &capture.Frame{MonitorID: 0, Image: img, TimestampNS: time.Now().UnixNano()}, nil
}

func (f *fakeCapturer) Close() error { return nil }

// newTestService returns a service that captures from a fake display and stores
// its TLS identity in a temp dir.
func newTestService(t *testing.T) *Service {
	t.Helper()
	svc := NewService(preview.NewHub())
	svc.certDir = t.TempDir()
	svc.newCapturer = func() (capture.Capturer, error) {
		return &fakeCapturer{w: 64, h: 48}, nil
	}
	t.Cleanup(func() { _ = svc.ServiceShutdown() })
	return svc
}

// TestRemoteStreamEndToEnd wires two services together: the host streams frames
// from its fake display, the viewer receives them and publishes them to its own
// loopback MJPEG server.
func TestRemoteStreamEndToEnd(t *testing.T) {
	hostSvc := newTestService(t)
	viewerSvc := newTestService(t)

	code, err := hostSvc.StartHost(0)
	if err != nil {
		t.Fatalf("start host: %v", err)
	}
	hostAddr := hostSvc.host.Addr().String()

	if err := viewerSvc.Connect(hostAddr, code); err != nil {
		t.Fatalf("connect: %v", err)
	}

	// The host starts streaming on its own once a viewer is attached.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if st := hostSvc.PreviewStats(); st.Running && st.Frames > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if st := hostSvc.PreviewStats(); !st.Running || st.Frames == 0 {
		t.Fatalf("host did not auto-start streaming: %+v", st)
	}

	// Frames must reach the viewer's hub.
	deadline = time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if st := viewerSvc.RemoteStats(); st.Frames > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	st := viewerSvc.RemoteStats()
	if st.Frames == 0 {
		t.Fatalf("viewer received no frames: %+v", st)
	}
	if !st.Connected || st.Width != 64 || st.Height != 48 {
		t.Fatalf("remote stats = %+v", st)
	}

	// And they are served over the viewer's loopback media server.
	if u := viewerSvc.RemotePreviewURL(); u != "" {
		resp, err := http.Get(u)
		if err != nil {
			t.Fatalf("get remote stream: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("stream status = %d", resp.StatusCode)
		}
		if ct := resp.Header.Get("Content-Type"); ct != "multipart/x-mixed-replace; boundary=frame" {
			t.Fatalf("content type = %q", ct)
		}
	} else {
		t.Fatal("remote preview URL is empty")
	}

	// Disconnecting stops the host's implicit stream again.
	if err := viewerSvc.Disconnect(); err != nil {
		t.Fatalf("disconnect: %v", err)
	}
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if !hostSvc.PreviewStats().Running {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("host kept streaming after the last viewer left")
}

// TestBroadcastWithoutHostIsNoop makes sure the local preview does not depend on
// a running host.
func TestBroadcastWithoutHostIsNoop(t *testing.T) {
	svc := newTestService(t)
	svc.broadcastVideo(protocol.VideoFrameHeader{Width: 1}, []byte{1, 2, 3})
	if err := svc.StartPreview(PreviewOptions{}); err != nil {
		t.Fatalf("start preview: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if svc.PreviewStats().Frames > 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("preview produced no frames")
}

// TestRemoteFramePublishesLocally checks the viewer-side handler in isolation.
func TestRemoteFramePublishesLocally(t *testing.T) {
	svc := newTestService(t)

	hdr := protocol.VideoFrameHeader{Width: 320, Height: 200, TimestampNS: 7, MonitorID: 1}
	svc.onRemoteFrame(hdr, []byte{0xff, 0xd8, 0xff, 0xd9})

	st := svc.RemoteStats()
	if st.Frames != 1 || st.Width != 320 || st.Height != 200 || st.LastBytes != 4 {
		t.Fatalf("stats = %+v", st)
	}
	f, ok := svc.remoteHub.Latest()
	if !ok {
		t.Fatal("hub has no frame")
	}
	if f.Width != 320 || len(f.JPEG) != 4 {
		t.Fatalf("hub frame = %+v", f)
	}
}

// TestViewerClearsWhenHostStops ensures a host that disappears (no DISCONNECT,
// e.g. killed) does not leave the UI reporting a live session forever.
func TestViewerClearsWhenHostStops(t *testing.T) {
	hostSvc := newTestService(t)
	viewerSvc := newTestService(t)

	code, err := hostSvc.StartHost(0)
	if err != nil {
		t.Fatalf("start host: %v", err)
	}
	if err := viewerSvc.Connect(hostSvc.host.Addr().String(), code); err != nil {
		t.Fatalf("connect: %v", err)
	}
	if !viewerSvc.Status().ViewerConnected {
		t.Fatal("viewer should be connected")
	}

	if err := hostSvc.StopHost(); err != nil {
		t.Fatalf("stop host: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if !viewerSvc.Status().ViewerConnected {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("viewer still reports a connection after the host stopped")
}
