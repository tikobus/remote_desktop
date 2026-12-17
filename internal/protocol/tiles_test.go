package protocol

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"
)

func TestPackUnpackTilesRoundTrip(t *testing.T) {
	tiles := []Tile{
		{X: 0, Y: 0, Width: 64, Height: 64},
		{X: 192, Y: 320, Width: 128, Height: 64},
		{X: 65535, Y: 0, Width: 65535, Height: 1},
	}
	parts := [][]byte{
		{0xFF, 0xD8, 1, 2, 3},
		[]byte("second-tile"),
		{9},
	}
	packed, err := PackTiles(tiles, parts)
	if err != nil {
		t.Fatalf("PackTiles: %v", err)
	}
	wantLen := 4 + len(tiles)*tileTableEntry + 5 + len("second-tile") + 1
	if len(packed) != wantLen {
		t.Fatalf("packed length = %d, want %d", len(packed), wantLen)
	}

	gotTiles, gotParts, err := UnpackTiles(packed)
	if err != nil {
		t.Fatalf("UnpackTiles: %v", err)
	}
	if len(gotTiles) != len(tiles) || len(gotParts) != len(parts) {
		t.Fatalf("counts = %d/%d, want %d/%d", len(gotTiles), len(gotParts), len(tiles), len(parts))
	}
	for i := range tiles {
		if gotTiles[i] != tiles[i] {
			t.Errorf("tile %d = %+v, want %+v", i, gotTiles[i], tiles[i])
		}
		if !bytes.Equal(gotParts[i], parts[i]) {
			t.Errorf("part %d = %x, want %x", i, gotParts[i], parts[i])
		}
	}
	// Unpacked parts alias the input buffer.
	orig := packed[len(packed)-1]
	packed[len(packed)-1] = 0xAB
	if gotParts[2][0] != 0xAB {
		t.Fatal("unpacked part does not alias the payload")
	}
	packed[len(packed)-1] = orig
}

func TestPackTilesRejectsInvalidInput(t *testing.T) {
	good := [][]byte{{1, 2, 3}}
	one := []Tile{{X: 0, Y: 0, Width: 8, Height: 8}}
	if _, err := PackTiles(nil, nil); err == nil {
		t.Fatal("expected error for empty tile list")
	}
	if _, err := PackTiles(one, nil); err == nil {
		t.Fatal("expected error for mismatched lengths")
	}
	if _, err := PackTiles(one, append(good, good...)); err == nil {
		t.Fatal("expected error for mismatched lengths")
	}
	if _, err := PackTiles([]Tile{{X: -1, Y: 0, Width: 8, Height: 8}}, good); err == nil {
		t.Fatal("expected error for negative x")
	}
	if _, err := PackTiles([]Tile{{X: 0, Y: -1, Width: 8, Height: 8}}, good); err == nil {
		t.Fatal("expected error for negative y")
	}
	if _, err := PackTiles([]Tile{{X: 0, Y: 0, Width: 0, Height: 8}}, good); err == nil {
		t.Fatal("expected error for zero width")
	}
	if _, err := PackTiles([]Tile{{X: 0, Y: 0, Width: 8, Height: 0}}, good); err == nil {
		t.Fatal("expected error for zero height")
	}
	if _, err := PackTiles([]Tile{{X: 65536, Y: 0, Width: 8, Height: 8}}, good); err == nil {
		t.Fatal("expected error for x exceeding uint16")
	}
	if _, err := PackTiles([]Tile{{X: 0, Y: 0, Width: 65536, Height: 8}}, good); err == nil {
		t.Fatal("expected error for width exceeding uint16")
	}
	if _, err := PackTiles(one, [][]byte{{}}); err == nil {
		t.Fatal("expected error for empty part")
	}

	// maxTilesPerFrame is accepted, one more is rejected.
	tiles := make([]Tile, maxTilesPerFrame)
	parts := make([][]byte, maxTilesPerFrame)
	for i := range tiles {
		tiles[i] = Tile{X: i, Y: 0, Width: 1, Height: 1}
		parts[i] = []byte{1}
	}
	if _, err := PackTiles(tiles, parts); err != nil {
		t.Fatalf("PackTiles at max tiles: %v", err)
	}
	if _, err := PackTiles(append(tiles, Tile{X: 0, Y: 0, Width: 1, Height: 1}), append(parts, []byte{1})); err == nil {
		t.Fatal("expected error above maxTilesPerFrame")
	}
}

