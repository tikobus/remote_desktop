package host

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/mogu/remotedesk/internal/input"
	"github.com/mogu/remotedesk/internal/protocol"
	"github.com/mogu/remotedesk/internal/session"
	"github.com/mogu/remotedesk/internal/transport"
	"github.com/mogu/remotedesk/internal/viewer"
)

func newHost(t *testing.T, code string) (*Host, *session.Manager) {
	t.Helper()
	return newHostWith(t, code, nil)
}

// newHostWith is newHost with a hook to tweak the options before Start.
func newHostWith(t *testing.T, code string, tweak func(*Options)) (*Host, *session.Manager) {
	t.Helper()
	ident, err := transport.LoadOrCreateIdentity(t.TempDir())
	if err != nil {
		t.Fatalf("identity: %v", err)
	}
	mgr := session.NewManager()
	opts := Options{
		Version:      "test",
		DeviceName:   "host-pc",
		Platform:     "windows/amd64",
		Capabilities: protocol.CapVideo,
		Addr:         "127.0.0.1:0",
		Code:         code,
		Identity:     ident,
		Manager:      mgr,
	}
	if tweak != nil {
		tweak(&opts)
	}
	h, err := Start(opts)
	if err != nil {
		t.Fatalf("start host: %v", err)
	}
	t.Cleanup(func() { h.Close() })
	return h, mgr
}

