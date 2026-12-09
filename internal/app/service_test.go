package app

import (
	"strings"
	"testing"
)

func TestPreviewOptionsNormalized(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   PreviewOptions
		want PreviewOptions
	}{
		{
			name: "defaults",
			in:   PreviewOptions{},
			want: PreviewOptions{MonitorID: 0, Quality: 65, Scale: 1, TargetFPS: 15},
		},
		{
			name: "clamps",
			in:   PreviewOptions{MonitorID: -1, Quality: 500, Scale: 4, TargetFPS: 500},
			want: PreviewOptions{MonitorID: -1, Quality: 65, Scale: 1, TargetFPS: 60},
		},
		{
			name: "keeps valid values",
			in:   PreviewOptions{MonitorID: 2, Quality: 55, Scale: 0.5, TargetFPS: 20},
			want: PreviewOptions{MonitorID: 2, Quality: 55, Scale: 0.5, TargetFPS: 20},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.in.normalized(); got != tc.want {
				t.Fatalf("normalized() = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestServiceStatsIdle(t *testing.T) {
	s := NewService(nil)
	if st := s.PreviewStats(); st.Running || st.Frames != 0 {
		t.Fatalf("idle stats = %+v, want zero value", st)
	}
	if err := s.StopPreview(); err != nil {
		t.Fatalf("StopPreview on idle service: %v", err)
	}
}

func TestServiceStatusPreviewURL(t *testing.T) {
	s := NewService(nil)
	t.Cleanup(func() { _ = s.ServiceShutdown() })

	st := s.Status()
	if !strings.HasPrefix(st.PreviewURL, "http://127.0.0.1:") {
		t.Fatalf("PreviewURL = %q, want loopback origin", st.PreviewURL)
	}
	// http://127.0.0.1:PORT/preview/<16 hex chars>/stream
	parts := strings.Split(strings.TrimPrefix(st.PreviewURL, "http://127.0.0.1:"), "/")
	if len(parts) != 4 || parts[1] != "preview" || parts[3] != "stream" || len(parts[2]) != 16 {
		t.Fatalf("PreviewURL = %q, want http://127.0.0.1:PORT/preview/<token>/stream", st.PreviewURL)
	}
	if st.CaptureError != "" && !st.CaptureAvailable {
		// Non-Windows hosts must report why capture is unavailable.
		if !strings.Contains(st.CaptureError, "unsupported") {
			t.Fatalf("CaptureError = %q, want unsupported diagnostic", st.CaptureError)
		}
	}
	if st.Version != Version {
		t.Fatalf("Version = %q, want %q", st.Version, Version)
	}
}

// TestHostViewerEndToEnd exercises the M2 path: one Service listens, another
// connects, and both report the session.
func TestHostViewerEndToEnd(t *testing.T) {
	hostSvc := NewService(nil)
	hostSvc.certDir = t.TempDir()
	viewerSvc := NewService(nil)
	viewerSvc.certDir = t.TempDir()
	t.Cleanup(func() {
		_ = viewerSvc.ServiceShutdown()
		_ = hostSvc.ServiceShutdown()
	})

	code, err := hostSvc.StartHost(0)
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	if len(code) != 6 {
		t.Fatalf("pairing code = %q, want 6 digits", code)
	}

	st := hostSvc.Status()
	if !st.HostRunning || st.HostAddr == "" {
		t.Fatalf("host not running: %+v", st)
	}
	if st.LocalFingerprint == "" {
		t.Fatal("host should expose its fingerprint")
	}

	if err := viewerSvc.Connect(st.HostAddr, "000000"); err == nil {
		t.Fatal("Connect with a wrong code must fail")
	}

	if err := viewerSvc.Connect(st.HostAddr, code); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	vst := viewerSvc.Status()
	if !vst.ViewerConnected {
		t.Fatalf("viewer not connected: %+v", vst)
	}
	if len(vst.Sessions) != 1 || vst.Sessions[0].Fingerprint != st.LocalFingerprint {
		t.Fatalf("viewer sessions = %+v", vst.Sessions)
	}

	if err := viewerSvc.Disconnect(); err != nil {
		t.Fatalf("Disconnect: %v", err)
	}
	if viewerSvc.Status().ViewerConnected {
		t.Fatal("viewer still connected after Disconnect")
	}

	if err := hostSvc.StopHost(); err != nil {
		t.Fatalf("StopHost: %v", err)
	}
	if hostSvc.Status().HostRunning {
		t.Fatal("host still running after StopHost")
	}
}

func TestStartHostTwiceReusesCode(t *testing.T) {
	s := NewService(nil)
	s.certDir = t.TempDir()
	t.Cleanup(func() { _ = s.ServiceShutdown() })

	first, err := s.StartHost(0)
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	second, err := s.StartHost(0)
	if err != nil {
		t.Fatalf("StartHost again: %v", err)
	}
	if first != second {
		t.Fatalf("second StartHost rotated the code: %q -> %q", first, second)
	}
}

func TestLANAddressesAreIPv4(t *testing.T) {
	for _, a := range NewService(nil).LANAddresses() {
		if strings.Contains(a, ":") {
			t.Fatalf("LANAddresses returned a non-IPv4 entry: %q", a)
		}
	}
}

func TestConnectRequiresAddress(t *testing.T) {
	s := NewService(nil)
	s.certDir = t.TempDir()
	t.Cleanup(func() { _ = s.ServiceShutdown() })

	if err := s.Connect("   ", "123456"); err == nil {
		t.Fatal("Connect with an empty address must fail")
	}
}

func TestGeneratePairingCodeRotatesLiveHost(t *testing.T) {
	s := NewService(nil)
	s.certDir = t.TempDir()
	t.Cleanup(func() { _ = s.ServiceShutdown() })

	if _, err := s.StartHost(0); err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	code, err := s.GeneratePairingCode(6)
	if err != nil {
		t.Fatalf("GeneratePairingCode: %v", err)
	}
	if code != s.GetPairingCode() {
		t.Fatalf("GetPairingCode = %q, want %q", s.GetPairingCode(), code)
	}
	if code != s.Status().PairingCode {
		t.Fatalf("Status.PairingCode = %q, want %q", s.Status().PairingCode, code)
	}
}
