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
