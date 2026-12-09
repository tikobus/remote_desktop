package preview

import (
	"bufio"
	"bytes"
	"net/http"
	"strings"
	"testing"
	"time"
)

func newTestHub(t *testing.T) (*Hub, *Server) {
	t.Helper()
	hub := NewHub()
	srv, err := NewServer(hub)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return hub, srv
}

func TestServerFrameEndpoint(t *testing.T) {
	hub, srv := newTestHub(t)

	resp, err := http.Get(srv.FrameURL())
	if err != nil {
		t.Fatalf("GET frame: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503 before any frame", resp.StatusCode)
	}

	hub.Publish(Frame{JPEG: []byte{0xff, 0xd8, 0xff, 0xd9}, Width: 8, Height: 4})

	resp, err = http.Get(srv.FrameURL())
	if err != nil {
		t.Fatalf("GET frame: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200 after a frame", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "image/jpeg" {
		t.Fatalf("content-type = %q, want image/jpeg", ct)
	}
}

func TestServerRejectsUnknownToken(t *testing.T) {
	_, srv := newTestHub(t)
	resp, err := http.Get(srv.BaseURL() + "/preview/not-the-token/stream")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 for a wrong token", resp.StatusCode)
	}
}

func TestServerStreamsMultipart(t *testing.T) {
	hub, srv := newTestHub(t)

	req, err := http.NewRequest(http.MethodGet, srv.StreamURL(), nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("stream request: %v", err)
	}
	defer resp.Body.Close()

	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "multipart/x-mixed-replace") {
		t.Fatalf("content-type = %q", ct)
	}

	// Wait for the handler to subscribe, then publish a frame.
	deadline := time.Now().Add(2 * time.Second)
	for hub.SubscriberCount() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	payload := []byte{0xff, 0xd8, 0xff, 0xd9}
	hub.Publish(Frame{JPEG: payload, Width: 1, Height: 1})

	r := bufio.NewReader(resp.Body)
	var buf []byte
	chunk := make([]byte, 1024)
	for time.Now().Before(deadline) {
		n, err := r.Read(chunk)
		buf = append(buf, chunk[:n]...)
		if bytes.Contains(buf, payload) {
			return
		}
		if err != nil {
			break
		}
	}
	t.Fatalf("stream did not deliver the published frame; got %d bytes", len(buf))
}
