package app

import (
	"testing"
	"time"

	"github.com/mogu/remotedesk/internal/clipboard"
	"github.com/mogu/remotedesk/internal/preview"
)

// newClipboardService returns a service whose clipboard is an in-process fake,
// so clipboard sync can be tested without touching the real one.
func newClipboardService(t *testing.T) (*Service, *clipboard.Memory) {
	t.Helper()
	svc := NewService(preview.NewHub())
	svc.certDir = t.TempDir()
	mem := clipboard.NewMemory()
	svc.newClipboard = func() (clipboard.Clipboard, error) { return mem, nil }
	// Create the syncer now so it snapshots an empty clipboard; a syncer built
	// after text appears would record it as already known and never push it.
	svc.syncer()
	t.Cleanup(func() { _ = svc.ServiceShutdown() })
	return svc, mem
}

// waitFor polls cond until it holds, or fails the test after timeout.
func waitFor(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// TestClipboardSyncsBothWays connects two services and copies text on each
// side, checking that the other machine's clipboard ends up with it.
func TestClipboardSyncsBothWays(t *testing.T) {
	hostSvc, hostMem := newClipboardService(t)
	viewerSvc, viewerMem := newClipboardService(t)

	code, err := hostSvc.StartHost(0)
	if err != nil {
		t.Fatalf("start host: %v", err)
	}
	if err := viewerSvc.Connect(hostSvc.host.Addr().String(), code); err != nil {
		t.Fatalf("connect: %v", err)
	}

	// Viewer copies → host clipboard.
	viewerMem.Set("copied on the viewer")
	viewerSvc.syncer().Poll()
	waitFor(t, 3*time.Second, "host clipboard to receive viewer text", func() bool {
		return hostMem.Text() == "copied on the viewer"
	})

	// Host copies → viewer clipboard.
	hostMem.Set("copied on the host")
	hostSvc.syncer().Poll()
	waitFor(t, 3*time.Second, "viewer clipboard to receive host text", func() bool {
		return viewerMem.Text() == "copied on the host"
	})

	// Neither side may bounce the text back: each text was written exactly once
	// by the peer.
	waitFor(t, 2*time.Second, "no clipboard echo", func() bool {
		return hostMem.Writes() == 1 && viewerMem.Writes() == 1
	})
	time.Sleep(300 * time.Millisecond) // give a loop time to show up
	if got := hostMem.Writes(); got != 1 {
		t.Fatalf("host clipboard written %d times, want 1 (echo loop)", got)
	}
	if got := viewerMem.Writes(); got != 1 {
		t.Fatalf("viewer clipboard written %d times, want 1 (echo loop)", got)
	}
}

// TestClipboardDisabledStopsBothDirections checks that switching sync off keeps
// copied text local.
func TestClipboardDisabledStopsBothDirections(t *testing.T) {
	hostSvc, hostMem := newClipboardService(t)
	viewerSvc, viewerMem := newClipboardService(t)

	code, err := hostSvc.StartHost(0)
	if err != nil {
		t.Fatalf("start host: %v", err)
	}
	if err := viewerSvc.Connect(hostSvc.host.Addr().String(), code); err != nil {
		t.Fatalf("connect: %v", err)
	}

	if err := viewerSvc.SetClipboardEnabled(false); err != nil {
		t.Fatalf("disable: %v", err)
	}
	viewerMem.Set("secret")
	viewerSvc.syncer().Poll()

	// The host poll loop would copy it over within a tick; wait past that.
	time.Sleep(900 * time.Millisecond)
	if got := hostMem.Text(); got != "" {
		t.Fatalf("host clipboard = %q with sync disabled, want empty", got)
	}

	if err := viewerSvc.SetClipboardEnabled(true); err != nil {
		t.Fatalf("enable: %v", err)
	}
	waitFor(t, 3*time.Second, "text copied while enabled to arrive", func() bool {
		viewerMem.Set("after enabling")
		viewerSvc.syncer().Poll()
		return hostMem.Text() == "after enabling"
	})
}

// TestClipboardWithoutPeerIsLocalOnly makes sure a machine with nobody attached
// does not queue text for the next peer that shows up.
func TestClipboardWithoutPeerIsLocalOnly(t *testing.T) {
	hostSvc, hostMem := newClipboardService(t)
	viewerSvc, viewerMem := newClipboardService(t)

	hostMem.Set("stale before anyone connected")
	hostSvc.syncer().Poll()

	code, err := hostSvc.StartHost(0)
	if err != nil {
		t.Fatalf("start host: %v", err)
	}
	if err := viewerSvc.Connect(hostSvc.host.Addr().String(), code); err != nil {
		t.Fatalf("connect: %v", err)
	}

	time.Sleep(900 * time.Millisecond)
	if got := viewerMem.Text(); got != "" {
		t.Fatalf("viewer clipboard = %q, want empty (no replay of pre-connection text)", got)
	}
}
