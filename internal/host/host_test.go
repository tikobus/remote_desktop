package host

import (
	"testing"
	"time"

	"github.com/mogu/remotedesk/internal/protocol"
	"github.com/mogu/remotedesk/internal/session"
	"github.com/mogu/remotedesk/internal/transport"
	"github.com/mogu/remotedesk/internal/viewer"
)

func newHost(t *testing.T, code string) (*Host, *session.Manager) {
	t.Helper()
	ident, err := transport.LoadOrCreateIdentity(t.TempDir())
	if err != nil {
		t.Fatalf("identity: %v", err)
	}
	mgr := session.NewManager()
	h, err := Start(Options{
		Version:      "test",
		DeviceName:   "host-pc",
		Platform:     "windows/amd64",
		Capabilities: protocol.CapVideo,
		Addr:         "127.0.0.1:0",
		Code:         code,
		Identity:     ident,
		Manager:      mgr,
	})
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
