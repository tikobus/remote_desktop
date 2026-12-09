// Package session manages the lifecycle of host/viewer connections.
package session

import (
	"sync"
	"time"
)

// Role is the local capability of a node for a given session.
type Role int

const (
	RoleHost Role = iota
	RoleViewer
)

// State is the session lifecycle state.
type State int

const (
	StateIdle State = iota
	StateListening
	StateConnecting
	StateAuthenticating
	StateActive
	StateClosed
)

func (s State) String() string {
	switch s {
	case StateIdle:
		return "idle"
	case StateListening:
		return "listening"
	case StateConnecting:
		return "connecting"
	case StateAuthenticating:
		return "authenticating"
	case StateActive:
		return "active"
	case StateClosed:
		return "closed"
	default:
		return "unknown"
	}
}

// Info is a snapshot of a session for the UI.
type Info struct {
	ID           string    `json:"id"`
	Role         Role      `json:"role"`
	State        State     `json:"state"`
	Peer         string    `json:"peer"`
	PeerName     string    `json:"peerName"`
	PeerPlatform string    `json:"peerPlatform"`
	Fingerprint  string    `json:"fingerprint"`
	LatencyMS    int64     `json:"latencyMs"`
	StartedAt    time.Time `json:"startedAt"`
	Error        string    `json:"error,omitempty"`
}

// Manager tracks active sessions. It is safe for concurrent use.
type Manager struct {
	mu       sync.RWMutex
	sessions map[string]*Info
}

// NewManager returns an empty session manager.
func NewManager() *Manager {
	return &Manager{sessions: make(map[string]*Info)}
}

// Add registers a session.
func (m *Manager) Add(info Info) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sessions[info.ID] = &info
}

// Update mutates a session via fn if it exists.
func (m *Manager) Update(id string, fn func(*Info)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if info, ok := m.sessions[id]; ok {
		fn(info)
	}
}

// Remove deletes a session.
func (m *Manager) Remove(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.sessions, id)
}

// Get returns a copy of one session.
func (m *Manager) Get(id string) (Info, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	info, ok := m.sessions[id]
	if !ok {
		return Info{}, false
	}
	return *info, true
}

// List returns a snapshot of all sessions.
func (m *Manager) List() []Info {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Info, 0, len(m.sessions))
	for _, info := range m.sessions {
		out = append(out, *info)
	}
	return out
}
