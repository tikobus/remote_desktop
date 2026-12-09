package app

import (
	"testing"
	"time"

	"github.com/mogu/remotedesk/internal/capture"
)

// A second display with a different size, so tests can tell which one the host
// is capturing from the frame geometry alone.
func twoMonitors(base capture.Monitor) []capture.Monitor {
	return []capture.Monitor{
		base,
		{ID: 1, Name: "second", X: base.Width, Y: 0, Width: base.Width * 2, Height: base.Height * 2},
	}
}

// TestRemoteMonitorListReachesViewer checks the host advertises its displays
// over the session, so the viewer UI can build a picker.
func TestRemoteMonitorListReachesViewer(t *testing.T) {
	hostSvc := newTestService(t)
	viewerSvc := newTestService(t)

	fake := hostSvc.capturerInstance().(*fakeCapturer)
	fake.setMonitors(twoMonitors(capture.Monitor{ID: 0, Name: "primary", Width: 64, Height: 48, Primary: true}))

	code, err := hostSvc.StartHost(0)
	if err != nil {
		t.Fatalf("start host: %v", err)
	}
	if err := viewerSvc.Connect(hostSvc.host.Addr().String(), code); err != nil {
		t.Fatalf("connect: %v", err)
	}

	waitFor(t, 5*time.Second, "viewer to learn the host displays", func() bool {
		return len(viewerSvc.RemoteStats().Monitors) == 2
	})
	list := viewerSvc.RemoteStats().Monitors
	if list[0].ID != 0 || !list[0].Primary || list[1].ID != 1 || list[1].Width != 128 {
		t.Fatalf("monitor list = %+v", list)
	}
	if got := len(viewerSvc.Status().RemoteMonitors); got != 2 {
		t.Fatalf("Status().RemoteMonitors = %d entries, want 2", got)
	}
}

// TestViewerSwitchesHostMonitor walks the whole path: the viewer picks another
// display, the host restarts capture on it, and frames from it show up on the
// viewer.
func TestViewerSwitchesHostMonitor(t *testing.T) {
	hostSvc := newTestService(t)
	viewerSvc := newTestService(t)

	fake := hostSvc.capturerInstance().(*fakeCapturer)
	fake.setMonitors(twoMonitors(capture.Monitor{ID: 0, Name: "primary", Width: 64, Height: 48, Primary: true}))

	code, err := hostSvc.StartHost(0)
	if err != nil {
		t.Fatalf("start host: %v", err)
	}
	if err := viewerSvc.Connect(hostSvc.host.Addr().String(), code); err != nil {
		t.Fatalf("connect: %v", err)
	}

	waitFor(t, 5*time.Second, "the first stream frame", func() bool {
		return viewerSvc.RemoteStats().Frames > 0
	})
	if st := hostSvc.PreviewStats(); st.MonitorID != 0 {
		t.Fatalf("host streams monitor %d before any selection, want 0", st.MonitorID)
	}

	if err := viewerSvc.SelectRemoteMonitor(1); err != nil {
		t.Fatalf("select monitor: %v", err)
	}

	waitFor(t, 5*time.Second, "the host to capture monitor 1", func() bool {
		return hostSvc.PreviewStats().MonitorID == 1
	})
	waitFor(t, 5*time.Second, "frames from monitor 1 on the viewer", func() bool {
		st := viewerSvc.RemoteStats()
		return st.MonitorID == 1 && st.Width == 128 && st.Height == 96
	})

	// Local preview must follow along: it is the same capture loop.
	if st := hostSvc.PreviewStats(); st.Width != 128 || st.Height != 96 {
		t.Fatalf("host preview stats = %+v, want the second display geometry", st)
	}
	// Switching displays must not reset the negotiated quality/frame rate.
	hostSvc.pvMu.Lock()
	fps := hostSvc.lastPreview.TargetFPS
	hostSvc.pvMu.Unlock()
	if fps != 15 {
		t.Fatalf("target fps = %d after switching, want the default 15 preserved", fps)
	}
}

// TestMonitorSelectionRefusedWhenInputDisabled: an owner who froze remote
// control keeps control of what is being streamed too.
func TestMonitorSelectionRefusedWhenInputDisabled(t *testing.T) {
	hostSvc := newTestService(t)
	viewerSvc := newTestService(t)

	fake := hostSvc.capturerInstance().(*fakeCapturer)
	fake.setMonitors(twoMonitors(capture.Monitor{ID: 0, Name: "primary", Width: 64, Height: 48, Primary: true}))

	code, err := hostSvc.StartHost(0)
	if err != nil {
		t.Fatalf("start host: %v", err)
	}
	if err := viewerSvc.Connect(hostSvc.host.Addr().String(), code); err != nil {
		t.Fatalf("connect: %v", err)
	}
	waitFor(t, 5*time.Second, "the first stream frame", func() bool {
		return viewerSvc.RemoteStats().Frames > 0
	})

	if err := hostSvc.SetInputEnabled(false); err != nil {
		t.Fatalf("disable input: %v", err)
	}
	if err := viewerSvc.SelectRemoteMonitor(1); err != nil {
		t.Fatalf("select monitor: %v", err)
	}

	// Give the request time to arrive and be refused.
	time.Sleep(500 * time.Millisecond)
	if st := hostSvc.PreviewStats(); st.MonitorID != 0 {
		t.Fatalf("host switched to monitor %d with input disabled", st.MonitorID)
	}
	if got := fake.lastMonitor(); got != 0 {
		t.Fatalf("capturer asked for monitor %d, want 0", got)
	}
}

// TestSelectRemoteMonitorWithoutSession fails cleanly instead of panicking.
func TestSelectRemoteMonitorWithoutSession(t *testing.T) {
	svc := newTestService(t)
	if err := svc.SelectRemoteMonitor(1); err == nil {
		t.Fatal("expected an error when no host is connected")
	}
}

// TestSelectUnknownMonitorIsIgnored makes sure a bogus id cannot wedge the
// capture loop: the stream keeps running on the current display.
func TestSelectUnknownMonitorIsIgnored(t *testing.T) {
	svc := newTestService(t)
	svc.capturerInstance().(*fakeCapturer).setMonitors(twoMonitors(capture.Monitor{ID: 0, Width: 64, Height: 48, Primary: true}))

	if err := svc.StartPreview(PreviewOptions{}); err != nil {
		t.Fatalf("start preview: %v", err)
	}
	waitFor(t, 5*time.Second, "preview frames", func() bool { return svc.PreviewStats().Frames > 0 })

	svc.selectMonitor(9)

	if st := svc.PreviewStats(); !st.Running || st.MonitorID != 0 {
		t.Fatalf("preview stats = %+v after an unknown monitor id", st)
	}
}
