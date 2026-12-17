// Package host runs the "被控端" role: it listens for viewers, authenticates
// them and keeps the session alive until the viewer leaves or the host stops.
package host

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mogu/remotedesk/internal/input"
	"github.com/mogu/remotedesk/internal/protocol"
	"github.com/mogu/remotedesk/internal/session"
	"github.com/mogu/remotedesk/internal/transport"
)

// idleTimeout drops a peer that stops sending keepalives.
const idleTimeout = 90 * time.Second

// Options configures the listener.
type Options struct {
	Version      string
	DeviceName   string
	Platform     string
	Capabilities uint32
	// Addr is the bind address, e.g. "0.0.0.0:5900".
	Addr string
	// Code is the pairing code viewers must present. An empty code refuses
	// every connection.
	Code     string
	Identity *transport.Identity
	Manager  *session.Manager
	// Approve, when set, is consulted after the code matched.
	Approve func(session.HandshakeResult) bool
	// Injector applies remote input events locally. Nil disables remote control.
	Injector input.Injector
	// OnClipboard is called with text a viewer copied. It runs on that viewer's
	// read goroutine, so it must not block for long.
	OnClipboard func(text string)
	// OnSelectMonitor is called when a viewer asks for a different display. The
	// service restarts capture on it; the host itself cannot switch.
	OnSelectMonitor func(monitorID int)
	// OnSessionChange reports how many viewers are connected after every
	// connect/disconnect. The service uses it to start streaming on demand.
	OnSessionChange func(active int)
	// OnRequestKeyFrame is called when a viewer asks for a full frame (right
	// after connecting or after it lost its reference frame). It runs on the
	// viewer's read goroutine and must not block.
	OnRequestKeyFrame func()
}

// Host is a running listener.
type Host struct {
	opts    Options
	srv     *transport.Server
	mu      sync.Mutex
	clients map[string]*client
	done    chan struct{}
	closed  bool
	wg      sync.WaitGroup

	// inputEnabled is read on every input event, so it is atomic rather than
	// guarded by mu; the UI toggles it without interrupting the session.
	inputEnabled atomic.Bool

	// monitors is the display list advertised to viewers. It is guarded by mu
	// and replayed to every viewer that connects after it was set.
	monitors []protocol.Monitor

	// Input counters. On a real machine "no input" has three very different
	// causes -- nothing arrived, the switch was off, or injection failed -- and
	// there is no other way to tell them apart from the UI.
	inputStats inputCounters
}

// InputStats is a snapshot of what the host did with remote input.
type InputStats struct {
	Received  uint64 `json:"received"`
	Injected  uint64 `json:"injected"`
	Ignored   uint64 `json:"ignored"`
	Errors    uint64 `json:"errors"`
	LastError string `json:"lastError"`
}

type inputCounters struct {
	mu        sync.Mutex
	received  uint64
	injected  uint64
	ignored   uint64
	errors    uint64
	lastError string
}

// snapshot copies the counters out under the lock.
func (c *inputCounters) snapshot() InputStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	return InputStats{
		Received:  c.received,
		Injected:  c.injected,
		Ignored:   c.ignored,
		Errors:    c.errors,
		LastError: c.lastError,
	}
}

func (c *inputCounters) record(fn func(*inputCounters)) {
	c.mu.Lock()
	fn(c)
	c.mu.Unlock()
}

// Start binds the listener and begins accepting viewers.
func Start(opts Options) (*Host, error) {
	if opts.Manager == nil {
		opts.Manager = session.NewManager()
	}
	srv, err := transport.Listen(opts.Addr, opts.Identity)
	if err != nil {
		return nil, err
	}
	h := &Host{
		opts:    opts,
		srv:     srv,
		clients: make(map[string]*client),
		done:    make(chan struct{}),
	}
	h.inputEnabled.Store(true)
	h.wg.Add(1)
	go h.acceptLoop()
	return h, nil
}

// Addr is the bound address (useful when the port was 0).
func (h *Host) Addr() net.Addr { return h.srv.Addr() }

// Fingerprint is this host's certificate fingerprint.
func (h *Host) Fingerprint() string { return h.opts.Identity.Fingerprint }