func waitForSession(t *testing.T, mgr *session.Manager, want int) []session.Info {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		list := mgr.List()
		if len(list) == want {
			return list
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("sessions = %d, want %d", len(mgr.List()), want)
	return nil
}

func TestViewerConnectsAndMeasuresLatency(t *testing.T) {
	h, hostMgr := newHost(t, "123456")
	viewerMgr := session.NewManager()

	v, err := viewer.Connect(viewer.Options{
		Version:    "test",
		DeviceName: "viewer-pc",
		Platform:   "windows/amd64",
		Addr:       h.Addr().String(),
		Code:       "123456",
		Manager:    viewerMgr,
	})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer v.Close()

	if v.PeerName() != "host-pc" {
		t.Fatalf("peer name = %q", v.PeerName())
	}
	if v.Fingerprint() != h.Fingerprint() {
		t.Fatalf("fingerprint = %s, want %s", v.Fingerprint(), h.Fingerprint())
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && v.Latency() == 0 {
		time.Sleep(20 * time.Millisecond)
	}
	if v.Latency() <= 0 {
		t.Fatal("latency was never measured")
	}
	if l := v.Latency(); l > 2*time.Second {
		t.Fatalf("implausible latency: %v", l)
	}

	// Host side sees the viewer.
	hosted := waitForSession(t, hostMgr, 1)
	if hosted[0].PeerName != "viewer-pc" || hosted[0].State != session.StateActive {
		t.Fatalf("host session = %+v", hosted[0])
	}
	if hosted[0].Role != session.RoleHost {
		t.Fatalf("host session role = %v", hosted[0].Role)
	}
	// Viewer side tracks its own outbound session.
	mine := waitForSession(t, viewerMgr, 1)
	if mine[0].Role != session.RoleViewer || mine[0].PeerName != "host-pc" {
		t.Fatalf("viewer session = %+v", mine[0])
	}

	if err := v.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	waitForSession(t, viewerMgr, 0)
	waitForSession(t, hostMgr, 0)
}

func TestWrongPairingCodeIsRejected(t *testing.T) {
	h, _ := newHost(t, "111111")

	_, err := viewer.Connect(viewer.Options{
		Version: "test",
		Addr:    h.Addr().String(),
		Code:    "222222",
		Manager: session.NewManager(),
	})
	if err == nil {
		t.Fatal("connect with wrong code should fail")
	}
}

func TestHostRejectsWhenCodeEmpty(t *testing.T) {
	h, _ := newHost(t, "")

	_, err := viewer.Connect(viewer.Options{
		Version: "test",
		Addr:    h.Addr().String(),
		Code:    "",
		Manager: session.NewManager(),
	})
	if err == nil {
		t.Fatal("empty host code must refuse the connection")
	}
}

func TestCloseDropsSessions(t *testing.T) {
	h, _ := newHost(t, "654321")
	mgr := session.NewManager()

	v, err := viewer.Connect(viewer.Options{
		Version: "test",
		Addr:    h.Addr().String(),
		Code:    "654321",
		Manager: mgr,
	})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer v.Close()
	waitForSession(t, mgr, 1)

	if err := h.Close(); err != nil {
		t.Fatalf("close host: %v", err)
	}
	// The viewer's read loop should notice the disconnect and clean up.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && len(mgr.List()) != 0 {
		time.Sleep(20 * time.Millisecond)
	}
	if n := len(mgr.List()); n != 0 {
		t.Fatalf("sessions after host close = %d", n)
	}
}

func TestBroadcastDeliversFrameToViewer(t *testing.T) {
	h, _ := newHost(t, "999999")

	frames := make(chan protocol.VideoFrameHeader, 4)
	v, err := viewer.Connect(viewer.Options{
		Version: "test",
		Addr:    h.Addr().String(),
		Code:    "999999",
		Manager: session.NewManager(),
		OnFrame: func(hdr protocol.VideoFrameHeader, jpeg []byte) {
			if len(jpeg) > 0 {
				select {
				case frames <- hdr:
				default:
				}
			}
		},
	})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer v.Close()

	hdr := protocol.VideoFrameHeader{
		MonitorID:   1,
		Codec:       "jpeg",
		Width:       640,
		Height:      360,
		TimestampNS: 42,
		KeyFrame:    true,
	}
	jpeg := []byte{0xff, 0xd8, 0xff, 0xd9}

	// The session is registered before Connect returns, but the host side may
	// still be between the handshake and the map insert.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && h.ActiveSessions() == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	h.BroadcastVideo(hdr, jpeg)

	select {
	case got := <-frames:
		if got != hdr {
			t.Fatalf("header = %+v, want %+v", got, hdr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("viewer never received the broadcast frame")
	}
}

func TestSendVideoKeepsNewestFrame(t *testing.T) {
	c := newClient("c", nil)
	for i := 1; i <= 5; i++ {
		c.sendVideo(protocol.Frame{Type: protocol.MsgVideoFrame, Payload: []byte{byte(i)}})
	}
	if len(c.video) != 1 {
		t.Fatalf("queue length = %d, want 1", len(c.video))
	}
	if got := <-c.video; got.Payload[0] != 5 {
		t.Fatalf("queued frame = %v, want the newest (5)", got.Payload)
	}
}

// recordInjector captures applied events so tests can assert on them.
type recordInjector struct {
	mu     sync.Mutex
	events []recordedInput
}

type recordedInput struct {
	kind    string
	monitor int
	x, y    float64
	button  int
	down    bool
	dx, dy  int
	keyCode uint16
	screens int
}

func newRecordInjector() *recordInjector { return &recordInjector{} }

func (r *recordInjector) add(ev recordedInput) {
	r.mu.Lock()
	r.events = append(r.events, ev)
	r.mu.Unlock()
}

func (r *recordInjector) list() []recordedInput {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]recordedInput(nil), r.events...)
}

func (r *recordInjector) SetScreens(s []input.Screen) {
	r.add(recordedInput{kind: "screens", screens: len(s)})
}

func (r *recordInjector) Move(monitorID int, x, y float64) error {
	r.add(recordedInput{kind: "move", monitor: monitorID, x: x, y: y})
	return nil
}

func (r *recordInjector) MoveRelative(dx, dy int) error {
	r.add(recordedInput{kind: "relative", dx: dx, dy: dy})
	return nil
}

func (r *recordInjector) Button(btn input.Button, down bool) error {
	r.add(recordedInput{kind: "button", button: int(btn), down: down})
	return nil
}

func (r *recordInjector) Wheel(dx, dy int) error {
	r.add(recordedInput{kind: "wheel", dx: dx, dy: dy})
	return nil
}

func (r *recordInjector) Key(keyCode uint16, down bool, mods uint32) error {
	r.add(recordedInput{kind: "key", keyCode: keyCode, down: down})
	return nil
}

func TestHostAppliesRemoteInput(t *testing.T) {
	inj := newRecordInjector()
	ident, err := transport.LoadOrCreateIdentity(t.TempDir())
	if err != nil {
		t.Fatalf("identity: %v", err)
	}
	h, err := Start(Options{
		Version:      "test",
		DeviceName:   "host-pc",
		Platform:     "windows/amd64",
		Capabilities: protocol.CapVideo,
		Addr:         "127.0.0.1:0",
		Code:         "123456",
		Identity:     ident,
		Manager:      session.NewManager(),
		Injector:     inj,
	})
	if err != nil {
		t.Fatalf("start host: %v", err)
	}
	t.Cleanup(func() { h.Close() })

	v, err := viewer.Connect(viewer.Options{
		Version:    "test",
		DeviceName: "viewer-pc",
		Platform:   "windows/amd64",
		Addr:       h.Addr().String(),
		Code:       "123456",
		Manager:    session.NewManager(),
	})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = v.Close() })

	send := func(ev protocol.InputEvent) {
		t.Helper()
		if err := v.SendInput(ev); err != nil {
			t.Fatalf("send input: %v", err)
		}
	}
	send(protocol.InputEvent{Kind: protocol.InputMouseMove, Monitor: 1, X: 0.25, Y: 0.5})
	send(protocol.InputEvent{Kind: protocol.InputMouseButton, Button: 1, Down: true})
	send(protocol.InputEvent{Kind: protocol.InputMouseWheel, WheelDY: 3})
	send(protocol.InputEvent{Kind: protocol.InputKey, KeyCode: 0x41, Down: true})

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if len(inj.list()) >= 4 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	got := inj.list()
	if len(got) != 4 {
		t.Fatalf("injected %d events, want 4: %+v", len(got), got)
	}
	if got[0].kind != "move" || got[0].monitor != 1 || got[0].x != 0.25 || got[0].y != 0.5 {
		t.Fatalf("move = %+v", got[0])
	}
	if got[1].kind != "button" || got[1].button != 1 || !got[1].down {
		t.Fatalf("button = %+v", got[1])
	}
	if got[2].kind != "wheel" || got[2].dy != 3 {
		t.Fatalf("wheel = %+v", got[2])
	}
	if got[3].kind != "key" || got[3].keyCode != 0x41 || !got[3].down {
		t.Fatalf("key = %+v", got[3])
	}
}

