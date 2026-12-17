// Package viewer runs the "控制端" role: it dials a host, authenticates, and
// keeps the session alive while measuring round-trip latency.
package viewer

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"log"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mogu/remotedesk/internal/protocol"
	"github.com/mogu/remotedesk/internal/session"
	"github.com/mogu/remotedesk/internal/transport"
)

// Defaults for the dial and keepalive behaviour.
const (
	DialTimeout      = 8 * time.Second
	PingInterval     = 2 * time.Second
	IdleTimeout      = 10 * time.Second
	connectRetryWait = 200 * time.Millisecond
)

// Options configures a connection attempt.
type Options struct {
	Version      string
	DeviceName   string
	Platform     string
	Capabilities uint32
	// Addr is the host address, e.g. "192.168.1.20:5900".
	Addr string
	// Code is the pairing code shown on the host.
	Code string
	// ExpectFingerprint pins the host certificate. Empty means first contact:
	// the observed fingerprint is reported in Viewer.Fingerprint.
	ExpectFingerprint string
	Manager           *session.Manager
	// OnClose is called once when the session ends for any reason, including a
	// host that vanished without a DISCONNECT message.
	OnClose func()
	// OnFrame is called for every decoded video frame. It must not block: it
	// runs on the read loop, and a slow handler stalls input and keepalives.
	OnFrame func(protocol.VideoFrameHeader, []byte)
	// OnClipboard is called with text the host copied. It runs on the read loop
	// and must not block.
	OnClipboard func(text string)
	// OnMonitors is called with the host's display list on connect and whenever
	// it changes. It runs on the read loop and must not block.
	OnMonitors func([]protocol.Monitor)
}

// Viewer is an established, authenticated session.
type Viewer struct {
	conn        *transport.Conn
	id          string
	fingerprint string
	addr        string
	peerName    string
	peerCaps    uint32
	manager     *session.Manager
	onFrame     func(protocol.VideoFrameHeader, []byte)
	onClipboard func(text string)
	onMonitors  func([]protocol.Monitor)
	onClose     func()

	latencyNS atomic.Int64
	seq       atomic.Uint64

	done    chan struct{}
	endOnce sync.Once
	wg      sync.WaitGroup
}

// Connect dials, authenticates and starts the keepalive loop. It returns once
// the session is active.
func Connect(opts Options) (*Viewer, error) {
	if opts.Manager == nil {
		opts.Manager = session.NewManager()
	}
	conn, fingerprint, err := dialWithRetry(opts.Addr, opts.ExpectFingerprint)
	if err != nil {
		return nil, err
	}

	res, err := session.ViewerHandshake(conn, session.ViewerOptions{
		Version:      opts.Version,
		DeviceName:   opts.DeviceName,
		Platform:     opts.Platform,
		Capabilities: opts.Capabilities,
		Code:         opts.Code,
	})
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	res.Fingerprint = fingerprint

	v := &Viewer{
		conn:        conn,
		id:          newID(),
		fingerprint: fingerprint,
		addr:        opts.Addr,
		peerName:    res.PeerName,
		peerCaps:    res.PeerCaps,
		manager:     opts.Manager,
		onFrame:     opts.OnFrame,
		onClipboard: opts.OnClipboard,
		onMonitors:  opts.OnMonitors,
		onClose:     opts.OnClose,
		done:        make(chan struct{}),
	}
	opts.Manager.Add(session.Info{
		ID:           v.id,
		Role:         session.RoleViewer,
		State:        session.StateActive,
		Peer:         opts.Addr,
		PeerName:     res.PeerName,
		PeerPlatform: res.PeerPlatform,
		Fingerprint:  fingerprint,
		StartedAt:    time.Now(),
	})

	v.wg.Add(2)
	go v.readLoop()
	go v.pingLoop()
	// Start from a full frame: tile updates are relative to the previous frame.
	_ = v.RequestKeyFrame()
	return v, nil
}

func dialWithRetry(addr, expect string) (*transport.Conn, string, error) {
	deadline := time.Now().Add(DialTimeout)
	var lastErr error
	for {
		conn, fp, err := transport.Dial(addr, DialTimeout, expect)
		if err == nil {
			return conn, fp, nil
		}
		lastErr = err
		if time.Now().After(deadline) {
			return nil, "", lastErr
		}
		time.Sleep(connectRetryWait)
	}
}

// ID is the session identifier.
func (v *Viewer) ID() string { return v.id }

// Fingerprint is the host's observed certificate fingerprint.
func (v *Viewer) Fingerprint() string { return v.fingerprint }

// PeerName is the host's advertised device name.
func (v *Viewer) PeerName() string { return v.peerName }

// PeerCapabilities returns the capability bitmask advertised by the host.
func (v *Viewer) PeerCapabilities() uint32 { return v.peerCaps }

// Supports reports whether the host advertised the given capability bit.
func (v *Viewer) Supports(capability uint32) bool { return v.peerCaps&capability != 0 }

// Latency is the most recent round-trip time.
func (v *Viewer) Latency() time.Duration { return time.Duration(v.latencyNS.Load()) }

// Conn exposes the framed connection for auxiliary streams.
func (v *Viewer) Conn() *transport.Conn { return v.conn }

// ErrNotConnected is returned when input is sent on a closed session.
var ErrNotConnected = errors.New("viewer: not connected")

// inputWriteTimeout bounds a single input write so a stalled host cannot freeze
// the UI that forwarded the keystroke.
const inputWriteTimeout = 2 * time.Second

