package protocol

import "encoding/json"

// Capability bit flags advertised during the handshake.
const (
	CapVideo     uint32 = 1 << iota // host can stream video
	CapInput                        // host can inject input
	CapClipboard                    // clipboard sync
	CapFile                         // file transfer
	CapMultiMon                     // multiple monitors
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

// VideoFrameHeader precedes raw encoded frame bytes in a MsgVideoFrame payload.
// Layout: [header JSON length u32][header JSON][encoded bytes].
type VideoFrameHeader struct {
	MonitorID   int    `json:"monitorId"`
	Codec       string `json:"codec"` // "jpeg", "webp", "h264"...
	Width       int    `json:"width"`
	Height      int    `json:"height"`
	TimestampNS int64  `json:"timestampNs"`
	KeyFrame    bool   `json:"keyFrame"`
}

// InputKind enumerates remote input event kinds.
type InputKind uint8

const (
	InputMouseMove InputKind = iota + 1
	InputMouseButton
	InputMouseWheel
	InputKey
)

// InputEvent is a single normalized input action.
// X and Y are normalized to [0,1] relative to the target monitor.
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
	Seq     uint64    `json:"seq,omitempty"`
}

// EncodeJSON marshals a control message payload.
func EncodeJSON(v any) ([]byte, error) { return json.Marshal(v) }

// DecodeJSON unmarshals a control message payload.
func DecodeJSON(b []byte, v any) error { return json.Unmarshal(b, v) }