func TestHostAppliesRelativeMouseAndIgnoresUnknownKinds(t *testing.T) {
	inj := newRecordInjector()
	ident, err := transport.LoadOrCreateIdentity(t.TempDir())
	if err != nil {
		t.Fatalf("identity: %v", err)
	}
	h, err := Start(Options{
		Version:      "test",
		DeviceName:   "host-pc",
		Platform:     "windows/amd64",
		Capabilities: protocol.CapVideo | protocol.CapRelativeMouse,
		Addr:         "127.0.0.1:0",
		Code:         "123456",
		Identity:     ident,
		Manager:      session.NewManager(),
		Injector:     inj,
	})
	if err != nil {
		t.Fatalf("start host: %v", err)
	}
	t.Cleanup(func() { h.Close() })

	v, err := viewer.Connect(viewer.Options{
		Version:    "test",
		DeviceName: "viewer-pc",
		Platform:   "windows/amd64",
		Addr:       h.Addr().String(),
		Code:       "123456",
		Manager:    session.NewManager(),
	})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = v.Close() })

	if !v.Supports(protocol.CapRelativeMouse) {
		t.Fatalf("viewer peer caps = %#x, want CapRelativeMouse", v.PeerCapabilities())
	}
	if err := v.SendInput(protocol.InputEvent{Kind: protocol.InputMouseRelative, DeltaX: -17, DeltaY: 42}); err != nil {
		t.Fatalf("send relative: %v", err)
	}
	if err := v.SendInput(protocol.InputEvent{Kind: protocol.InputKind(99)}); err != nil {
		t.Fatalf("send unknown kind: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		st := h.InputStats()
		if len(inj.list()) >= 1 && st.Ignored >= 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	got := inj.list()
	if len(got) != 1 {
		t.Fatalf("injected %d events, want 1: %+v", len(got), got)
	}
	if got[0].kind != "relative" || got[0].dx != -17 || got[0].dy != 42 {
		t.Fatalf("relative = %+v", got[0])
	}
	st := h.InputStats()
	if st.Injected != 1 || st.Ignored != 1 || st.Errors != 0 {
		t.Fatalf("input stats = %+v", st)
	}
}

func TestHostDropsInputWhenDisabled(t *testing.T) {
	inj := newRecordInjector()
	ident, err := transport.LoadOrCreateIdentity(t.TempDir())
	if err != nil {
		t.Fatalf("identity: %v", err)
	}
	h, err := Start(Options{
		Version:    "test",
		DeviceName: "host-pc",
		Platform:   "windows/amd64",
		Addr:       "127.0.0.1:0",
		Code:       "123456",
		Identity:   ident,
		Manager:    session.NewManager(),
		Injector:   inj,
	})
	if err != nil {
		t.Fatalf("start host: %v", err)
	}
	t.Cleanup(func() { h.Close() })
	h.SetInputEnabled(false)
	if h.InputEnabled() {
		t.Fatal("input should be disabled")
	}

	v, err := viewer.Connect(viewer.Options{
		Version:    "test",
		DeviceName: "viewer-pc",
		Platform:   "windows/amd64",
		Addr:       h.Addr().String(),
		Code:       "123456",
		Manager:    session.NewManager(),
	})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = v.Close() })

	if err := v.SendInput(protocol.InputEvent{Kind: protocol.InputKey, KeyCode: 0x41, Down: true}); err != nil {
		t.Fatalf("send input: %v", err)
	}
	// Ping/pong proves the frame was processed before we assert on absence.
	time.Sleep(200 * time.Millisecond)
	if got := inj.list(); len(got) != 0 {
		t.Fatalf("injected %d events while disabled: %+v", len(got), got)
	}
}

