package preview

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"
)

// Server exposes the preview Hub over a loopback-only HTTP listener.
//
// It exists because the Wails asset server cannot stream on Windows: its
// response writer buffers the whole body in memory and only hands it to
// WebView2 when the handler returns, so an endless multipart response would
// never render. A separate listener on 127.0.0.1 sidesteps that limit and is
// also the shape the remote viewer will need in M3, where frames arrive over
// the network instead of from a local capturer.
type Server struct {
	hub     *Hub
	ln      net.Listener
	srv     *http.Server
	token   string
	baseURL string
}

// NewServer starts a loopback media server for hub. Both the port and the URL
// token are random, so other local processes cannot guess the stream URL.
func NewServer(hub *Hub) (*Server, error) {
	if hub == nil {
		hub = NewHub()
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("preview: listen on loopback: %w", err)
	}
	token, err := randomToken()
	if err != nil {
		_ = ln.Close()
		return nil, err
	}
	s := &Server{
		hub:     hub,
		ln:      ln,
		token:   token,
		baseURL: "http://" + ln.Addr().String(),
	}
	mux := http.NewServeMux()
	mux.Handle("/preview/"+token+"/stream", hub)
	mux.Handle("/preview/"+token+"/frame.jpg", FrameHandler(hub))
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "not found", http.StatusNotFound)
	})

	s.srv = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		// Serve returns ErrServerClosed on Close; nothing else to do with it.
		_ = s.srv.Serve(ln)
	}()
	return s, nil
}

func randomToken() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("preview: token: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}

// BaseURL is the loopback origin of the media server, e.g. http://127.0.0.1:51234.
func (s *Server) BaseURL() string { return s.baseURL }

// StreamURL is the MJPEG stream URL to use as an <img> source.
func (s *Server) StreamURL() string { return s.baseURL + "/preview/" + s.token + "/stream" }

// FrameURL serves only the latest frame as a single JPEG.
func (s *Server) FrameURL() string { return s.baseURL + "/preview/" + s.token + "/frame.jpg" }

// PathPrefix returns the tokenised path prefix, useful for logging.
func (s *Server) PathPrefix() string { return "/preview/" + s.token }

// Close stops the listener and any in-flight streams.
func (s *Server) Close() error {
	if s.srv == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := s.srv.Shutdown(ctx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
