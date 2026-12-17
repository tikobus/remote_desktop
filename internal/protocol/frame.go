// Package protocol defines the wire format shared by the host (server) and
// viewer (client) roles.
//
// A connection is a sequence of frames:
//
//	+----------+--------+-------------------+
//	| len (4B) | type   | payload (len B)   |
//	| big-end  | (1B)   |                   |
//	+----------+--------+-------------------+
//
// The payload encoding is per-message; control messages currently use JSON for
// readability, video payloads carry raw encoder bytes. This framing is kept
// independent of the payload codec so it can be swapped to protobuf later
// without touching the transport layer.
package protocol

import (
	"encoding/binary"
	"fmt"
	"io"
)

const (
	// MaxFrameSize caps a single frame payload at 64 MiB.
	MaxFrameSize = 64 << 20
	headerSize   = 5 // 4-byte length + 1-byte message type
)

// MessageType identifies the kind of payload carried by a frame.
type MessageType uint8

const (
	MsgHello MessageType = iota + 1
	MsgHelloAck
	MsgAuthReq
	MsgAuthResp
	MsgAuthResult
	MsgCapabilities
	MsgVideoFrame
	MsgInputEvent
	MsgClipboard
	MsgPing
	MsgPong
	MsgDisconnect
	MsgMonitors
	MsgSelectMonitor
	MsgRequestKeyFrame
)

func (t MessageType) String() string {
	switch t {
	case MsgHello:
		return "HELLO"
	case MsgHelloAck:
		return "HELLO_ACK"
	case MsgAuthReq:
		return "AUTH_REQ"
	case MsgAuthResp:
		return "AUTH_RESP"
	case MsgAuthResult:
		return "AUTH_RESULT"
	case MsgCapabilities:
		return "CAPABILITIES"
	case MsgVideoFrame:
		return "VIDEO_FRAME"
	case MsgInputEvent:
		return "INPUT_EVENT"
	case MsgClipboard:
		return "CLIPBOARD"
	case MsgPing:
		return "PING"
	case MsgPong:
		return "PONG"
	case MsgDisconnect:
		return "DISCONNECT"
	case MsgMonitors:
		return "MONITORS"
	case MsgSelectMonitor:
		return "SELECT_MONITOR"
	case MsgRequestKeyFrame:
		return "REQUEST_KEY_FRAME"
	default:
		return fmt.Sprintf("UNKNOWN(%d)", uint8(t))
	}
}

// Frame is a single protocol message on the wire.
type Frame struct {
	Type    MessageType
	Payload []byte
}

// WriteFrame serializes f to w.
func WriteFrame(w io.Writer, f Frame) error {
	if len(f.Payload) > MaxFrameSize-1 {
		return fmt.Errorf("protocol: payload too large: %d", len(f.Payload))
	}
	buf := make([]byte, headerSize+len(f.Payload))
	binary.BigEndian.PutUint32(buf[0:4], uint32(len(f.Payload)))
	buf[4] = byte(f.Type)
	copy(buf[headerSize:], f.Payload)
	_, err := w.Write(buf)
	return err
}

// ReadFrame reads and deserializes a single frame from r.
func ReadFrame(r io.Reader) (Frame, error) {
	var hdr [headerSize]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return Frame{}, err
	}
	n := binary.BigEndian.Uint32(hdr[0:4])
	if n > MaxFrameSize {
		return Frame{}, fmt.Errorf("protocol: frame too large: %d", n)
	}
	payload := make([]byte, n)
	if _, err := io.ReadFull(r, payload); err != nil {
		return Frame{}, err
	}
	return Frame{Type: MessageType(hdr[4]), Payload: payload}, nil
}