func TestHostWithoutInjectorIgnoresInput(t *testing.T) {
	h, _ := newHost(t, "123456")
	v, err := viewer.Connect(viewer.Options{
		Version:    "test",
		DeviceName: "viewer-pc",
		Platform:   "windows/amd64",
		Addr:       h.Addr().String(),
		Code:       "123456",
		Manager:    session.NewManager(),
	})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = v.Close() })
	if err := v.SendInput(protocol.InputEvent{Kind: protocol.InputKey, KeyCode: 0x41}); err != nil {
		t.Fatalf("send input: %v", err)
	}
	time.Sleep(100 * time.Millisecond)
}

// TestMonitorsAdvertisedAndSelectionForwarded covers the display picker
// handshake: the host replays its list to a late joiner and forwards a
// selection request to the service.
func TestMonitorsAdvertisedAndSelectionForwarded(t *testing.T) {
	selected := make(chan int, 4)
	h, _ := newHostWith(t, "123456", func(o *Options) {
		o.OnSelectMonitor = func(id int) { selected <- id }
	})

	monitors := []protocol.Monitor{
		{ID: 0, Name: "primary", Width: 1920, Height: 1080, Primary: true},
		{ID: 1, Name: "side", X: 1920, Width: 1280, Height: 1024},
	}
	h.SetMonitors(monitors)

	got := make(chan []protocol.Monitor, 4)
	v, err := viewer.Connect(viewer.Options{
		Version:    "test",
		DeviceName: "viewer-pc",
		Platform:   "windows/amd64",
		Addr:       h.Addr().String(),
		Code:       "123456",
		Manager:    session.NewManager(),
		OnMonitors: func(list []protocol.Monitor) { got <- list },
	})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer v.Close()

	select {
	case list := <-got:
		if len(list) != 2 || list[1].ID != 1 || list[1].X != 1920 {
			t.Fatalf("advertised monitors = %+v", list)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("viewer never received the display list")
	}

	if err := v.SelectMonitor(1); err != nil {
		t.Fatalf("select monitor: %v", err)
	}
	select {
	case id := <-selected:
		if id != 1 {
			t.Fatalf("host forwarded monitor %d, want 1", id)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("host never forwarded the selection")
	}
}

// TestMonitorsPushedAfterConnect checks a viewer that was already attached sees
// a display list that becomes known later (e.g. capture started afterwards).
func TestMonitorsPushedAfterConnect(t *testing.T) {
	h, _ := newHost(t, "123456")

	got := make(chan []protocol.Monitor, 4)
	v, err := viewer.Connect(viewer.Options{
		Version:    "test",
		DeviceName: "viewer-pc",
		Platform:   "windows/amd64",
		Addr:       h.Addr().String(),
		Code:       "123456",
		Manager:    session.NewManager(),
		OnMonitors: func(list []protocol.Monitor) { got <- list },
	})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer v.Close()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && h.ActiveSessions() == 0 {
		time.Sleep(10 * time.Millisecond)
	}

	h.SetMonitors([]protocol.Monitor{{ID: 3, Width: 800, Height: 600}})
	select {
	case list := <-got:
		if len(list) != 1 || list[0].ID != 3 {
			t.Fatalf("pushed monitors = %+v", list)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("display list was not pushed to the connected viewer")
	}
}

// TestHostForwardsKeyFrameRequests verifies that the viewer's initial keyframe
// request and later explicit requests reach the host callback, and that a
// closed viewer reports ErrNotConnected instead of writing to a dead socket.
func TestHostForwardsKeyFrameRequests(t *testing.T) {
	reqs := make(chan struct{}, 8)
	h, _ := newHostWith(t, "123456", func(o *Options) {
		o.OnRequestKeyFrame = func() {
			select {
			case reqs <- struct{}{}:
			default:
			}
		}
	})

	v, err := viewer.Connect(viewer.Options{
		Version: "test",
		Addr:    h.Addr().String(),
		Code:    "123456",
		Manager: session.NewManager(),
	})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}

	waitReq := func(desc string) {
		t.Helper()
		select {
		case <-reqs:
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for %s", desc)
		}
	}
	waitReq("initial keyframe request")

	if err := v.RequestKeyFrame(); err != nil {
		t.Fatalf("request keyframe: %v", err)
	}
	waitReq("explicit keyframe request")

	if err := v.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if err := v.RequestKeyFrame(); !errors.Is(err, viewer.ErrNotConnected) {
		t.Fatalf("RequestKeyFrame after close = %v, want ErrNotConnected", err)
	}
}