// SetCode rotates the pairing code for subsequent connections.
func (h *Host) SetCode(code string) {
	h.mu.Lock()
	h.opts.Code = code
	h.mu.Unlock()
}

// Close stops the listener and drops every session.
func (h *Host) Close() error {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return nil
	}
	h.closed = true
	clients := make([]*client, 0, len(h.clients))
	for _, c := range h.clients {
		clients = append(clients, c)
	}
	h.mu.Unlock()

	close(h.done)
	err := h.srv.Close()
	for _, c := range clients {
		_ = c.conn.WriteJSON(protocol.MsgDisconnect, protocol.Disconnect{Reason: "host stopped"})
		c.close()
	}
	h.wg.Wait()
	return err
}

// SetInputEnabled turns remote control on or off. Video keeps flowing either way.
func (h *Host) SetInputEnabled(on bool) { h.inputEnabled.Store(on) }

// InputEnabled reports whether remote input is currently applied.
func (h *Host) InputEnabled() bool { return h.inputEnabled.Load() }

// ActiveSessions reports how many viewers are connected.
func (h *Host) ActiveSessions() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.clients)
}

// BroadcastVideo sends one encoded frame to every connected viewer. Viewers
// that cannot keep up skip frames instead of slowing the capture loop down.
func (h *Host) BroadcastVideo(hdr protocol.VideoFrameHeader, jpeg []byte) {
	h.mu.Lock()
	clients := make([]*client, 0, len(h.clients))
	for _, c := range h.clients {
		clients = append(clients, c)
	}
	h.mu.Unlock()
	if len(clients) == 0 {
		// Avoid building and copying the payload when nobody is watching.
		return
	}

	payload, err := protocol.EncodeVideoFrame(hdr, jpeg)
	if err != nil {
		log.Printf("host: encode video header: %v", err)
		return
	}
	frame := protocol.Frame{Type: protocol.MsgVideoFrame, Payload: payload}

	for _, c := range clients {
		c.sendVideo(frame)
	}
}

// BroadcastClipboard sends text to every viewer. Clipboard messages are small
// and rare, so they are written inline with a short deadline instead of going
// through the video queue (where a frame drop would lose the text entirely).
func (h *Host) BroadcastClipboard(text string) {
	if text == "" {
		return
	}
	h.mu.Lock()
	conns := make([]*transport.Conn, 0, len(h.clients))
	for _, c := range h.clients {
		conns = append(conns, c.conn)
	}
	h.mu.Unlock()

	for _, c := range conns {
		if err := c.WriteJSONWithin(protocol.MsgClipboard, protocol.Clipboard{Text: text}, clipboardWriteTimeout); err != nil {
			log.Printf("host: send clipboard: %v", err)
		}
	}
}

// SetMonitors records the display list and pushes it to every connected viewer.
// It is safe to call before the first viewer arrives: the list is replayed on
// connect.
func (h *Host) SetMonitors(list []protocol.Monitor) {
	copied := make([]protocol.Monitor, len(list))
	copy(copied, list)

	h.mu.Lock()
	h.monitors = copied
	conns := make([]*transport.Conn, 0, len(h.clients))
	for _, c := range h.clients {
		conns = append(conns, c.conn)
	}
	h.mu.Unlock()

	if len(copied) == 0 {
		return
	}
	msg := protocol.Monitors{Items: copied}
	for _, c := range conns {
		if err := c.WriteJSONWithin(protocol.MsgMonitors, msg, clipboardWriteTimeout); err != nil {
			log.Printf("host: send monitors: %v", err)
		}
	}
}

// Monitors returns the last advertised display list.
func (h *Host) Monitors() []protocol.Monitor {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]protocol.Monitor, len(h.monitors))
	copy(out, h.monitors)
	return out
}

// sendMonitors writes the current display list to one viewer.
func (h *Host) sendMonitors(c *transport.Conn) {
	h.mu.Lock()
	list := make([]protocol.Monitor, len(h.monitors))
	copy(list, h.monitors)
	h.mu.Unlock()
	if len(list) == 0 {
		return
	}
	if err := c.WriteJSONWithin(protocol.MsgMonitors, protocol.Monitors{Items: list}, clipboardWriteTimeout); err != nil {
		log.Printf("host: send monitors: %v", err)
	}
}

