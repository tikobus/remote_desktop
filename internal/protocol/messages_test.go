package protocol

import "testing"

func TestInputMouseRelativeRoundTrip(t *testing.T) {
	in := InputEvent{Kind: InputMouseRelative, DeltaX: -33, DeltaY: 21}
	b, err := EncodeJSON(in)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	var out InputEvent
	if err := DecodeJSON(b, &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out != in {
		t.Fatalf("round trip = %+v, want %+v", out, in)
	}
}

func TestOldInputEventStillDecodes(t *testing.T) {
	// A pre-relative-mouse viewer sends no delta fields.
	payload := []byte(`{"kind":1,"x":0.25,"y":0.5,"monitor":2}`)
	var ev InputEvent
	if err := DecodeJSON(payload, &ev); err != nil {
		t.Fatalf("decode old event: %v", err)
	}
	if ev.Kind != InputMouseMove || ev.X != 0.25 || ev.Y != 0.5 || ev.Monitor != 2 {
		t.Fatalf("decoded event = %+v", ev)
	}
	if ev.DeltaX != 0 || ev.DeltaY != 0 {
		t.Fatalf("delta fields should be zero: %+v", ev)
	}
}

func TestRelativeMouseProtocolValues(t *testing.T) {
	if InputMouseRelative != 5 {
		t.Fatalf("InputMouseRelative = %d, want 5", InputMouseRelative)
	}
	for _, tc := range []struct {
		name string
		got  uint32
		want uint32
	}{
		{"video", CapVideo, 1},
		{"input", CapInput, 2},
		{"clipboard", CapClipboard, 4},
		{"file", CapFile, 8},
		{"multimon", CapMultiMon, 16},
		{"relativeMouse", CapRelativeMouse, 32},
	} {
		if tc.got != tc.want {
			t.Errorf("%s capability = %d, want %d", tc.name, tc.got, tc.want)
		}
	}
}
