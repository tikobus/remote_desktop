// Package app exposes backend functionality to the Wails frontend as a service.
package app

import (
	"context"
	"fmt"
	"runtime"
	"sync"
	"time"

	"github.com/mogu/remotedesk/internal/auth"
	"github.com/mogu/remotedesk/internal/capture"
	"github.com/mogu/remotedesk/internal/config"
	"github.com/mogu/remotedesk/internal/encode"
	"github.com/mogu/remotedesk/internal/preview"
	"github.com/mogu/remotedesk/internal/session"
)

// Version is the application version, kept in sync with build/config.yml.
const Version = "0.1.0"

// PreviewPath is the path of the MJPEG stream on the loopback media server.
const PreviewPath = "/preview/stream"

// Status is a snapshot shown on the UI home screen.
type Status struct {
	Version          string         `json:"version"`
	Platform         string         `json:"platform"`
	Config           config.Config  `json:"config"`
	Sessions         []session.Info `json:"sessions"`
	CaptureAvailable bool           `json:"captureAvailable"`
	CaptureError     string         `json:"captureError"`
	PreviewURL       string         `json:"previewUrl"`
}

// PreviewOptions configures the local capture/encode loop.
type PreviewOptions struct {
	MonitorID int     `json:"monitorId"` // -1 = primary display
	Quality   int     `json:"quality"`   // JPEG quality, 1-100
	Scale     float64 `json:"scale"`     // 0 < scale <= 1
	TargetFPS int     `json:"targetFps"`
}

func (o PreviewOptions) normalized() PreviewOptions {
	if o.Quality <= 0 || o.Quality > 100 {
		o.Quality = 65
	}
	if o.Scale <= 0 {
		o.Scale = 1
	}
	if o.Scale > 1 {
		o.Scale = 1
	}
	if o.TargetFPS <= 0 {
		o.TargetFPS = 15
	}
	if o.TargetFPS > 60 {
		o.TargetFPS = 60
	}
	return o
}

// PreviewStats reports the health of the capture loop.
type PreviewStats struct {
	Running   bool    `json:"running"`
	MonitorID int     `json:"monitorId"`
	Width     int     `json:"width"`
	Height    int     `json:"height"`
	FPS       float64 `json:"fps"`
	CaptureMS float64 `json:"captureMs"`
	EncodeMS  float64 `json:"encodeMs"`
	Frames    uint64  `json:"frames"`
	LastBytes int     `json:"lastBytes"`
	LastError string  `json:"lastError"`
}

// Service is the single Wails service backing the UI.
type Service struct {
	mu  sync.RWMutex
	cfg config.Config
	mgr *session.Manager
	hub *preview.Hub
	// media is the loopback HTTP server that streams frames to the webview.
	// The Wails asset server cannot stream (it buffers whole responses), so
	// frames go out on their own listener instead.
	media    *preview.Server
	mediaErr error

	captureOnce sync.Once
	capturer    capture.Capturer
	captureErr  error

	pvMu     sync.Mutex
	pvCancel context.CancelFunc
	pvDone   chan struct{}
	pvStats  PreviewStats
}

// NewService constructs the Wails service. Passing a nil hub creates a private
// one, which is what tests do.
func NewService(hub *preview.Hub) *Service {
	if hub == nil {
		hub = preview.NewHub()
	}
	s := &Service{
		cfg: config.Default(),
		mgr: session.NewManager(),
		hub: hub,
	}
	s.media, s.mediaErr = preview.NewServer(hub)
	return s
}

// PreviewURL is the absolute MJPEG URL the UI should use as an <img> source,
// or "" when the media server could not start.
func (s *Service) PreviewURL() string {
	if s.media == nil {
		return ""
	}
	return s.media.StreamURL()
}

// Status returns the current application state.
func (s *Service) Status() Status {
	s.mu.RLock()
	cfg := s.cfg
	s.mu.RUnlock()

	c := s.capturerInstance()
	errMsg := ""
	if s.captureErr != nil {
		errMsg = s.captureErr.Error()
	}
	if s.media == nil && s.mediaErr != nil {
		if errMsg != "" {
			errMsg += "; "
		}
		errMsg += "media server: " + s.mediaErr.Error()
	}
	return Status{
		Version:          Version,
		Platform:         runtime.GOOS + "/" + runtime.GOARCH,
		Config:           cfg,
		Sessions:         s.mgr.List(),
		CaptureAvailable: c != nil,
		CaptureError:     errMsg,
		PreviewURL:       s.PreviewURL(),
	}
}

// GetConfig returns the current configuration.
func (s *Service) GetConfig() config.Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg
}