func TestPackTilesRejectsOversizedPayload(t *testing.T) {
	// One part larger than MaxFrameSize must fail without allocating the output.
	big := make([]byte, MaxFrameSize)
	_, err := PackTiles([]Tile{{X: 0, Y: 0, Width: 1, Height: 1}}, [][]byte{big})
	if err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("err = %v, want payload too large", err)
	}
}

func TestUnpackTilesRejectsMalformedPayload(t *testing.T) {
	valid, err := PackTiles([]Tile{{X: 1, Y: 2, Width: 3, Height: 4}}, [][]byte{{9, 8, 7}})
	if err != nil {
		t.Fatalf("PackTiles: %v", err)
	}

	mutate := func(fn func([]byte) []byte) []byte {
		cp := append([]byte(nil), valid...)
		return fn(cp)
	}
	u32 := func(v uint32) []byte {
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], v)
		return b[:]
	}

	cases := map[string][]byte{
		"empty":              {},
		"short count":        {0, 0, 1},
		"zero count":         u32(0),
		"too many tiles":     u32(maxTilesPerFrame + 1),
		"truncated table":    append(u32(1), make([]byte, 4)...),
		"zero width":         mutate(func(b []byte) []byte { b[4+4] = 0; b[4+5] = 0; return b }),
		"zero height":        mutate(func(b []byte) []byte { b[4+6] = 0; b[4+7] = 0; return b }),
		"zero length":        mutate(func(b []byte) []byte { clear(b[4+8 : 4+12]); return b }),
		"length overruns":    mutate(func(b []byte) []byte { b[4+11] = 100; return b }),
		"truncated part":     valid[:len(valid)-1],
		"trailing bytes":     append(append([]byte(nil), valid...), 0x00),
		"short tile payload": {0, 0, 0, 0},
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			tiles, parts, err := UnpackTiles(data)
			if err == nil {
				t.Fatalf("UnpackTiles accepted malformed data: %+v %x", tiles, parts)
			}
		})
	}
}

func TestRequestKeyFrameMessage(t *testing.T) {
	if got := MsgRequestKeyFrame.String(); got != "REQUEST_KEY_FRAME" {
		t.Fatalf("String() = %q", got)
	}
	if MsgRequestKeyFrame == MsgSelectMonitor || MsgRequestKeyFrame == MsgMonitors {
		t.Fatal("MsgRequestKeyFrame collides with an existing message type")
	}
	var buf bytes.Buffer
	if err := WriteFrame(&buf, Frame{Type: MsgRequestKeyFrame, Payload: []byte("{}")}); err != nil {
		t.Fatalf("WriteFrame: %v", err)
	}
	f, err := ReadFrame(&buf)
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	if f.Type != MsgRequestKeyFrame || string(f.Payload) != "{}" {
		t.Fatalf("frame = %+v", f)
	}
}

func TestVideoFrameSeqRoundTrip(t *testing.T) {
	hdr := VideoFrameHeader{
		MonitorID: 2,
		Codec:     CodecJPEGTiles,
		Width:     1280,
		Height:    720,
		KeyFrame:  false,
		Seq:       42,
	}
	payload, err := EncodeVideoFrame(hdr, []byte{1, 2, 3})
	if err != nil {
		t.Fatalf("EncodeVideoFrame: %v", err)
	}
	got, data, err := DecodeVideoFrame(payload)
	if err != nil {
		t.Fatalf("DecodeVideoFrame: %v", err)
	}
	if got != hdr {
		t.Fatalf("header = %+v, want %+v", got, hdr)
	}
	if !bytes.Equal(data, []byte{1, 2, 3}) {
		t.Fatalf("data = %v", data)
	}

	for _, codec := range []string{CodecJPEG, CodecJPEGTiles, CodecIdle} {
		if codec == "" {
			t.Fatal("empty codec constant")
		}
	}
}
