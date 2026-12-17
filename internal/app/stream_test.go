package app

import (
	"image"
	"image/color"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/mogu/remotedesk/internal/capture"
	"github.com/mogu/remotedesk/internal/input"
	"github.com/mogu/remotedesk/internal/preview"
	"github.com/mogu/remotedesk/internal/protocol"
)

// fakeCapturer produces a solid colour frame, so the whole capture → encode →
// broadcast → receive pipeline can run without a real display.
type fakeCapturer struct {
	w, h int
	n    int
	// monitors overrides the advertised list; mon1 is the size of the second
	// display so a test can tell which one is being captured.
	monitors []capture.Monitor
	mu       sync.Mutex
	lastID   int
}

func (f *fakeCapturer) Monitors() ([]capture.Monitor, error) {
	if len(f.monitors) > 0 {
		return f.monitors, nil
	}
	return []capture.Monitor{{ID: 0, Name: "fake", Width: f.w, Height: f.h, Primary: true}}, nil
}

func (f *fakeCapturer) Capture(monitorID int) (*capture.Frame, error) {
	f.mu.Lock()
	f.n++
	n := f.n
	f.lastID = monitorID
	monitors := append([]capture.Monitor(nil), f.monitors...)
	f.mu.Unlock()

	w, h := f.w, f.h
	if monitorID >= 0 && len(monitors) > 0 {
		for _, m := range monitors {
			if m.ID == monitorID {
				w, h = m.Width, m.Height
			}
		}
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	c := color.RGBA{R: uint8(n * 8), G: 40, B: 90, A: 255}
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = c.R, c.G, c.B, c.A
	}
	if monitorID < 0 {
		monitorID = 0
	}
	return &capture.Frame{MonitorID: monitorID, Image: img, TimestampNS: time.Now().UnixNano()}, nil
}

// setMonitors replaces the advertised display list.
func (f *fakeCapturer) setMonitors(list []capture.Monitor) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.monitors = list
}

// lastMonitor reports the monitor id of the most recent Capture call.
func (f *fakeCapturer) lastMonitor() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lastID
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

// fakeInjector records what the host applied.
type fakeInjector struct {
	mu       sync.Mutex
	got      []string
	sets     [][]input.Screen
	relative [][2]int
}

func (f *fakeInjector) SetScreens(s []input.Screen) {
	f.mu.Lock()
	f.sets = append(f.sets, s)
	f.mu.Unlock()
}

func (f *fakeInjector) Move(int, float64, float64) error { f.record("move"); return nil }
func (f *fakeInjector) Button(input.Button, bool) error  { f.record("button"); return nil }
func (f *fakeInjector) Wheel(int, int) error             { f.record("wheel"); return nil }
func (f *fakeInjector) Key(uint16, bool, uint32) error   { f.record("key"); return nil }

func (f *fakeInjector) MoveRelative(dx, dy int) error {
	f.mu.Lock()
	f.got = append(f.got, "relative")
	f.relative = append(f.relative, [2]int{dx, dy})
	f.mu.Unlock()
	return nil
}

func (f *fakeInjector) relativeDeltas() [][2]int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([][2]int(nil), f.relative...)
}

func (f *fakeInjector) record(kind string) {
	f.mu.Lock()
	f.got = append(f.got, kind)
	f.mu.Unlock()
}

func (f *fakeInjector) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.got)
}

func (f *fakeInjector) screensSet() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.sets)
}

