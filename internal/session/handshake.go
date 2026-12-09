package session

import (
	"errors"
	"fmt"
	"time"

	"github.com/mogu/remotedesk/internal/auth"
	"github.com/mogu/remotedesk/internal/protocol"
	"github.com/mogu/remotedesk/internal/transport"
)

// HandshakeTimeout bounds the whole HELLO/AUTH exchange.
const HandshakeTimeout = 10 * time.Second

// ErrBadCode is returned when the viewer's pairing code does not match.
var ErrBadCode = errors.New("session: invalid pairing code")

// ErrRejected is returned when the host declined the connection.
var ErrRejected = errors.New("session: connection rejected by host")

// HandshakeResult describes the authenticated peer.
type HandshakeResult struct {
	PeerName     string
	PeerPlatform string
	PeerVersion  string
	PeerCaps     uint32
	// Fingerprint is the peer's TLS certificate fingerprint (hex SHA-256).
	Fingerprint string
}

// HostOptions configures the host side of the handshake.
type HostOptions struct {
	Version      string
	DeviceName   string
	Platform     string
	Capabilities uint32
	// Code is the pairing code the viewer must present.
	Code string
	// Approve, when set, is asked whether to accept the peer after the code
	// matched. A nil func accepts.
	Approve func(peer HandshakeResult) bool
}

// ViewerOptions configures the viewer side of the handshake.
type ViewerOptions struct {
	Version      string
	DeviceName   string
	Platform     string
	Capabilities uint32
	Code         string
}

// HostHandshake authenticates an inbound viewer.
//
//	viewer -> HELLO
//	host   -> HELLO_ACK (pairingRequired)
//	viewer -> AUTH_REQ (code)
//	host   -> AUTH_RESULT
func HostHandshake(c *transport.Conn, opts HostOptions) (HandshakeResult, error) {
	var res HandshakeResult

	_ = c.SetReadDeadline(time.Now().Add(HandshakeTimeout))
	defer c.SetReadDeadline(time.Time{})

	var hello protocol.Hello
	if err := c.ReadJSON(protocol.MsgHello, &hello); err != nil {
		return res, fmt.Errorf("session: read hello: %w", err)
	}
	res = HandshakeResult{
		PeerName:     hello.DeviceName,
		PeerPlatform: hello.Platform,
		PeerVersion:  hello.Version,
	}

	ack := protocol.HelloAck{
		Version:         opts.Version,
		DeviceName:      opts.DeviceName,
		Platform:        opts.Platform,
		Capabilities:    opts.Capabilities,
		PairingRequired: true,
	}
	if err := c.WriteJSON(protocol.MsgHelloAck, ack); err != nil {
		return res, fmt.Errorf("session: write hello ack: %w", err)
	}

	var req protocol.AuthReq
	if err := c.ReadJSON(protocol.MsgAuthReq, &req); err != nil {
		return res, fmt.Errorf("session: read auth: %w", err)
	}
	if !auth.Equal(req.Code, opts.Code) || opts.Code == "" {
		_ = c.WriteJSON(protocol.MsgAuthResult, protocol.AuthResult{OK: false, Reason: "invalid pairing code"})
		return res, ErrBadCode
	}
	if opts.Approve != nil && !opts.Approve(res) {
		_ = c.WriteJSON(protocol.MsgAuthResult, protocol.AuthResult{OK: false, Reason: "rejected by host"})
		return res, ErrRejected
	}
	if err := c.WriteJSON(protocol.MsgAuthResult, protocol.AuthResult{OK: true}); err != nil {
		return res, fmt.Errorf("session: write auth result: %w", err)
	}
	res.PeerCaps = hello.Capabilities
	return res, nil
}

// ViewerHandshake authenticates against a host.
func ViewerHandshake(c *transport.Conn, opts ViewerOptions) (HandshakeResult, error) {
	var res HandshakeResult

	_ = c.SetReadDeadline(time.Now().Add(HandshakeTimeout))
	defer c.SetReadDeadline(time.Time{})

	hello := protocol.Hello{
		Version:      opts.Version,
		DeviceName:   opts.DeviceName,
		Platform:     opts.Platform,
		Capabilities: opts.Capabilities,
	}
	if err := c.WriteJSON(protocol.MsgHello, hello); err != nil {
		return res, fmt.Errorf("session: write hello: %w", err)
	}

	var ack protocol.HelloAck
	if err := c.ReadJSON(protocol.MsgHelloAck, &ack); err != nil {
		return res, fmt.Errorf("session: read hello ack: %w", err)
	}
	res = HandshakeResult{
		PeerName:     ack.DeviceName,
		PeerPlatform: ack.Platform,
		PeerVersion:  ack.Version,
		PeerCaps:     ack.Capabilities,
	}
	if ack.PairingRequired && opts.Code == "" {
		return res, ErrBadCode
	}

	if err := c.WriteJSON(protocol.MsgAuthReq, protocol.AuthReq{Code: opts.Code, Device: opts.DeviceName}); err != nil {
		return res, fmt.Errorf("session: write auth: %w", err)
	}

	var result protocol.AuthResult
	if err := c.ReadJSON(protocol.MsgAuthResult, &result); err != nil {
		return res, fmt.Errorf("session: read auth result: %w", err)
	}
	if !result.OK {
		if result.Reason == "rejected by host" {
			return res, ErrRejected
		}
		return res, fmt.Errorf("%w: %s", ErrBadCode, result.Reason)
	}
	return res, nil
}
