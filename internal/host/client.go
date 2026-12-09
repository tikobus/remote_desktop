package host

import (
	"sync"
	"time"

	"github.com/mogu/remotedesk/internal/protocol"
	"github.com/mogu/remotedesk/internal/transport"
)

// videoQueueDepth is 1 on purpose: a viewer that falls behind should jump to the
// newest frame, not replay a backlog. Anything deeper just adds latency.
const videoQueueDepth = 1

// videoWriteTimeout bounds a single frame write. TCP backpressure on a slow or
// stalled viewer must never block the capture loop, so the session is dropped
// when a write takes longer than this.
const videoWriteTimeout = 5 * time.Second

// clipboardWriteTimeout bounds a clipboard write. It is shorter than the video
// timeout: losing a paste is cheap, holding the shared write lock is not.
const clipboardWriteTimeout = 2 * time.Second

// client is one authenticated viewer connection.
type client struct {
	id   string
	conn *transport.Conn

	mu     sync.Mutex
	closed bool
	video  chan protocol.Frame
	done   chan struct{}
	once   sync.Once
}

func newClient(id string, conn *transport.Conn) *client {
	return &client{
		id:    id,
		conn:  conn,
		video: make(chan protocol.Frame, videoQueueDepth),
		done:  make(chan struct{}),
	}
}

// close stops the writer and closes the socket. It is safe to call twice.
func (c *client) close() {
	c.once.Do(func() {
		c.mu.Lock()
		c.closed = true
		c.mu.Unlock()
		close(c.done)
		_ = c.conn.Close()
	})
}

// sendVideo queues a frame, overwriting any frame the viewer has not picked up
// yet. It never blocks.
func (c *client) sendVideo(f protocol.Frame) bool {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return false
	}
	c.mu.Unlock()

	select {
	case c.video <- f:
		return true
	default:
	}
	// Drop the stale frame and try again; a concurrent drain can win, which is
	// fine — the newest frame is either queued or about to be.
	select {
	case <-c.video:
	default:
	}
	select {
	case c.video <- f:
	default:
	}
	return true
}

// writeLoop drains queued video frames until the connection ends.
func (c *client) writeLoop() {
	for {
		select {
		case <-c.done:
			return
		case f := <-c.video:
			if err := c.conn.WriteFrameWithin(f, videoWriteTimeout); err != nil {
				// The read loop notices the broken socket and cleans up.
				c.close()
				return
			}
		}
	}
}