func (h *Host) acceptLoop() {
	defer h.wg.Done()
	var backoff time.Duration
	for {
		c, err := h.srv.Accept()
		if err != nil {
			select {
			case <-h.done:
				return
			default:
			}
			// Transient failures such as EMFILE: back off instead of spinning.
			if backoff == 0 {
				backoff = 10 * time.Millisecond
			} else if backoff < time.Second {
				backoff *= 2
			}
			log.Printf("host: accept: %v (retrying in %s)", err, backoff)
			select {
			case <-time.After(backoff):
			case <-h.done:
				return
			}
			continue
		}
		backoff = 0
		h.wg.Add(1)
		go func() {
			defer h.wg.Done()
			h.serve(c)
		}()
	}
}

func (h *Host) serve(c *transport.Conn) {
	peer := c.RemoteAddr().String()

	h.mu.Lock()
	code := h.opts.Code
	h.mu.Unlock()

	hres, err := session.HostHandshake(c, session.HostOptions{
		Version:      h.opts.Version,
		DeviceName:   h.opts.DeviceName,
		Platform:     h.opts.Platform,
		Capabilities: h.opts.Capabilities,
		Code:         code,
		Approve:      h.opts.Approve,
	})
	if err != nil {
		log.Printf("host: handshake with %s failed: %v", peer, err)
		_ = c.Close()
		return
	}

	id := newID()
	info := session.Info{
		ID:           id,
		Role:         session.RoleHost,
		State:        session.StateActive,
		Peer:         peer,
		PeerName:     hres.PeerName,
		PeerPlatform: hres.PeerPlatform,
		Fingerprint:  hres.Fingerprint,
		StartedAt:    time.Now(),
	}

	cl := newClient(id, c)
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		_ = c.Close()
		return
	}
	h.clients[id] = cl
	active := len(h.clients)
	h.mu.Unlock()

	// The viewer needs the display list before it can offer a picker; sending it
	// here also covers viewers that connect long after the list was set.
	h.sendMonitors(c)

	h.opts.Manager.Add(info)
	log.Printf("host: session %s established with %s (%s)", id, peer, hres.PeerName)
	h.notifySessionChange(active)

	h.wg.Add(1)
	go func() {
		defer h.wg.Done()
		cl.writeLoop()
	}()

	h.readLoop(c)

	h.mu.Lock()
	delete(h.clients, id)
	active = len(h.clients)
	h.mu.Unlock()
	cl.close()
	h.opts.Manager.Remove(id)
	h.notifySessionChange(active)
	log.Printf("host: session %s closed", id)
}

// InputStats reports what has happened to remote input so far.
func (h *Host) InputStats() InputStats {
	return h.inputStats.snapshot()
}

// handleInput applies one remote input event. Malformed events and injection
// failures are counted and dropped: an event that cannot be applied (UIPI, a
// disconnected window station) must never tear down the session.
//
// The first event of each kind and the first few failures are logged, because
// "controls do nothing" is otherwise indistinguishable from "controls never
// arrived".
func (h *Host) handleInput(payload []byte) {
	h.inputStats.record(func(c *inputCounters) {
		c.received++
		if c.received == 1 {
			// Log the raw JSON of the very first event: if the viewer's wire
			// format ever drifts from ours, this is the line that shows it.
			log.Printf("host: first input event (%d bytes): %.160s", len(payload), payload)
		}
	})

	if h.opts.Injector == nil || !h.inputEnabled.Load() {
		h.inputStats.record(func(c *inputCounters) {
			c.ignored++
			if c.ignored == 1 {
				log.Printf("host: input ignored: injector=%v enabled=%v", h.opts.Injector != nil, h.inputEnabled.Load())
			}
		})
		return
	}

	var ev protocol.InputEvent
	if err := protocol.DecodeJSON(payload, &ev); err != nil {
		h.recordInjectError(fmt.Errorf("bad input event: %w", err))
		return
	}
	// Unknown kinds are dropped: a newer viewer may send a kind this build does
	// not know, and that is not an error.
	var err error
	switch ev.Kind {
	case protocol.InputMouseMove:
		err = h.opts.Injector.Move(ev.Monitor, ev.X, ev.Y)
	case protocol.InputMouseButton:
		err = h.opts.Injector.Button(input.Button(ev.Button), ev.Down)
	case protocol.InputMouseWheel:
		err = h.opts.Injector.Wheel(ev.WheelDX, ev.WheelDY)
	case protocol.InputKey:
		err = h.opts.Injector.Key(ev.KeyCode, ev.Down, ev.Mods)
	case protocol.InputMouseRelative:
		err = h.opts.Injector.MoveRelative(int(ev.DeltaX), int(ev.DeltaY))
	default:
		h.inputStats.record(func(c *inputCounters) { c.ignored++ })
		return
	}
	if err != nil {
		h.recordInjectError(err)
		return
	}
	h.inputStats.record(func(c *inputCounters) { c.injected++ })
}

