package clipboard

import (
	"sync"
	"sync/atomic"
)

// Syncer bridges the local clipboard and the peer.
//
// Poll must be driven by a ticker; Apply is called when the peer sends text.
// Both run on different goroutines, so the sequence bookkeeping is mutex
// protected. Echo suppression works by remembering the text we just wrote: the
// resulting sequence change then reads back as identical and is dropped, which
// is what stops an A->B->A loop.
type Syncer struct {
	cb      Clipboard
	onLocal func(text string)

	mu       sync.Mutex
	lastSeq  uint32
	lastText string
	enabled  atomic.Bool

	pushed  atomic.Uint64
	applied atomic.Uint64
}

// NewSyncer returns a Syncer that reports local changes to onLocal.
//
// The current clipboard contents are recorded, not pushed: connecting to a
// machine must not silently overwrite its clipboard with whatever happened to
// be on ours.
func NewSyncer(cb Clipboard, onLocal func(text string)) *Syncer {
	s := &Syncer{cb: cb, onLocal: onLocal}
	s.enabled.Store(true)
	if cb != nil {
		s.lastSeq = cb.Sequence()
		if text, err := cb.ReadText(); err == nil {
			s.lastText = text
		}
	}
	return s
}

// SetEnabled turns sync on or off in both directions.
func (s *Syncer) SetEnabled(on bool) { s.enabled.Store(on) }

// Enabled reports whether sync is on.
func (s *Syncer) Enabled() bool { return s.enabled.Load() }

// Available reports whether this platform has a clipboard backend.
func (s *Syncer) Available() bool { return s != nil && s.cb != nil }

// Stats is a snapshot for the UI.
type Stats struct {
	Available bool `json:"available"`
	Enabled   bool `json:"enabled"`
	// Pushed counts local changes handed to the peer link (there may be no peer
	// attached; the push still happened).
	Pushed uint64 `json:"pushed"`
	// Applied counts texts received from the peer and written locally.
	Applied uint64 `json:"applied"`
}

// Stats returns the current counters.
func (s *Syncer) Stats() Stats {
	if s == nil {
		return Stats{}
	}
	return Stats{
		Available: s.cb != nil,
		Enabled:   s.enabled.Load(),
		Pushed:    s.pushed.Load(),
		Applied:   s.applied.Load(),
	}
}

// Poll checks for a local clipboard change and forwards it.
func (s *Syncer) Poll() {
	if s == nil || s.cb == nil {
		return
	}

	s.mu.Lock()
	seq := s.cb.Sequence()
	if seq == s.lastSeq {
		s.mu.Unlock()
		return
	}
	text, err := s.cb.ReadText()
	switch {
	case err == ErrLocked:
		// Transient: leave lastSeq alone so the next tick retries.
		s.mu.Unlock()
		return
	case err != nil || text == "":
		// No text (an image, or an empty clipboard): record and stay quiet.
		s.lastSeq, s.lastText = seq, ""
		s.mu.Unlock()
		return
	case len(text) > MaxTextBytes:
		s.lastSeq = seq
		s.mu.Unlock()
		return
	case text == s.lastText:
		s.lastSeq = seq
		s.mu.Unlock()
		return
	}
	changed := s.enabled.Load()
	s.lastSeq, s.lastText = seq, text
	s.mu.Unlock()

	if !changed {
		return
	}
	s.pushed.Add(1)
	if s.onLocal != nil {
		s.onLocal(text)
	}
}

// Apply writes text the peer sent to the local clipboard.
func (s *Syncer) Apply(text string) error {
	if s == nil || s.cb == nil || text == "" || !s.enabled.Load() {
		return nil
	}
	if len(text) > MaxTextBytes {
		return ErrTooLarge
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.cb.WriteText(text); err != nil {
		return err
	}
	// Remember both so the watcher does not bounce the text back.
	s.lastSeq, s.lastText = s.cb.Sequence(), text
	s.applied.Add(1)
	return nil
}
