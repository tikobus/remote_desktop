package viewer

import (
	"testing"

	"github.com/mogu/remotedesk/internal/protocol"
)

func TestViewerSupportsPeerCapability(t *testing.T) {
	caps := protocol.CapVideo | protocol.CapRelativeMouse
	v := &Viewer{peerCaps: caps}
	if v.PeerCapabilities() != caps {
		t.Fatalf("PeerCapabilities = %#x, want %#x", v.PeerCapabilities(), caps)
	}
	if !v.Supports(protocol.CapRelativeMouse) {
		t.Fatal("Supports(CapRelativeMouse) = false")
	}
	if v.Supports(protocol.CapClipboard) {
		t.Fatal("Supports(CapClipboard) = true for an unadvertised capability")
	}
}
