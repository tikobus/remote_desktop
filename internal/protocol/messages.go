package protocol

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
)

// Capability bit flags advertised during the handshake.
const (
	CapVideo         uint32 = 1 << iota // host can stream video
	CapInput                            // host can inject input
	CapClipboard                        // clipboard sync
	CapFile                             // file transfer
	CapMultiMon                         // multiple monitors
	CapRelativeMouse                    // host can inject relative mouse motion
)

// Hello is sent by the viewer right after connecting.
type Hello struct {
	Version      string `json:"version"`
	DeviceName   string `json:"deviceName"`
	Platform     string `json:"platform"`
	Capabilities uint32 `json:"capabilities"`
}

// HelloAck is the host's reply to Hello.
type HelloAck struct {
	Version      string `json:"version"`
	DeviceName   string `json:"deviceName"`
	Platform     string `json:"platform"`
	Capabilities uint32 `json:"capabilities"`
	// PairingRequired tells the viewer an auth step is needed.
	PairingRequired bool `json:"pairingRequired"`
}

// AuthReq carries the viewer's credentials.
type AuthReq struct {
	Code   string `json:"code"`
	Device string `json:"device"`
}

// AuthResult reports the outcome of authentication.
type AuthResult struct {
	OK     bool   `json:"ok"`
	Reason string `json:"reason,omitempty"`
}

// Ping is a keepalive carrying the sender's clock so the peer can measure RTT.
type Ping struct {
	Seq         uint64 `json:"seq"`
	TimestampNS int64  `json:"timestampNs"`
}

// Pong echoes the Ping it answers unchanged.
type Pong struct {
	Seq         uint64 `json:"seq"`
	TimestampNS int64  `json:"timestampNs"`
}

// Disconnect tells the peer why a session ends.
type Disconnect struct {
	Reason string `json:"reason,omitempty"`
}

// Video frame codecs carried in VideoFrameHeader.Codec.
const (
	// CodecJPEG is one complete JPEG image in the payload.
	CodecJPEG = "jpeg"
	// CodecJPEGTiles is a set of JPEG tiles packed with PackTiles. It carries
	// only the regions that changed since an earlier frame.
	CodecJPEGTiles = "jpeg-tiles"
	// CodecIdle has an empty payload and tells the viewer no pixels changed.
	CodecIdle = "idle"
)

// VideoFrameHeader precedes raw encoded frame bytes in a MsgVideoFrame payload.
// Layout: [header JSON length u32][header JSON][encoded bytes].
type VideoFrameHeader struct {
	MonitorID   int    `json:"monitorId"`
	Codec       string `json:"codec"` // CodecJPEG, CodecJPEGTiles, CodecIdle, ...
	Width       int    `json:"width"`
	Height      int    `json:"height"`
	TimestampNS int64  `json:"timestampNs"`
	KeyFrame    bool   `json:"keyFrame"`
	Seq         uint64 `json:"seq,omitempty"`
}

// InputKind enumerates remote input event kinds.
type InputKind uint8

const (
	InputMouseMove InputKind = iota + 1
	InputMouseButton
	InputMouseWheel
	InputKey
	InputMouseRelative // signed relative delta, not normalized coordinates
)

// InputEvent is a single input action.
// For absolute mouse movement X and Y are normalized to [0,1] relative to the
// target monitor. For InputMouseRelative, DeltaX/DeltaY carry signed relative
// mouse motion instead: positive X is right, positive Y is down.
type InputEvent struct {
	Kind    InputKind `json:"kind"`
	X       float64   `json:"x,omitempty"`
	Y       float64   `json:"y,omitempty"`
	Button  int       `json:"button,omitempty"` // 0=left,1=right,2=middle
	Down    bool      `json:"down,omitempty"`
	WheelDX int       `json:"wheelDx,omitempty"`
	WheelDY int       `json:"wheelDy,omitempty"`
	KeyCode uint16    `json:"keyCode,omitempty"`
	Mods    uint32    `json:"mods,omitempty"`
	// DeltaX/DeltaY carry relative mouse motion for InputMouseRelative,
	// in mouse counts after viewer-side sensitivity scaling. Monitor is unused.
	DeltaX int32 `json:"deltaX,omitempty"`
	DeltaY int32 `json:"deltaY,omitempty"`
	// Monitor identifies which display the normalized coordinates refer to.
	Monitor int    `json:"monitor,omitempty"`
	Seq     uint64 `json:"seq,omitempty"`
}

// Clipboard carries text for clipboard sync. A frame with an empty Text is
// ignored: empty payloads are never interesting and would clear the peer's
// clipboard for no reason.
type Clipboard struct {
	Text string `json:"text"`
}

// Monitor describes one display on the host. Viewers use the geometry to pick a
// display and to know which one the frames belong to.
type Monitor struct {
	ID      int    `json:"id"`
	Name    string `json:"name"`
	X       int    `json:"x"`
	Y       int    `json:"y"`
	Width   int    `json:"width"`
	Height  int    `json:"height"`
	Primary bool   `json:"primary"`
}

// Monitors is the host's display list, sent on connect and whenever it changes.
type Monitors struct {
	Items []Monitor `json:"items"`
}

// SelectMonitor asks the host to stream a different display.
type SelectMonitor struct {
	MonitorID int `json:"monitorId"`
}

// EncodeVideoFrame builds a MsgVideoFrame payload: the header length, the JSON
// header, then the raw encoded frame. Keeping the JPEG outside the JSON avoids
// base64 and its 33% size penalty.
func EncodeVideoFrame(h VideoFrameHeader, data []byte) ([]byte, error) {
	hdr, err := json.Marshal(h)
	if err != nil {
		return nil, err
	}
	buf := make([]byte, 4+len(hdr)+len(data))
	binary.BigEndian.PutUint32(buf[0:4], uint32(len(hdr)))
	copy(buf[4:], hdr)
	copy(buf[4+len(hdr):], data)
	return buf, nil
}

// DecodeVideoFrame splits a MsgVideoFrame payload. The returned data aliases
// payload.
func DecodeVideoFrame(payload []byte) (VideoFrameHeader, []byte, error) {
	var h VideoFrameHeader
	if len(payload) < 4 {
		return h, nil, fmt.Errorf("protocol: video frame payload too short: %d", len(payload))
	}
	n := int(binary.BigEndian.Uint32(payload[0:4]))
	if n < 0 || 4+n > len(payload) {
		return h, nil, fmt.Errorf("protocol: video header length %d exceeds payload %d", n, len(payload))
	}
	if err := json.Unmarshal(payload[4:4+n], &h); err != nil {
		return h, nil, fmt.Errorf("protocol: decode video header: %w", err)
	}
	return h, payload[4+n:], nil
}

// EncodeJSON marshals a control message payload.
func EncodeJSON(v any) ([]byte, error) { return json.Marshal(v) }

// DecodeJSON unmarshals a control message payload.
func DecodeJSON(b []byte, v any) error { return json.Unmarshal(b, v) }
