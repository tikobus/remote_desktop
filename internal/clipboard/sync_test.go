package clipboard

import (
	"strings"
	"testing"
)

func TestNewSyncerRecordsExistingTextWithoutPushing(t *testing.T) {
	mem := NewMemory()
	mem.Set("already here")

	var pushed []string
	s := NewSyncer(mem, func(text string) { pushed = append(pushed, text) })
	s.Poll()

	if len(pushed) != 0 {
		t.Fatalf("existing clipboard pushed on start: %q", pushed)
	}
}

func TestSyncerPushesLocalChangeOnce(t *testing.T) {
	mem := NewMemory()
	var pushed []string
	s := NewSyncer(mem, func(text string) { pushed = append(pushed, text) })

	mem.Set("hello")
	s.Poll()
	s.Poll() // no change since the last poll

	if len(pushed) != 1 || pushed[0] != "hello" {
		t.Fatalf("pushed = %q, want one \"hello\"", pushed)
	}
}

func TestSyncerSkipsIdenticalText(t *testing.T) {
	mem := NewMemory()
	var pushed []string
	s := NewSyncer(mem, func(text string) { pushed = append(pushed, text) })

	mem.Set("same")
	s.Poll()
	// Copying the same text again bumps the sequence but is not new information.
	mem.Set("same")
	s.Poll()

	if len(pushed) != 1 {
		t.Fatalf("pushed %d times, want 1: %q", len(pushed), pushed)
	}
}

func TestSyncerIgnoresNonTextAndOversize(t *testing.T) {
	mem := NewMemory()
	var pushed []string
	s := NewSyncer(mem, func(text string) { pushed = append(pushed, text) })

	// An image on the clipboard shows up as a sequence change with no text.
	mem.Set("gone")
	mem.Set("")
	s.Poll()

	mem.Set(strings.Repeat("x", MaxTextBytes+1))
	s.Poll()

	if len(pushed) != 0 {
		t.Fatalf("pushed %d unexpected items: %q", len(pushed), pushed)
	}
}

func TestSyncerApplyWritesAndDoesNotEcho(t *testing.T) {
	mem := NewMemory()
	var pushed []string
	s := NewSyncer(mem, func(text string) { pushed = append(pushed, text) })

	if err := s.Apply("from peer"); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if got := mem.Text(); got != "from peer" {
		t.Fatalf("clipboard = %q, want %q", got, "from peer")
	}
	s.Poll()
	if len(pushed) != 0 {
		t.Fatalf("applied text was echoed back: %q", pushed)
	}
	if st := s.Stats(); st.Applied != 1 || st.Pushed != 0 {
		t.Fatalf("stats = %+v, want applied 1 pushed 0", st)
	}
}

func TestSyncerStopsSyncingWhenDisabled(t *testing.T) {
	mem := NewMemory()
	var pushed []string
	s := NewSyncer(mem, func(text string) { pushed = append(pushed, text) })

	s.SetEnabled(false)
	mem.Set("while off")
	s.Poll()
	if len(pushed) != 0 {
		t.Fatalf("pushed while disabled: %q", pushed)
	}
	if err := s.Apply("from peer"); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if got := mem.Text(); got != "while off" {
		t.Fatalf("apply wrote while disabled: %q", got)
	}

	// Re-enabling must not replay what was copied while sync was off.
	s.SetEnabled(true)
	s.Poll()
	if len(pushed) != 0 {
		t.Fatalf("replayed stale text after re-enable: %q", pushed)
	}
}

func TestSyncerWithoutBackendIsInert(t *testing.T) {
	s := NewSyncer(nil, func(string) { t.Fatal("onLocal called without a backend") })
	if s.Available() {
		t.Fatal("Available = true without a clipboard backend")
	}
	s.Poll()
	if err := s.Apply("x"); err != nil {
		t.Fatalf("Apply: %v", err)
	}
}