// recordInjectError keeps the last failure for the UI and logs the first few:
// an injection failure repeats thousands of times per second once a mouse is
// moved, so logging each one would bury the log.
func (h *Host) recordInjectError(err error) {
	h.inputStats.record(func(c *inputCounters) {
		c.errors++
		c.lastError = err.Error()
		if c.errors <= 3 {
			log.Printf("host: inject input: %v", err)
		}
	})
}

// handleClipboard applies text a viewer copied. Clipboard sync is opt-out, so
// it is gated by the same switch as input: a machine that refuses to be driven
// should not accept a clipboard either.
func (h *Host) handleClipboard(payload []byte) {
	var cb protocol.Clipboard
	if err := protocol.DecodeJSON(payload, &cb); err != nil {
		log.Printf("host: bad clipboard message: %v", err)
		return
	}
	if cb.Text == "" || !h.inputEnabled.Load() {
		return
	}
	if h.opts.OnClipboard != nil {
		h.opts.OnClipboard(cb.Text)
	}
}

// handleSelectMonitor switches the streamed display. It is gated by the input
// switch: an owner who froze remote control should not have the picture moved
// under them either.
func (h *Host) handleSelectMonitor(payload []byte) {
	if !h.inputEnabled.Load() {
		return
	}
	var sel protocol.SelectMonitor
	if err := protocol.DecodeJSON(payload, &sel); err != nil {
		log.Printf("host: bad select-monitor message: %v", err)
		return
	}
	if h.opts.OnSelectMonitor != nil {
		h.opts.OnSelectMonitor(sel.MonitorID)
	}
}

func (h *Host) notifySessionChange(active int) {
	if h.opts.OnSessionChange != nil {
		h.opts.OnSessionChange(active)
	}
}

func (h *Host) readLoop(c *transport.Conn) {
	for {
		_ = c.SetReadDeadline(time.Now().Add(idleTimeout))
		f, err := c.ReadFrame()
		if err != nil {
			if !errors.Is(err, io.EOF) && !isClosedErr(err) {
				log.Printf("host: read: %v", err)
			}
			return
		}
		switch f.Type {
		case protocol.MsgPing:
			var p protocol.Ping
			if protocol.DecodeJSON(f.Payload, &p) == nil {
				_ = c.WriteJSON(protocol.MsgPong, protocol.Pong{Seq: p.Seq, TimestampNS: p.TimestampNS})
			}
		case protocol.MsgPong, protocol.MsgCapabilities:
			// Nothing to do yet.
		case protocol.MsgInputEvent:
			h.handleInput(f.Payload)
		case protocol.MsgClipboard:
			h.handleClipboard(f.Payload)
		case protocol.MsgSelectMonitor:
			h.handleSelectMonitor(f.Payload)
		case protocol.MsgRequestKeyFrame:
			if h.opts.OnRequestKeyFrame != nil {
				h.opts.OnRequestKeyFrame()
			}
		case protocol.MsgVideoFrame:
			// The host never receives video.
		case protocol.MsgDisconnect:
			return
		default:
			// Unknown message types are ignored so a newer viewer cannot break
			// an older host.
		}
	}
}

func isClosedErr(err error) bool {
	return errors.Is(err, net.ErrClosed) || errors.Is(err, io.ErrUnexpectedEOF)
}

func newID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("s-%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}
