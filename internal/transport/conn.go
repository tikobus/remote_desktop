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
	return c.WriteFrameWithin(f, 0)
}

// WriteFrameWithin sends a frame with a write deadline, so a peer that stops
// reading cannot pin the writing goroutine. A zero timeout means no deadline.
// The deadline is applied under the write lock: setting it from outside would
// race with a concurrent writer.
func (c *Conn) WriteFrameWithin(f protocol.Frame, timeout time.Duration) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if timeout > 0 {
		if err := c.nc.SetWriteDeadline(time.Now().Add(timeout)); err != nil {
			return err
		}
		defer func() { _ = c.nc.SetWriteDeadline(time.Time{}) }()
	}
	return protocol.WriteFrame(c.nc, f)
}

// WriteJSON marshals v and sends it as a frame of the given type.
func (c *Conn) WriteJSON(t protocol.MessageType, v any) error {
	return c.WriteJSONWithin(t, v, 0)
}

// WriteJSONWithin is WriteJSON with a write deadline.
func (c *Conn) WriteJSONWithin(t protocol.MessageType, v any, timeout time.Duration) error {
	payload, err := protocol.EncodeJSON(v)
	if err != nil {
		return err
	}
	return c.WriteFrameWithin(protocol.Frame{Type: t, Payload: payload}, timeout)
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
