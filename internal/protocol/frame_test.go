package protocol

import (
	"bytes"
	"encoding/binary"
	"io"
	"testing"
)

func TestFrameRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	in := Frame{Type: MsgHello, Payload: []byte("hello")}
	if err := WriteFrame(&buf, in); err != nil {
		t.Fatalf("WriteFrame: %v", err)
	}

	out, err := ReadFrame(&buf)
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	if out.Type != in.Type {
		t.Fatalf("type = %v, want %v", out.Type, in.Type)
	}
	if !bytes.Equal(out.Payload, in.Payload) {
		t.Fatalf("payload = %q, want %q", out.Payload, in.Payload)
	}
}

func TestFrameEmptyPayload(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteFrame(&buf, Frame{Type: MsgPing}); err != nil {
		t.Fatalf("WriteFrame: %v", err)
	}
	out, err := ReadFrame(&buf)
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	if out.Type != MsgPing || len(out.Payload) != 0 {
		t.Fatalf("unexpected frame: %+v", out)
	}
}

func TestReadFrameTooLarge(t *testing.T) {
	var hdr [headerSize]byte
	binary.BigEndian.PutUint32(hdr[0:4], MaxFrameSize+1)
	hdr[4] = byte(MsgVideoFrame)

	_, err := ReadFrame(bytes.NewReader(hdr[:]))
	if err == nil {
		t.Fatal("expected error for oversized frame")
	}
}

func TestReadFrameTruncated(t *testing.T) {
	var buf bytes.Buffer
	_ = WriteFrame(&buf, Frame{Type: MsgHello, Payload: []byte("abc")})

	truncated := buf.Bytes()[:buf.Len()-1]
	_, err := ReadFrame(bytes.NewReader(truncated))
	if err != io.ErrUnexpectedEOF {
		t.Fatalf("err = %v, want %v", err, io.ErrUnexpectedEOF)
	}
}

func TestVideoFrameRoundTrip(t *testing.T) {
	h := VideoFrameHeader{
		MonitorID:   2,
		Codec:       "jpeg",
		Width:       1920,
		Height:      1080,
		TimestampNS: 123456789,
		KeyFrame:    true,
	}
	jpeg := []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10}

	payload, err := EncodeVideoFrame(h, jpeg)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	gotH, gotData, err := DecodeVideoFrame(payload)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if gotH != h {
		t.Fatalf("header = %+v, want %+v", gotH, h)
	}
	if !bytes.Equal(gotData, jpeg) {
		t.Fatalf("data = %v, want %v", gotData, jpeg)
	}
}

func TestDecodeVideoFrameRejectsShortPayload(t *testing.T) {
	if _, _, err := DecodeVideoFrame([]byte{0, 0}); err == nil {
		t.Fatal("expected an error for a 2-byte payload")
	}
	// Header length larger than the payload must not slice out of range.
	payload := []byte{0, 0, 0xff, 0xff, '{', '}'}
	if _, _, err := DecodeVideoFrame(payload); err == nil {
		t.Fatal("expected an error for an oversized header length")
	}
}
