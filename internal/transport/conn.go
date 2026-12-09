package transport

import (
	"errors"
	"net"
	"sync"
	"time"

	"github.com/mogu/remotedesk/internal/protocol"
)

// Conn is a framed protocol connection. Both roles write from several
// goroutines (keepalive, video, input), so writes are serialized: interleaved
// frames from two goroutines would corrupt the stream.
type Conn struct {
	nc net.Conn

	wmu sync.Mutex
}

func newConn(nc net.Conn) *Conn { return &Conn{nc: nc} }

// WriteFrame sends a single frame. It is safe for concurrent use.
func (c *Conn) WriteFrame(f protocol.Frame) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	return protocol.WriteFrame(c.nc, f)
}

// WriteJSON marshals v and sends it as a frame of the given type.
func (c *Conn) WriteJSON(t protocol.MessageType, v any) error {
	payload, err := protocol.EncodeJSON(v)
	if err != nil {
		return err
	}
	return c.WriteFrame(protocol.Frame{Type: t, Payload: payload})
}

// ReadFrame blocks until the next frame arrives.
func (c *Conn) ReadFrame() (protocol.Frame, error) { return protocol.ReadFrame(c.nc) }

// ReadJSON reads the next frame and requires it to be of type t.
func (c *Conn) ReadJSON(t protocol.MessageType, v any) error {
	f, err := c.ReadFrame()
	if err != nil {
		return err
	}
	if f.Type != t {
		return &UnexpectedFrameError{Want: t, Got: f.Type}
	}
	return protocol.DecodeJSON(f.Payload, v)
}

// SetWriteDeadline bounds the next write; a zero time clears it. Video frames
// skip viewers that cannot keep up instead of blocking the capture loop.
func (c *Conn) SetWriteDeadline(t time.Time) error { return c.nc.SetWriteDeadline(t) }

// SetReadDeadline bounds the next read; a zero time clears it.
func (c *Conn) SetReadDeadline(t time.Time) error { return c.nc.SetReadDeadline(t) }

// RemoteAddr is the peer's network address.
func (c *Conn) RemoteAddr() net.Addr { return c.nc.RemoteAddr() }

// Close shuts the connection down.
func (c *Conn) Close() error { return c.nc.Close() }

// UnexpectedFrameError reports a frame type the state machine did not expect.
type UnexpectedFrameError struct {
	Want protocol.MessageType
	Got  protocol.MessageType
}

func (e *UnexpectedFrameError) Error() string {
	return "transport: unexpected frame: want " + e.Want.String() + ", got " + e.Got.String()
}

// IsUnexpectedFrame reports whether err is an UnexpectedFrameError and writes it
// to target when it is.
func IsUnexpectedFrame(err error, target **UnexpectedFrameError) bool {
	return errors.As(err, target)
}