// TestRemoteInputRoundTrip covers the whole control path: the viewer forwards a
// key press, the host applies it through its injector, and the monitor geometry
// that maps normalized coordinates is pushed before the first click.
func TestRemoteInputRoundTrip(t *testing.T) {
	hostSvc := newTestService(t)
	viewerSvc := newTestService(t)

	inj := &fakeInjector{}
	hostSvc.newInjector = func() (input.Injector, error) { return inj, nil }

	code, err := hostSvc.StartHost(0)
	if err != nil {
		t.Fatalf("start host: %v", err)
	}
	if inj.screensSet() == 0 {
		t.Fatal("host did not push monitor geometry to the injector")
	}
	if !hostSvc.Status().InputAvailable || !hostSvc.Status().InputEnabled {
		t.Fatalf("status = %+v", hostSvc.Status())
	}

	if err := viewerSvc.Connect(hostSvc.host.Addr().String(), code); err != nil {
		t.Fatalf("connect: %v", err)
	}

	if err := viewerSvc.SendInput(protocol.InputEvent{Kind: protocol.InputKey, KeyCode: 0x41, Down: true}); err != nil {
		t.Fatalf("send input: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && inj.count() == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	if inj.count() != 1 {
		t.Fatalf("injected %d events, want 1", inj.count())
	}

	// Disabling control stops injection without dropping the session.
	if err := hostSvc.SetInputEnabled(false); err != nil {
		t.Fatalf("disable input: %v", err)
	}
	if hostSvc.Status().InputEnabled {
		t.Fatal("status still reports input enabled")
	}
	_ = viewerSvc.SendInput(protocol.InputEvent{Kind: protocol.InputKey, KeyCode: 0x42, Down: true})
	time.Sleep(150 * time.Millisecond)
	if inj.count() != 1 {
		t.Fatalf("injected %d events while disabled", inj.count())
	}
	if !viewerSvc.Status().ViewerConnected {
		t.Fatal("disabling input must not drop the session")
	}
}

// TestRemoteRelativeInputRoundTrip covers protocol negotiation and the whole
// relative-mouse path: host capability, viewer tracking, and injection.
func TestRemoteRelativeInputRoundTrip(t *testing.T) {
	hostSvc := newTestService(t)
	viewerSvc := newTestService(t)

	inj := &fakeInjector{}
	hostSvc.newInjector = func() (input.Injector, error) { return inj, nil }

	code, err := hostSvc.StartHost(0)
	if err != nil {
		t.Fatalf("start host: %v", err)
	}
	if err := viewerSvc.Connect(hostSvc.host.Addr().String(), code); err != nil {
		t.Fatalf("connect: %v", err)
	}

	if !viewerSvc.RemoteStats().RelativeMouse {
		t.Fatal("host with injector did not advertise relative mouse")
	}
	v := viewerSvc.currentViewer()
	if v == nil || !v.Supports(protocol.CapRelativeMouse) {
		t.Fatal("viewer did not retain the host capability bits")
	}

	if err := viewerSvc.SendInput(protocol.InputEvent{Kind: protocol.InputMouseRelative, DeltaX: -17, DeltaY: 42}); err != nil {
		t.Fatalf("send relative input: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && len(inj.relativeDeltas()) == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	got := inj.relativeDeltas()
	if len(got) != 1 || got[0] != [2]int{-17, 42} {
		t.Fatalf("relative deltas = %v, want [[-17 42]]", got)
	}

	if err := viewerSvc.Disconnect(); err != nil {
		t.Fatalf("disconnect: %v", err)
	}
	if viewerSvc.RemoteStats().RelativeMouse {
		t.Fatal("RelativeMouse stayed true after disconnect")
	}
}

// TestRelativeMouseCapabilityRequiresInjector checks that a host without an
// injector does not advertise relative mouse support.
func TestRelativeMouseCapabilityRequiresInjector(t *testing.T) {
	hostSvc := newTestService(t)
	viewerSvc := newTestService(t)
	hostSvc.newInjector = func() (input.Injector, error) { return nil, input.ErrUnsupported }

	code, err := hostSvc.StartHost(0)
	if err != nil {
		t.Fatalf("start host: %v", err)
	}
	if err := viewerSvc.Connect(hostSvc.host.Addr().String(), code); err != nil {
		t.Fatalf("connect: %v", err)
	}

	if viewerSvc.RemoteStats().RelativeMouse {
		t.Fatal("host without injector advertised relative mouse")
	}
	if v := viewerSvc.currentViewer(); v == nil || v.Supports(protocol.CapRelativeMouse) {
		t.Fatal("viewer should not support relative mouse without host capability")
	}
}

// TestSendInputWithoutViewer guards the UI calling SendInput on a dead session.
func TestSendInputWithoutViewer(t *testing.T) {
	svc := newTestService(t)
	if err := svc.SendInput(protocol.InputEvent{Kind: protocol.InputKey, KeyCode: 1}); err == nil {
		t.Fatal("expected an error when not connected")
	}
}