// SendInput forwards one input event to the host. It is called from the UI
// thread, so it returns quickly and never blocks on a dead peer.
func (v *Viewer) SendInput(ev protocol.InputEvent) error {
	select {
	case <-v.done:
		return ErrNotConnected
	default:
	}
	return v.conn.WriteJSONWithin(protocol.MsgInputEvent, ev, inputWriteTimeout)
}

// SelectMonitor asks the host to stream a different display. The host decides
// whether to honour it; the switch happens when frames from the new display
// arrive (they carry its id).
func (v *Viewer) SelectMonitor(monitorID int) error {
	select {
	case <-v.done:
		return ErrNotConnected
	default:
	}
	return v.conn.WriteJSONWithin(protocol.MsgSelectMonitor, protocol.SelectMonitor{MonitorID: monitorID}, inputWriteTimeout)
}

// RequestKeyFrame asks the host to send a full frame. The viewer calls it on
// connect and whenever a tile patch cannot be applied to its local canvas.
func (v *Viewer) RequestKeyFrame() error {
	select {
	case <-v.done:
		return ErrNotConnected
	default:
	}
	return v.conn.WriteJSONWithin(protocol.MsgRequestKeyFrame, struct{}{}, inputWriteTimeout)
}

// SendClipboard forwards copied text to the host.
func (v *Viewer) SendClipboard(text string) error {
	if text == "" {
		return nil
	}
	select {
	case <-v.done:
		return ErrNotConnected
	default:
	}
	return v.conn.WriteJSONWithin(protocol.MsgClipboard, protocol.Clipboard{Text: text}, inputWriteTimeout)
}

// Close ends the session.
func (v *Viewer) Close() error {
	_ = v.conn.WriteJSON(protocol.MsgDisconnect, protocol.Disconnect{Reason: "viewer closed"})
	v.end("closed")
	v.wg.Wait()
	return nil
}

// end tears the session down exactly once, whichever side noticed first. It is
// called from Close and from the read loop, so a host that goes away also
// clears the session entry in the UI.
// Closed reports whether the session has already ended.
func (v *Viewer) Closed() bool {
	select {
	case <-v.done:
		return true
	default:
		return false
	}
}

func (v *Viewer) end(reason string) {
	v.endOnce.Do(func() {
		close(v.done)
		_ = v.conn.Close()
		v.manager.Remove(v.id)
		if v.onClose != nil {
			v.onClose()
		}
		log.Printf("viewer: session %s ended (%s)", v.id, reason)
	})
}

func (v *Viewer) pingLoop() {
	defer v.wg.Done()
	ticker := time.NewTicker(PingInterval)
	defer ticker.Stop()
	for {
		seq := v.seq.Add(1)
		if err := v.conn.WriteJSON(protocol.MsgPing, protocol.Ping{
			Seq:         seq,
			TimestampNS: time.Now().UnixNano(),
		}); err != nil {
			return
		}
		select {
		case <-ticker.C:
		case <-v.done:
			return
		}
	}
}

func (v *Viewer) readLoop() {
	defer v.wg.Done()
	defer v.end("connection lost")
	for {
		_ = v.conn.SetReadDeadline(time.Now().Add(session.HandshakeTimeout * 6))
		f, err := v.conn.ReadFrame()
		if err != nil {
			if !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) && !errors.Is(err, io.ErrUnexpectedEOF) {
				log.Printf("viewer: read: %v", err)
			}
			return
		}
		switch f.Type {
		case protocol.MsgPong:
			var p protocol.Pong
			if protocol.DecodeJSON(f.Payload, &p) == nil && p.TimestampNS > 0 {
				rtt := time.Since(time.Unix(0, p.TimestampNS))
				if rtt > 0 && rtt < IdleTimeout {
					v.latencyNS.Store(int64(rtt))
					v.manager.Update(v.id, func(info *session.Info) {
						info.LatencyMS = rtt.Milliseconds()
					})
				}
			}
		case protocol.MsgPing:
			var p protocol.Ping
			if protocol.DecodeJSON(f.Payload, &p) == nil {
				_ = v.conn.WriteJSON(protocol.MsgPong, protocol.Pong{Seq: p.Seq, TimestampNS: p.TimestampNS})
			}
		case protocol.MsgVideoFrame:
			if v.onFrame == nil {
				continue
			}
			hdr, data, err := protocol.DecodeVideoFrame(f.Payload)
			if err != nil {
				log.Printf("viewer: bad video frame: %v", err)
				continue
			}
			v.onFrame(hdr, data)
		case protocol.MsgMonitors:
			if v.onMonitors == nil {
				continue
			}
			var m protocol.Monitors
			if protocol.DecodeJSON(f.Payload, &m) != nil {
				continue
			}
			if len(m.Items) > 0 {
				v.onMonitors(m.Items)
			}
		case protocol.MsgClipboard:
			var cb protocol.Clipboard
			if protocol.DecodeJSON(f.Payload, &cb) != nil || cb.Text == "" {
				continue
			}
			if v.onClipboard != nil {
				v.onClipboard(cb.Text)
			}
		case protocol.MsgDisconnect:
			v.end("host disconnected")
			return
		default:
			// Unknown message types are ignored so a newer peer cannot break an
			// older one.
		}
	}
}

func newID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "v-unknown"
	}
	return hex.EncodeToString(b[:])
}
