// Package app exposes backend functionality to the Wails frontend as a service.
package app

import (
	"fmt"
	"runtime"
	"sync"

	"github.com/mogu/remotedesk/internal/auth"
	"github.com/mogu/remotedesk/internal/capture"
	"github.com/mogu/remotedesk/internal/config"
	"github.com/mogu/remotedesk/internal/session"
)

// Version is the application version, kept in sync with build/config.yml.
const Version = "0.1.0"

// Status is a snapshot shown on the UI home screen.
type Status struct {
	Version          string         `json:"version"`
	Platform         string         `json:"platform"`
	Config           config.Config  `json:"config"`
	Sessions         []session.Info `json:"sessions"`
	CaptureAvailable bool           `json:"captureAvailable"`
}

// Service is the single Wails service backing the UI.
type Service struct {
	mu  sync.RWMutex
	cfg config.Config
	mgr *session.Manager
}

// NewService constructs the Wails service.
func NewService() *Service {
	return &Service{
		cfg: config.Default(),
		mgr: session.NewManager(),
	}
}

// Status returns the current application state.
func (s *Service) Status() Status {
	s.mu.RLock()
	cfg := s.cfg
	s.mu.RUnlock()

	_, capErr := capture.New()
	return Status{
		Version:          Version,
		Platform:         runtime.GOOS + "/" + runtime.GOARCH,
		Config:           cfg,
		Sessions:         s.mgr.List(),
		CaptureAvailable: capErr == nil,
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
