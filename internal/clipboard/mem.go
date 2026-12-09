package clipboard

import "sync"

// Memory is an in-process Clipboard for tests. Sequence bumps on every write,
// including writes that set identical text, which is what Windows does too.
type Memory struct {
	mu     sync.Mutex
	seq    uint32
	text   string
	writes int
	// FailWrite, when set, makes WriteText return it.
	FailWrite error
}

// NewMemory returns an empty memory clipboard with a non-zero sequence.
func NewMemory() *Memory { return &Memory{seq: 1} }

// Set simulates the user copying text.
func (m *Memory) Set(text string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.text = text
	m.seq++
}

// Sequence returns the change counter.
func (m *Memory) Sequence() uint32 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.seq
}

// ReadText returns the stored text.
func (m *Memory) ReadText() (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.text == "" {
		return "", ErrEmpty
	}
	return m.text, nil
}

// WriteText replaces the text and bumps the sequence.
func (m *Memory) WriteText(text string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.FailWrite != nil {
		return m.FailWrite
	}
	if len(text) > MaxTextBytes {
		return ErrTooLarge
	}
	m.text = text
	m.seq++
	m.writes++
	return nil
}

// Writes reports how many writes succeeded.
func (m *Memory) Writes() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.writes
}

// Text returns the current text without error semantics.
func (m *Memory) Text() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.text
}
