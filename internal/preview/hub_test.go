package preview

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

var testJPEG = []byte{0xFF, 0xD8, 0x01, 0x02, 0xFF, 0xD9}

func TestFrameHandler(t *testing.T) {
	h := NewHub()

	rec := httptest.NewRecorder()
	FrameHandler(h).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/preview/frame.jpg", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("empty hub: status = %d, want 503", rec.Code)
	}

	h.Publish(Frame{JPEG: testJPEG, Width: 2, Height: 3})
	rec = httptest.NewRecorder()
	FrameHandler(h).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/preview/frame.jpg", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); got != "image/jpeg" {
		t.Fatalf("content type = %q", got)
	}
	if got := rec.Body.Bytes(); string(got) != string(testJPEG) {
		t.Fatalf("body = % x, want % x", got, testJPEG)
	}
}

// Publish must copy the payload: encoders reuse their output buffer.
func TestPublishCopiesFrame(t *testing.T) {
	h := NewHub()
	buf := []byte{0xFF, 0xD8, 0xAA}
	h.Publish(Frame{JPEG: buf})
	buf[2] = 0xBB

	f, ok := h.Latest()
	if !ok {
		t.Fatal("Latest reported no frame")
	}
	if f.JPEG[2] != 0xAA {
		t.Fatalf("published frame aliases the caller buffer: % x", f.JPEG)
	}
}

func TestServeHTTPStreamsFrames(t *testing.T) {
	h := NewHub()
	h.Publish(Frame{JPEG: testJPEG, Width: 2, Height: 3})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req := httptest.NewRequest(http.MethodGet, "/preview/stream", nil).WithContext(ctx)
	rec := httptest.NewRecorder()

	done := make(chan struct{})
	go func() {
		defer close(done)
		h.ServeHTTP(rec, req)
	}()

	// A new subscriber immediately receives the latest frame; give the handler
	// a moment to write it, then shut the stream down.
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("ServeHTTP did not return after the client disconnected")
	}

	if got := rec.Header().Get("Content-Type"); !strings.HasPrefix(got, "multipart/x-mixed-replace") {
		t.Fatalf("content type = %q", got)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "--frame\r\nContent-Type: image/jpeg") {
		t.Fatalf("missing part header in body: %q", body)
	}
	if !strings.Contains(body, string(testJPEG)) {
		t.Fatalf("missing JPEG payload in body: %q", body)
	}
}

func TestSlowSubscriberKeepsLatestFrame(t *testing.T) {
	h := NewHub()
	for i := 0; i < 100; i++ {
		h.Publish(Frame{JPEG: []byte{0xFF, byte(i)}})
	}
	f, ok := h.Latest()
	if !ok {
		t.Fatal("Latest reported no frame")
	}
	if f.JPEG[1] != 99 {
		t.Fatalf("latest frame = %v, want the 100th", f.JPEG)
	}
}

// A real client over a real socket, mirroring how the UI consumes the stream.
func TestStreamOverHTTP(t *testing.T) {
	h := NewHub()
	srv := httptest.NewServer(h)
	defer srv.Close()

	h.Publish(Frame{JPEG: testJPEG, Width: 2, Height: 3})

	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()

	buf := make([]byte, 128)
	_ = resp.Body.(io.Reader)
	n, err := resp.Body.Read(buf[:64])
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !strings.Contains(string(buf[:n]), "--frame") {
		t.Fatalf("unexpected stream prefix: %q", string(buf[:n]))
	}
}