// SetConfig validates and stores a new configuration.
func (s *Service) SetConfig(c config.Config) error {
	if c.Port < 1 || c.Port > 65535 {
		return fmt.Errorf("port out of range: %d", c.Port)
	}
	if c.ListenAddr == "" {
		c.ListenAddr = "0.0.0.0"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cfg = c
	return nil
}

// GeneratePairingCode creates a fresh numeric pairing code and stores it.
func (s *Service) GeneratePairingCode(digits int) (string, error) {
	if digits == 0 {
		digits = 6
	}
	code, err := auth.GenerateCode(digits)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	s.cfg.PairingCode = code
	s.mu.Unlock()
	return code, nil
}

// ListMonitors enumerates the displays available for capture.
func (s *Service) ListMonitors() ([]capture.Monitor, error) {
	c := s.capturerInstance()
	if c == nil {
		return nil, s.captureError()
	}
	return c.Monitors()
}

// StartPreview begins capturing, encoding and publishing frames.
func (s *Service) StartPreview(opts PreviewOptions) error {
	c := s.capturerInstance()
	if c == nil {
		return s.captureError()
	}
	opts = opts.normalized()

	s.stopPreview()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})

	s.pvMu.Lock()
	s.pvCancel = cancel
	s.pvDone = done
	s.pvStats = PreviewStats{Running: true, MonitorID: opts.MonitorID}
	s.pvMu.Unlock()

	go s.previewLoop(ctx, done, c, opts)
	return nil
}

// StopPreview stops the capture loop. It is safe to call when not running.
func (s *Service) StopPreview() error {
	s.stopPreview()
	return nil
}

// PreviewStats returns a snapshot of the capture loop statistics.
func (s *Service) PreviewStats() PreviewStats {
	s.pvMu.Lock()
	defer s.pvMu.Unlock()
	return s.pvStats
}

func (s *Service) capturerInstance() capture.Capturer {
	s.captureOnce.Do(func() {
		s.capturer, s.captureErr = capture.New()
	})
	return s.capturer
}

func (s *Service) captureError() error {
	if s.captureErr != nil {
		return s.captureErr
	}
	return capture.ErrUnsupported
}

func (s *Service) stopPreview() {
	s.pvMu.Lock()
	cancel, done := s.pvCancel, s.pvDone
	s.pvCancel, s.pvDone = nil, nil
	s.pvMu.Unlock()

	if cancel == nil {
		return
	}
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
	}
	s.pvMu.Lock()
	s.pvStats.Running = false
	s.pvMu.Unlock()
}

func (s *Service) previewLoop(ctx context.Context, done chan struct{}, c capture.Capturer, opts PreviewOptions) {
	defer close(done)

	enc := encode.NewJPEG(opts.Quality, opts.Scale)
	interval := time.Second / time.Duration(opts.TargetFPS)

	var (
		frames   uint64       // frames published in the current reporting window
		window   = time.Now() // start of the current reporting window
		errDelay = 200 * time.Millisecond
	)

	// fail records the error and backs off; it reports whether the loop should
	// continue.
	fail := func(err error) bool {
		s.updateStats(func(st *PreviewStats) { st.LastError = err.Error() })
		select {
		case <-ctx.Done():
			return false
		case <-time.After(errDelay):
			return true
		}
	}

	for ctx.Err() == nil {
		frameStart := time.Now()
		frame, err := c.Capture(opts.MonitorID)
		captureDur := time.Since(frameStart)
		if err != nil {
			if !fail(err) {
				break
			}
			continue
		}
		res, err := enc.Encode(frame.Image)
		if err != nil {
			if !fail(err) {
				break
			}
			continue
		}
		encodeDur := time.Since(frameStart) - captureDur

		s.hub.Publish(preview.Frame{
			JPEG:        res.Data,
			Width:       res.Width,
			Height:      res.Height,
			TimestampNS: frame.TimestampNS,
		})
		frames++

		s.updateStats(func(st *PreviewStats) {
			st.Running = true
			st.MonitorID = frame.MonitorID
			st.Width = res.Width
			st.Height = res.Height
			st.CaptureMS = float64(captureDur.Microseconds()) / 1000
			st.EncodeMS = float64(encodeDur.Microseconds()) / 1000
			st.Frames++
			st.LastBytes = len(res.Data)
			st.LastError = ""
		})

		if elapsed := time.Since(window); elapsed >= time.Second {
			fps := float64(frames) / elapsed.Seconds()
			s.updateStats(func(st *PreviewStats) { st.FPS = fps })
			frames = 0
			window = time.Now()
		}

		if wait := interval - time.Since(frameStart); wait > 0 {
			select {
			case <-ctx.Done():
			case <-time.After(wait):
			}
		}
	}

	s.updateStats(func(st *PreviewStats) { st.Running = false })
}

func (s *Service) updateStats(fn func(*PreviewStats)) {
	s.pvMu.Lock()
	fn(&s.pvStats)
	s.pvMu.Unlock()
}

// ServiceShutdown implements application.ServiceShutdown.
func (s *Service) ServiceShutdown() error {
	s.stopPreview()
	if s.capturer != nil {
		_ = s.capturer.Close()
		s.capturer = nil
	}
	if s.media != nil {
		_ = s.media.Close()
		s.media = nil
	}
	return nil
}
