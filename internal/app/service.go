// Package app exposes backend functionality to the Wails frontend as a service.
package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mogu/remotedesk/internal/auth"
	"github.com/mogu/remotedesk/internal/capture"
	"github.com/mogu/remotedesk/internal/clipboard"
	"github.com/mogu/remotedesk/internal/config"
	"github.com/mogu/remotedesk/internal/encode"
	"github.com/mogu/remotedesk/internal/host"
	"github.com/mogu/remotedesk/internal/input"
	"github.com/mogu/remotedesk/internal/preview"
	"github.com/mogu/remotedesk/internal/protocol"
	"github.com/mogu/remotedesk/internal/session"
	"github.com/mogu/remotedesk/internal/transport"
	"github.com/mogu/remotedesk/internal/viewer"
)

// Version is the application version, kept in sync with build/config.yml.
const Version = "0.1.0"

// PreviewPath is the path of the MJPEG stream on the loopback media server.
const PreviewPath = "/preview/stream"

// Status is a snapshot shown on the UI home screen.
type Status struct {
	Version          string         `json:"version"`
	Platform         string         `json:"platform"`
	Config           config.Config  `json:"config"`
	Sessions         []session.Info `json:"sessions"`
	CaptureAvailable bool           `json:"captureAvailable"`
	CaptureError     string         `json:"captureError"`
	PreviewURL       string         `json:"previewUrl"`

	// Host role (this machine being controlled).
	HostRunning bool   `json:"hostRunning"`
	HostAddr    string `json:"hostAddr"`
	PairingCode string `json:"pairingCode"`
	// InputEnabled reports whether this machine currently applies remote input.
	InputEnabled bool `json:"inputEnabled"`
	// InputAvailable is false when the platform has no injector (non-Windows).
	InputAvailable bool `json:"inputAvailable"`
	// Clipboard sync state for this machine.
	ClipboardAvailable bool   `json:"clipboardAvailable"`
	ClipboardEnabled   bool   `json:"clipboardEnabled"`
	ClipboardSynced    uint64 `json:"clipboardSynced"`

	// TLS identity used to pin this device.
	LocalFingerprint string `json:"localFingerprint"`

	// Viewer role (this machine controlling another).
	ViewerConnected bool   `json:"viewerConnected"`
	ViewerPeer      string `json:"viewerPeer"`
	ViewerName      string `json:"viewerName"`
	ViewerLatencyMS int64  `json:"viewerLatencyMs"`

	// RemotePreviewURL streams the frames received from the connected host.
	RemotePreviewURL string `json:"remotePreviewUrl"`
	// RemoteMonitors is the connected host's display list.
	RemoteMonitors []protocol.Monitor `json:"remoteMonitors"`
	// LogPath is where this process writes its log, for field debugging.
	LogPath string `json:"logPath"`

	// Input diagnostics. Sent counts what this viewer handed to the socket;
	// Injected/Ignored/Errors are the host's view of the same events and are
	// only meaningful while this process is the one being controlled.
	InputSent         uint64 `json:"inputSent"`
	InputSendErrors   uint64 `json:"inputSendErrors"`
	InputReceived     uint64 `json:"inputReceived"`
	InputInjected     uint64 `json:"inputInjected"`
	InputIgnored      uint64 `json:"inputIgnored"`
	InputInjectErrors uint64 `json:"inputInjectErrors"`
	InputLastError    string `json:"inputLastError"`
}

// PreviewOptions configures the local capture/encode loop.
type PreviewOptions struct {
	MonitorID int     `json:"monitorId"` // -1 = primary display
	Quality   int     `json:"quality"`   // JPEG quality, 1-100
	Scale     float64 `json:"scale"`     // 0 < scale <= 1
	TargetFPS int     `json:"targetFps"`
}

func (o PreviewOptions) normalized() PreviewOptions {
	if o.Quality <= 0 || o.Quality > 100 {
		o.Quality = 65
	}
	if o.Scale <= 0 {
		o.Scale = 1
	}
	if o.Scale > 1 {
		o.Scale = 1
	}
	if o.TargetFPS <= 0 {
		o.TargetFPS = 30
	}
	if o.TargetFPS > 60 {
		o.TargetFPS = 60
	}
	return o
}

// PreviewStats reports the health of the capture loop.
type PreviewStats struct {
	Running   bool    `json:"running"`
	MonitorID int     `json:"monitorId"`
	Width     int     `json:"width"`
	Height    int     `json:"height"`
	FPS       float64 `json:"fps"`
	CaptureMS float64 `json:"captureMs"`
	EncodeMS  float64 `json:"encodeMs"`
	Frames    uint64  `json:"frames"`
	// Skipped counts captures whose pixels were identical to the previous
	// frame, so only a tiny diff ran and no JPEG was produced.
	Skipped uint64 `json:"skipped"`
	// Quality is the JPEG quality currently used; adaptive throttling may lower
	// it below the requested value while a viewer is bandwidth constrained.
	Quality   int    `json:"quality"`
	LastBytes int    `json:"lastBytes"`
	LastError string `json:"lastError"`
}

// RemoteStats reports the health of the inbound video stream.
type RemoteStats struct {
	Connected    bool    `json:"connected"`
	Width        int     `json:"width"`
	Height       int     `json:"height"`
	FPS          float64 `json:"fps"`
	Frames       uint64  `json:"frames"`
	LastBytes    int     `json:"lastBytes"`
	TotalBytes   uint64  `json:"totalBytes"`
	LastFrameMS  int64   `json:"lastFrameMs"`
	LastError    string  `json:"lastError"`
	MonitorID    int     `json:"monitorId"`
	DecodeTarget string  `json:"decodeTarget"`
	// RelativeMouse reports whether the host advertised CapRelativeMouse.
	RelativeMouse bool `json:"relativeMouse"`
	// Monitors is the host's display list, empty until the host sends it.
	Monitors []protocol.Monitor `json:"monitors"`
}

// Service is the single Wails service backing the UI.
type Service struct {
	mu  sync.RWMutex
	cfg config.Config
	mgr *session.Manager
	hub *preview.Hub
	// media is the loopback HTTP server that streams frames to the webview.
	// The Wails asset server cannot stream (it buffers whole responses), so
	// frames go out on their own listener instead.
	media    *preview.Server
	mediaErr error

	captureOnce sync.Once
	capturer    capture.Capturer
	captureErr  error
	// newCapturer is a test seam: tests inject a fake source so the capture and
	// streaming loops can be exercised on any OS.
	newCapturer func() (capture.Capturer, error)

	pvMu     sync.Mutex
	pvCancel context.CancelFunc
	pvDone   chan struct{}
	pvStats  PreviewStats
	// lastPreview keeps the negotiated options so switching monitors does not
	// silently reset quality, scale or frame rate to the defaults.
	lastPreview PreviewOptions
	selectMu    sync.Mutex
	// autoStream records that the preview was started for a viewer, so it can be
	// stopped again when the last viewer disconnects.
	autoStream bool

	// certDir overrides where the TLS identity lives; empty means the user
	// config dir. Tests point it at a temp dir.
	certDir string

	// TLS identity, created lazily so read-only UI paths stay side-effect free.
	identOnce sync.Once
	ident     *transport.Identity
	identErr  error

	hostMu sync.Mutex
	host   *host.Host
	// forceFull asks the next previewLoop iteration to send a full frame so a
	// viewer that requested a key frame (or lost sync) can resynchronise.
	forceFull atomic.Bool
	// inputOn mirrors host.SetInputEnabled so Status can report it without
	// taking the host lock on every poll.
	inputOn atomic.Bool
	// Counters for the viewer side of input, for field diagnosis.
	inputSent     atomic.Uint64
	inputSendErrs atomic.Uint64

	injOnce sync.Once
	inj     input.Injector
	injErr  error
	// newInjector is a test seam; nil means input.New.
	newInjector func() (input.Injector, error)

	vwMu   sync.Mutex
	viewer *viewer.Viewer

	// Clipboard sync runs in both roles off one local clipboard.
	// newClipboard is a test seam; nil means clipboard.New.
	newClipboard func() (clipboard.Clipboard, error)
	clipOnce     sync.Once
	clip         *clipboard.Syncer
	clipTic      *time.Ticker
	clipStop     chan struct{}

	// Inbound frames from the remote host get their own hub and media server so
	// the UI can render them with a plain <img>, exactly like the local preview.
	remoteHub    *preview.Hub
	remoteMedia  *preview.Server
	remoteMu     sync.Mutex
	remoteStats  RemoteStats
	remoteWindow time.Time
	remoteFrames uint64
	// remoteComp rebuilds full frames from tile patches on the viewer side.
	remoteComp     *encode.Compositor
	remotePatches  []encode.TilePatch
	remoteNeedFull bool
	remoteHaveSeq  bool
	remoteSeq      uint64
	lastKeyReq     time.Time
}

// NewService constructs the Wails service. Passing a nil hub creates a private
// one, which is what tests do.
func NewService(hub *preview.Hub) *Service {
	if hub == nil {
		hub = preview.NewHub()
	}
	s := &Service{
		cfg:       config.Default(),
		mgr:       session.NewManager(),
		hub:       hub,
		remoteHub: preview.NewHub(),
	}
	// Remote control is on by default: a host that had to opt in for every
	// session would be useless as an unattended machine. The UI can turn it off.
	s.inputOn.Store(true)
	s.media, s.mediaErr = preview.NewServer(hub)
	s.remoteMedia, _ = preview.NewServer(s.remoteHub)
	return s
}

// clipboardPollInterval is the clipboard polling period. 400ms is well under
// the time a user needs to copy and then paste, and the poll itself is a single
// cheap syscall (the sequence number needs no clipboard lock).
const clipboardPollInterval = 400 * time.Millisecond

// syncer returns the clipboard syncer, creating it on first use. A platform
// without a clipboard backend yields a disabled syncer rather than an error, so
// the rest of the app keeps working.
func (s *Service) syncer() *clipboard.Syncer {
	s.clipOnce.Do(func() {
		newCB := s.newClipboard
		if newCB == nil {
			newCB = clipboard.New
		}
		cb, err := newCB()
		if err != nil {
			log.Printf("app: clipboard unavailable: %v", err)
			cb = nil
		}
		s.clip = clipboard.NewSyncer(cb, s.pushLocalClipboard)
		if cb != nil {
			s.startClipboardWatch(s.clip)
		}
	})
	return s.clip
}

// startClipboardWatch polls the local clipboard for as long as the app runs.
//
// Changes made while no peer is connected are recorded but not queued: pasting
// a stale clipboard into a machine that connects later would be surprising.
func (s *Service) startClipboardWatch(sc *clipboard.Syncer) {
	if !sc.Available() {
		return
	}
	s.clipStop = make(chan struct{})
	s.clipTic = time.NewTicker(clipboardPollInterval)
	go func() {
		for {
			select {
			case <-s.clipStop:
				return
			case <-s.clipTic.C:
				sc.Poll()
			}
		}
	}()
}

// stopClipboardWatch ends the poll loop. Safe to call more than once.
func (s *Service) stopClipboardWatch() {
	if s.clipStop == nil {
		return
	}
	select {
	case <-s.clipStop:
	default:
		close(s.clipStop)
	}
	if s.clipTic != nil {
		s.clipTic.Stop()
	}
}

// pushLocalClipboard forwards text the user copied to whoever is connected.
func (s *Service) pushLocalClipboard(text string) {
	if !s.syncer().Enabled() {
		return
	}
	s.hostMu.Lock()
	h := s.host
	s.hostMu.Unlock()
	if h != nil && h.ActiveSessions() > 0 {
		h.BroadcastClipboard(text)
	}
	if v := s.currentViewer(); v != nil {
		if err := v.SendClipboard(text); err != nil {
			log.Printf("app: send clipboard: %v", err)
		}
	}
}

// currentViewer returns the live viewer session, or nil.
func (s *Service) currentViewer() *viewer.Viewer {
	s.vwMu.Lock()
	defer s.vwMu.Unlock()
	return s.viewer
}

// onRemoteMonitors records the host's display list for the UI picker.
func (s *Service) onRemoteMonitors(list []protocol.Monitor) {
	s.remoteMu.Lock()
	s.remoteStats.Monitors = list
	s.remoteMu.Unlock()
}

// SelectRemoteMonitor asks the connected host to stream a different display.
func (s *Service) SelectRemoteMonitor(monitorID int) error {
	v := s.currentViewer()
	if v == nil {
		return viewer.ErrNotConnected
	}
	return v.SelectMonitor(monitorID)
}

// applyRemoteClipboard writes text a peer copied to the local clipboard.
func (s *Service) applyRemoteClipboard(text string) {
	if err := s.syncer().Apply(text); err != nil {
		log.Printf("app: apply clipboard: %v", err)
	}
}

// RemotePreviewURL is the MJPEG URL of the frames received from the remote
// host, or "" when the media server could not start.
func (s *Service) RemotePreviewURL() string {
	if s.remoteMedia == nil {
		return ""
	}
	return s.remoteMedia.StreamURL()
}

// RemoteStats returns inbound stream statistics.
func (s *Service) RemoteStats() RemoteStats {
	v := s.currentViewer()
	s.remoteMu.Lock()
	defer s.remoteMu.Unlock()
	st := s.remoteStats
	st.Connected = v != nil
	st.RelativeMouse = v != nil && v.Supports(protocol.CapRelativeMouse)
	return st
}

// PreviewURL is the absolute MJPEG URL the UI should use as an <img> source,
// or "" when the media server could not start.
func (s *Service) PreviewURL() string {
	if s.media == nil {
		return ""
	}
	return s.media.StreamURL()
}

// Status returns the current application state.
func (s *Service) Status() Status {
	s.mu.RLock()
	cfg := s.cfg
	s.mu.RUnlock()

	c := s.capturerInstance()
	errMsg := ""
	if s.captureErr != nil {
		errMsg = s.captureErr.Error()
	}
	if s.media == nil && s.mediaErr != nil {
		if errMsg != "" {
			errMsg += "; "
		}
		errMsg += "media server: " + s.mediaErr.Error()
	}
	st := Status{
		Version:          Version,
		Platform:         runtime.GOOS + "/" + runtime.GOARCH,
		Config:           cfg,
		Sessions:         s.mgr.List(),
		CaptureAvailable: c != nil,
		CaptureError:     errMsg,
		PreviewURL:       s.PreviewURL(),
		PairingCode:      cfg.PairingCode,
		RemotePreviewURL: s.RemotePreviewURL(),
		RemoteMonitors:   s.RemoteStats().Monitors,
		LogPath:          config.LogPath(),
		InputSent:        s.inputSent.Load(),
		InputSendErrors:  s.inputSendErrs.Load(),
	}

	// Host-side input counters, when this process is the one being controlled.
	s.hostMu.Lock()
	h := s.host
	s.hostMu.Unlock()
	if h != nil {
		is := h.InputStats()
		st.InputReceived = is.Received
		st.InputInjected = is.Injected
		st.InputIgnored = is.Ignored
		st.InputInjectErrors = is.Errors
		st.InputLastError = is.LastError
	}
	s.hostMu.Lock()
	if h := s.host; h != nil {
		st.HostRunning = true
		st.HostAddr = h.Addr().String()
	}
	s.hostMu.Unlock()
	// Report the remembered setting, not the host's copy: the switch must keep
	// its position while the host is stopped.
	st.InputEnabled = s.inputOn.Load()
	st.InputAvailable = s.injector() != nil
	cs := s.syncer().Stats()
	st.ClipboardAvailable = cs.Available
	st.ClipboardEnabled = cs.Enabled
	st.ClipboardSynced = cs.Pushed + cs.Applied
	if ident, err := s.identity(); err == nil {
		st.LocalFingerprint = ident.Fingerprint
	}

	s.vwMu.Lock()
	if v := s.viewer; v != nil {
		st.ViewerConnected = true
		st.ViewerPeer = v.PeerName()
		st.ViewerName = v.PeerName()
		st.ViewerLatencyMS = v.Latency().Milliseconds()
	}
	s.vwMu.Unlock()
	return st
}

// LANAddresses lists this machine's non-loopback IPv4 addresses, so the host
// page can tell the user what to type on the viewer side.
func (s *Service) LANAddresses() []string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []string
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipnet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip4 := ipnet.IP.To4()
			if ip4 == nil {
				continue
			}
			out = append(out, ip4.String())
		}
	}
	return out
}

// dropViewer clears the connection handle after the session ended. The viewer is
// identified by pointer so a stale callback cannot clobber a newer connection.
func (s *Service) dropViewer(p *viewer.Viewer) {
	if p == nil {
		return
	}
	s.vwMu.Lock()
	matched := s.viewer == p
	if matched {
		s.viewer = nil
	}
	s.vwMu.Unlock()
	if matched {
		s.resetRemoteStats()
	}
}

// resetRemoteStats zeroes the inbound stream counters so a later connection does
// not inherit the previous session's numbers.
func (s *Service) resetRemoteStats() {
	s.remoteMu.Lock()
	s.remoteStats = RemoteStats{}
	s.remoteFrames = 0
	s.remoteWindow = time.Time{}
	s.remoteComp = nil
	s.remotePatches = nil
	s.remoteNeedFull = false
	s.remoteHaveSeq = false
	s.remoteSeq = 0
	s.lastKeyReq = time.Time{}
	s.remoteMu.Unlock()
}

// remoteComposeQuality is the JPEG quality used when the viewer re-encodes the
// composited canvas for its local loopback MJPEG server.
const remoteComposeQuality = 70

// keyFrameRequestInterval throttles RequestKeyFrame messages when a viewer keeps
// failing to apply tile patches.
const keyFrameRequestInterval = 500 * time.Millisecond

// onRemoteFrame hands a received frame to the UI-facing hub. It runs on the
// viewer read loop, so it must stay cheap: full frames are forwarded without
// decoding, and tile patches are composited onto the retained base frame.
func (s *Service) onRemoteFrame(hdr protocol.VideoFrameHeader, data []byte) {
	now := time.Now()
	codec := hdr.Codec
	if codec == "" {
		codec = protocol.CodecJPEG // older peers omit the codec field
	}

	s.remoteMu.Lock()
	if s.remoteComp == nil {
		s.remoteComp = encode.NewCompositor(remoteComposeQuality)
	}
	var (
		publishJPEG []byte
		wireBytes   int
		compErr     error
		ignored     bool
		gap         bool
	)
	// A dropped tile frame would leave stale regions on the canvas forever:
	// every tile carries absolute pixels for its rect, but only relative to the
	// previous frame. Sequence gaps (the host's video queue intentionally drops
	// frames) are detected here and healed with a fresh full frame. Seq 0 is
	// accepted for peers that do not fill it in and for repeated full frames.
	if (codec == protocol.CodecJPEG || codec == protocol.CodecJPEGTiles) &&
		s.remoteHaveSeq && hdr.Seq != 0 && hdr.Seq != s.remoteSeq+1 {
		gap = true
	}
	switch codec {
	case protocol.CodecIdle:
		// Heartbeat: no pixels changed and nothing to publish.
	case protocol.CodecJPEGTiles:
		if gap {
			ignored = true
			s.remoteNeedFull = true
			break
		}
		if s.remoteNeedFull {
			ignored = true
			break
		}
		wireBytes = len(data)
		tiles, parts, err := protocol.UnpackTiles(data)
		if err != nil {
			compErr = err
			s.remoteNeedFull = true
			break
		}
		if cap(s.remotePatches) < len(tiles) {
			s.remotePatches = make([]encode.TilePatch, len(tiles))
		} else {
			s.remotePatches = s.remotePatches[:len(tiles)]
		}
		for i, t := range tiles {
			s.remotePatches[i] = encode.TilePatch{
				Rect: encode.Rect{X: t.X, Y: t.Y, Width: t.Width, Height: t.Height},
				Data: parts[i],
			}
		}
		out, err := s.remoteComp.ApplyTiles(hdr.Width, hdr.Height, s.remotePatches)
		if err != nil {
			compErr = err
			s.remoteNeedFull = true
			break
		}
		publishJPEG = out
		s.remoteSeq = hdr.Seq
		s.remoteHaveSeq = true
	case protocol.CodecJPEG:
		wireBytes = len(data)
		s.remoteComp.SetBase(data)
		s.remoteNeedFull = false
		s.remoteSeq = hdr.Seq
		s.remoteHaveSeq = true
		publishJPEG = data
	default:
		compErr = fmt.Errorf("unsupported video codec %q", hdr.Codec)
	}
	if ignored {
		s.remoteMu.Unlock()
		if gap {
			s.requestKeyFrame()
		}
		return
	}
	if compErr != nil {
		s.remoteStats.LastError = compErr.Error()
		s.remoteMu.Unlock()
		if codec == protocol.CodecJPEGTiles {
			s.requestKeyFrame()
		}
		return
	}
	if len(publishJPEG) > 0 && s.remoteHub != nil {
		s.remoteHub.Publish(preview.Frame{
			JPEG:        publishJPEG,
			Width:       hdr.Width,
			Height:      hdr.Height,
			TimestampNS: hdr.TimestampNS,
		})
	}
	if codec != protocol.CodecIdle {
		s.remoteStats.Width = hdr.Width
		s.remoteStats.Height = hdr.Height
		s.remoteStats.MonitorID = hdr.MonitorID
		s.remoteStats.DecodeTarget = codec
		s.remoteStats.Frames++
		s.remoteStats.LastBytes = wireBytes
		s.remoteStats.TotalBytes += uint64(wireBytes)
		s.remoteFrames++
	}
	s.remoteStats.LastFrameMS = now.UnixMilli()
	s.remoteStats.LastError = ""
	if elapsed := now.Sub(s.remoteWindow); elapsed >= time.Second {
		s.remoteStats.FPS = float64(s.remoteFrames) / elapsed.Seconds()
		s.remoteFrames = 0
		s.remoteWindow = now
	}
	s.remoteMu.Unlock()
}

// requestKeyFrame asks the connected host for a fresh full frame so tile
// patches can be applied again. Repeated failures are throttled.
func (s *Service) requestKeyFrame() {
	now := time.Now()
	s.remoteMu.Lock()
	if !s.lastKeyReq.IsZero() && now.Sub(s.lastKeyReq) < keyFrameRequestInterval {
		s.remoteMu.Unlock()
		return
	}
	s.lastKeyReq = now
	s.remoteMu.Unlock()

	s.vwMu.Lock()
	v := s.viewer
	s.vwMu.Unlock()
	if v != nil {
		go func() { _ = v.RequestKeyFrame() }()
	}
}

// injector lazily creates the platform injector. On platforms without one the
// returned value is nil and injErr explains why.
func (s *Service) injector() input.Injector {
	s.injOnce.Do(func() {
		if s.newInjector != nil {
			s.inj, s.injErr = s.newInjector()
			return
		}
		s.inj, s.injErr = input.New()
	})
	return s.inj
}

// syncScreens pushes the current monitor geometry to the injector so normalized
// coordinates land on the right display, and returns the same geometry in wire
// form so viewers can offer a display picker. Cheap and idempotent; called
// whenever the capture pipeline starts, since that is when the list is refreshed.
//
// It deliberately does not touch hostMu: StartHost calls it while holding that
// lock.
func (s *Service) syncScreens() []protocol.Monitor {
	c := s.capturerInstance()
	if c == nil {
		return nil
	}
	monitors, err := c.Monitors()
	if err != nil {
		return nil
	}

	screens := make([]input.Screen, 0, len(monitors))
	advertised := make([]protocol.Monitor, 0, len(monitors))
	for _, m := range monitors {
		screens = append(screens, input.Screen{ID: m.ID, X: m.X, Y: m.Y, Width: m.Width, Height: m.Height})
		advertised = append(advertised, protocol.Monitor{
			ID: m.ID, Name: m.Name, X: m.X, Y: m.Y,
			Width: m.Width, Height: m.Height, Primary: m.Primary,
		})
	}

	if in := s.injector(); in != nil {
		if aware, ok := in.(input.ScreenAware); ok {
			aware.SetScreens(screens)
		}
	}
	return advertised
}

// advertiseMonitors pushes the display list to connected viewers.
func (s *Service) advertiseMonitors(list []protocol.Monitor) {
	if len(list) == 0 {
		return
	}
	s.hostMu.Lock()
	h := s.host
	s.hostMu.Unlock()
	if h != nil {
		h.SetMonitors(list)
	}
}

// selectMonitor handles a viewer asking for a different display: capture is
// restarted on it with the options that were already negotiated.
func (s *Service) selectMonitor(monitorID int) {
	// Serialized: two viewers clicking different displays at once must not race
	// two capture loops into existence.
	s.selectMu.Lock()
	defer s.selectMu.Unlock()

	c := s.capturerInstance()
	if c == nil {
		return
	}
	monitors, err := c.Monitors()
	if err != nil {
		log.Printf("host: select monitor %d: %v", monitorID, err)
		return
	}
	known := false
	for _, m := range monitors {
		if m.ID == monitorID {
			known = true
			break
		}
	}
	if !known {
		log.Printf("host: select monitor: unknown id %d", monitorID)
		return
	}

	s.pvMu.Lock()
	opts, running := s.lastPreview, s.pvStats.Running
	s.pvMu.Unlock()
	if !running {
		return
	}
	if opts.MonitorID == monitorID {
		return
	}
	opts.MonitorID = monitorID
	if err := s.StartPreview(opts); err != nil {
		log.Printf("host: switch to monitor %d: %v", monitorID, err)
		return
	}
	log.Printf("host: streaming monitor %d on viewer request", monitorID)
}

// SendInput forwards one input event to the connected host. The UI calls this
// for every mouse/key event, so it stays non-blocking.
func (s *Service) SendInput(ev protocol.InputEvent) error {
	s.vwMu.Lock()
	v := s.viewer
	s.vwMu.Unlock()
	if v == nil {
		s.inputSendErrs.Add(1)
		return errors.New("app: not connected")
	}
	if err := v.SendInput(ev); err != nil {
		if n := s.inputSendErrs.Add(1); n <= 3 {
			log.Printf("viewer: send input: %v", err)
		}
		return err
	}
	s.inputSent.Add(1)
	return nil
}

// SetClipboardEnabled turns clipboard sync on or off in both directions. Text
// already on either clipboard is left alone.
func (s *Service) SetClipboardEnabled(on bool) error {
	s.syncer().SetEnabled(on)
	// Re-baseline so re-enabling does not push whatever accumulated meanwhile.
	if on {
		s.syncer().Poll()
	}
	return nil
}

// TestInject moves the cursor through the real injector, bypassing the network.
// It separates "injection is blocked on this machine" (antivirus, missing
// desktop access) from "the events never got here".
func (s *Service) TestInject() error {
	in := s.injector()
	if in == nil {
		return input.ErrUnsupported
	}
	return in.Move(-1, 0.15, 0.15)
}

// TestRemoteInput sends one synthetic mouse move to the connected host. It
// separates "the webview never captured the event" from "the event never
// survived the trip".
func (s *Service) TestRemoteInput() error {
	v := s.currentViewer()
	if v == nil {
		return viewer.ErrNotConnected
	}
	return s.SendInput(protocol.InputEvent{
		Kind:    protocol.InputMouseMove,
		Monitor: s.RemoteStats().MonitorID,
		X:       0.15,
		Y:       0.15,
	})
}

// SetInputEnabled lets the user cut remote control while keeping the video
// stream alive ("看可以，别动我的鼠标").
func (s *Service) SetInputEnabled(on bool) error {
	s.inputOn.Store(on)
	s.hostMu.Lock()
	h := s.host
	s.hostMu.Unlock()
	if h != nil {
		h.SetInputEnabled(on)
	}
	return nil
}

// identity lazily loads (or creates) the persistent TLS identity.
func (s *Service) identity() (*transport.Identity, error) {
	s.identOnce.Do(func() {
		dir := s.certDir
		if dir == "" {
			var err error
			dir, err = transport.DefaultCertDir()
			if err != nil {
				s.identErr = err
				return
			}
		}
		s.ident, s.identErr = transport.LoadOrCreateIdentity(dir)
	})
	return s.ident, s.identErr
}

// StartHost starts listening for viewers and returns the pairing code.
func (s *Service) StartHost(port int) (string, error) {
	s.hostMu.Lock()
	defer s.hostMu.Unlock()
	if s.host != nil {
		return s.GetPairingCode(), nil
	}
	ident, err := s.identity()
	if err != nil {
		return "", err
	}
	s.mu.RLock()
	cfg := s.cfg
	s.mu.RUnlock()
	if port < 0 || port > 65535 {
		port = cfg.Port
	}
	if port < 0 || port > 65535 {
		port = 5900
	}

	code, err := s.newPairingCode(6)
	if err != nil {
		return "", err
	}

	caps := protocol.CapVideo | protocol.CapMultiMon | protocol.CapClipboard
	if s.injector() != nil {
		caps |= protocol.CapInput | protocol.CapRelativeMouse
	}
	h, err := host.Start(host.Options{
		Version:         Version,
		DeviceName:      cfg.DeviceName,
		Platform:        runtime.GOOS + "/" + runtime.GOARCH,
		Capabilities:    caps,
		Addr:            fmt.Sprintf("%s:%d", cfg.ListenAddr, port),
		Code:            code,
		Identity:        ident,
		Manager:         s.mgr,
		Injector:        s.injector(),
		OnClipboard:     s.applyRemoteClipboard,
		OnSelectMonitor: s.selectMonitor,
		OnSessionChange: s.onHostSessions,
		OnRequestKeyFrame: func() {
			s.forceFull.Store(true)
		},
	})
	if err != nil {
		return "", err
	}
	h.SetInputEnabled(s.inputOn.Load())
	s.host = h
	// The monitor list feeds coordinate mapping and the viewer's picker; refresh
	// it before the first remote click can arrive.
	h.SetMonitors(s.syncScreens())
	log.Printf("host: listening on %s (fingerprint %s)", h.Addr(), transport.FormatFingerprint(ident.Fingerprint))
	return code, nil
}

// StopHost stops listening and drops all sessions.
func (s *Service) StopHost() error {
	s.hostMu.Lock()
	h := s.host
	s.host = nil
	s.hostMu.Unlock()
	if h == nil {
		return nil
	}
	return h.Close()
}

// GetPairingCode returns the current pairing code, if any.
func (s *Service) GetPairingCode() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg.PairingCode
}

// Connect dials a host as the viewer role. addr is "host:port" or a bare host,
// in which case the configured port is used.
func (s *Service) Connect(addr, code string) error {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return errors.New("app: host address is required")
	}
	s.mu.RLock()
	cfg := s.cfg
	s.mu.RUnlock()
	if _, _, err := net.SplitHostPort(addr); err != nil {
		addr = fmt.Sprintf("%s:%d", addr, cfg.Port)
	}

	// The dial can take seconds, so it happens without the lock: the UI polls
	// Status() every second and must stay responsive while connecting.
	s.vwMu.Lock()
	busy := s.viewer != nil
	s.vwMu.Unlock()
	if busy {
		return errors.New("app: already connected")
	}

	// The close callback needs the viewer itself, which only exists after the
	// dial returns; the pointer is published through an atomic so a session that
	// dies during the handshake still clears the right handle.
	var self atomic.Pointer[viewer.Viewer]

	v, err := viewer.Connect(viewer.Options{
		Version:           Version,
		DeviceName:        cfg.DeviceName,
		Platform:          runtime.GOOS + "/" + runtime.GOARCH,
		Capabilities:      protocol.CapVideo | protocol.CapInput | protocol.CapClipboard,
		Addr:              addr,
		Code:              strings.TrimSpace(code),
		ExpectFingerprint: "", // TOFU: adopted on first contact
		Manager:           s.mgr,
		OnFrame:           s.onRemoteFrame,
		OnClipboard:       s.applyRemoteClipboard,
		OnMonitors:        s.onRemoteMonitors,
		// The host can disappear at any time; dropping the handle keeps Status()
		// from reporting a session that no longer exists. It must not touch
		// s.viewer here, because the field is only set after Connect returns.
		OnClose: func() { s.dropViewer(self.Load()) },
	})
	if err != nil {
		return err
	}

	s.vwMu.Lock()
	if s.viewer != nil {
		s.vwMu.Unlock()
		_ = v.Close()
		return errors.New("app: already connected")
	}
	s.viewer = v
	s.vwMu.Unlock()
	self.Store(v)
	if v.Closed() {
		s.dropViewer(v)
		return errors.New("app: connection closed during handshake")
	}

	log.Printf("viewer: connected to %s (%s)", addr, v.PeerName())
	return nil
}

// Disconnect ends the viewer session.
func (s *Service) Disconnect() error {
	s.vwMu.Lock()
	v := s.viewer
	s.viewer = nil
	s.vwMu.Unlock()
	s.resetRemoteStats()
	if v == nil {
		return nil
	}
	return v.Close()
}

// newPairingCode generates and stores a fresh code.
func (s *Service) newPairingCode(digits int) (string, error) {
	code, err := auth.GenerateCode(digits)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	s.cfg.PairingCode = code
	s.mu.Unlock()
	return code, nil
}

// GetConfig returns the current configuration.
func (s *Service) GetConfig() config.Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg
}

// SetConfig validates and stores a new configuration.
func (s *Service) SetConfig(c config.Config) error {
	if c.Port < 1 || c.Port > 65535 {
		return fmt.Errorf("port out of range: %d", c.Port)
	}
	if c.ListenAddr == "" {
		c.ListenAddr = "0.0.0.0"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cfg = c
	return nil
}

// GeneratePairingCode creates a fresh numeric pairing code and stores it.
func (s *Service) GeneratePairingCode(digits int) (string, error) {
	if digits == 0 {
		digits = 6
	}
	code, err := s.newPairingCode(digits)
	if err != nil {
		return "", err
	}
	// Keep a running host in sync, otherwise the new code would be rejected.
	s.hostMu.Lock()
	if h := s.host; h != nil {
		h.SetCode(code)
	}
	s.hostMu.Unlock()
	return code, nil
}

// ListMonitors enumerates the displays available for capture.
func (s *Service) ListMonitors() ([]capture.Monitor, error) {
	c := s.capturerInstance()
	if c == nil {
		return nil, s.captureError()
	}
	return c.Monitors()
}

// StartPreview begins capturing, encoding and publishing frames.
func (s *Service) StartPreview(opts PreviewOptions) error {
	c := s.capturerInstance()
	if c == nil {
		return s.captureError()
	}
	opts = opts.normalized()
	// Monitors may have changed since StartHost; refresh the injector mapping and
	// tell viewers about any new or resized display.
	s.advertiseMonitors(s.syncScreens())

	s.stopPreview()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})

	s.pvMu.Lock()
	s.pvCancel = cancel
	s.pvDone = done
	s.pvStats = PreviewStats{Running: true, MonitorID: opts.MonitorID, Quality: opts.Quality}
	s.lastPreview = opts
	s.pvMu.Unlock()
	s.forceFull.Store(false)

	go s.previewLoop(ctx, done, c, opts)
	return nil
}

// StopPreview stops the capture loop. It is safe to call when not running.
func (s *Service) StopPreview() error {
	s.stopPreview()
	return nil
}

// PreviewStats returns a snapshot of the capture loop statistics.
func (s *Service) PreviewStats() PreviewStats {
	s.pvMu.Lock()
	defer s.pvMu.Unlock()
	return s.pvStats
}

func (s *Service) capturerInstance() capture.Capturer {
	s.captureOnce.Do(func() {
		newFn := s.newCapturer
		if newFn == nil {
			newFn = capture.New
		}
		s.capturer, s.captureErr = newFn()
	})
	return s.capturer
}

func (s *Service) captureError() error {
	if s.captureErr != nil {
		return s.captureErr
	}
	return capture.ErrUnsupported
}

func (s *Service) stopPreview() {
	s.pvMu.Lock()
	cancel, done := s.pvCancel, s.pvDone
	s.pvCancel, s.pvDone = nil, nil
	s.pvMu.Unlock()

	if cancel == nil {
		return
	}
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
	}
	s.pvMu.Lock()
	s.pvStats.Running = false
	s.pvMu.Unlock()
}

func (s *Service) previewLoop(ctx context.Context, done chan struct{}, c capture.Capturer, opts PreviewOptions) {
	defer close(done)

	enc := encode.NewDiffer(opts.Quality, opts.Scale)
	baseQuality := opts.Quality
	minQuality := baseQuality - 30
	if minQuality < 40 {
		minQuality = 40
	}
	if minQuality > baseQuality {
		minQuality = baseQuality
	}
	curQuality := baseQuality
	interval := time.Second / time.Duration(opts.TargetFPS)

	const (
		idleInterval = 500 * time.Millisecond
		// targetBps is the soft bandwidth budget used to trim JPEG quality
		// when a viewer is attached. Quality recovers once traffic drops.
		targetBps     = 2_500_000.0 / 8.0 // 2.5 Mbps in bytes per second
		adaptCooldown = 2 * time.Second
	)

	var (
		frames        uint64       // frames published in the current reporting window
		skipped       uint64       // unchanged captures skipped so far
		window        = time.Now() // start of the current reporting window
		bytesWin      int
		lastAdapt     = time.Now()
		lastW, lastH  int
		lastHeartbeat time.Time
		localDirty    bool
		seq           uint64
		errDelay      = 200 * time.Millisecond
	)

	// fail records the error and backs off; it reports whether the loop should
	// continue.
	fail := func(err error) bool {
		s.updateStats(func(st *PreviewStats) { st.LastError = err.Error() })
		select {
		case <-ctx.Done():
			return false
		case <-time.After(errDelay):
			return true
		}
	}

	for ctx.Err() == nil {
		frameStart := time.Now()
		frame, err := c.Capture(opts.MonitorID)
		captureDur := time.Since(frameStart)
		if err != nil {
			if !fail(err) {
				break
			}
			continue
		}

		forceFull := s.forceFull.Swap(false)
		encStart := time.Now()
		res, changed, err := enc.Encode(frame.Image, forceFull)
		encodeDur := time.Since(encStart)
		if err != nil {
			if !fail(err) {
				break
			}
			continue
		}

		var publishErr error
		if !changed {
			skipped++
			// Let the viewer know the stream is alive without sending pixels.
			if lastW > 0 && (lastHeartbeat.IsZero() || time.Since(lastHeartbeat) >= idleInterval) {
				s.broadcastVideo(protocol.VideoFrameHeader{
					MonitorID:   frame.MonitorID,
					Codec:       protocol.CodecIdle,
					Width:       lastW,
					Height:      lastH,
					TimestampNS: frame.TimestampNS,
				}, nil)
				lastHeartbeat = frameStart
			}
			// If the local preview was hidden while tile updates were sent, build
			// one full frame as soon as someone starts watching again.
			if localDirty && lastW > 0 && s.hub != nil && s.hub.SubscriberCount() > 0 {
				if full, ferr := enc.EncodeCurrentFull(); ferr != nil {
					publishErr = ferr
				} else {
					s.hub.Publish(preview.Frame{
						JPEG:        full.Data,
						Width:       lastW,
						Height:      lastH,
						TimestampNS: frame.TimestampNS,
					})
					localDirty = false
				}
			}
			s.updateStats(func(st *PreviewStats) {
				st.Running = true
				st.MonitorID = frame.MonitorID
				st.CaptureMS = float64(captureDur.Microseconds()) / 1000
				st.EncodeMS = float64(encodeDur.Microseconds()) / 1000
				st.Skipped = skipped
				if publishErr != nil {
					st.LastError = publishErr.Error()
				} else {
					st.LastError = ""
				}
			})
		} else {
			var wireBytes int
			hdr := protocol.VideoFrameHeader{
				MonitorID:   frame.MonitorID,
				Width:       res.Width,
				Height:      res.Height,
				TimestampNS: frame.TimestampNS,
				Seq:         seq,
			}
			var payload []byte
			var packErr error
			if res.Full {
				hdr.Codec = protocol.CodecJPEG
				hdr.KeyFrame = true // every full JPEG is independently decodable
				payload = res.Data
			} else {
				hdr.Codec = protocol.CodecJPEGTiles
				tiles := make([]protocol.Tile, len(res.Tiles))
				parts := make([][]byte, len(res.Tiles))
				for i, sp := range res.Tiles {
					tiles[i] = protocol.Tile{
						X:      sp.Rect.X,
						Y:      sp.Rect.Y,
						Width:  sp.Rect.Width,
						Height: sp.Rect.Height,
					}
					parts[i] = res.Data[sp.Offset : sp.Offset+sp.Length]
				}
				payload, packErr = protocol.PackTiles(tiles, parts)
			}
			if packErr != nil {
				// Force a full frame next iteration: the reference advanced but
				// the viewer never saw it.
				enc.Reset()
				s.updateStats(func(st *PreviewStats) { st.LastError = packErr.Error() })
			} else {
				wireBytes = len(payload)
				seq++
				s.broadcastVideo(hdr, payload)

				// The local preview and the viewer's loopback MJPEG server need a
				// complete JPEG. Full frames already are one; tile frames are
				// composited only when somebody is watching the local preview, so
				// an unattended host does not pay for a second full JPEG encode.
				if res.Full {
					if s.hub != nil {
						s.hub.Publish(preview.Frame{
							JPEG:        res.Data,
							Width:       res.Width,
							Height:      res.Height,
							TimestampNS: frame.TimestampNS,
						})
					}
					localDirty = false
				} else if s.hub != nil && s.hub.SubscriberCount() > 0 {
					if full, ferr := enc.EncodeCurrentFull(); ferr != nil {
						publishErr = ferr
					} else {
						s.hub.Publish(preview.Frame{
							JPEG:        full.Data,
							Width:       res.Width,
							Height:      res.Height,
							TimestampNS: frame.TimestampNS,
						})
						localDirty = false
					}
				} else {
					localDirty = true
				}

				frames++
				bytesWin += wireBytes
				lastW, lastH = res.Width, res.Height
				lastHeartbeat = frameStart
				s.updateStats(func(st *PreviewStats) {
					st.Running = true
					st.MonitorID = frame.MonitorID
					st.Width = res.Width
					st.Height = res.Height
					st.CaptureMS = float64(captureDur.Microseconds()) / 1000
					st.EncodeMS = float64(encodeDur.Microseconds()) / 1000
					st.Frames++
					st.Skipped = skipped
					st.Quality = enc.Quality()
					st.LastBytes = wireBytes
					if publishErr != nil {
						st.LastError = publishErr.Error()
					} else {
						st.LastError = ""
					}
				})
			}
		}

		if elapsed := time.Since(window); elapsed >= time.Second {
			fps := float64(frames) / elapsed.Seconds()
			bytesPerSec := float64(bytesWin) / elapsed.Seconds()
			if s.hasRemoteViewers() {
				if bytesPerSec > targetBps*1.1 && curQuality > minQuality {
					curQuality -= 5
					if curQuality < minQuality {
						curQuality = minQuality
					}
					enc.SetQuality(curQuality)
					lastAdapt = time.Now()
				} else if bytesPerSec < targetBps*0.7 && curQuality < baseQuality && time.Since(lastAdapt) >= adaptCooldown {
					curQuality += 2
					if curQuality > baseQuality {
						curQuality = baseQuality
					}
					enc.SetQuality(curQuality)
					lastAdapt = time.Now()
				}
			} else if curQuality != baseQuality {
				// No viewer is consuming the stream: restore the requested quality.
				curQuality = baseQuality
				enc.SetQuality(curQuality)
			}
			s.updateStats(func(st *PreviewStats) {
				st.FPS = fps
				st.Quality = enc.Quality()
			})
			frames = 0
			bytesWin = 0
			window = time.Now()
		}

		if wait := interval - time.Since(frameStart); wait > 0 {
			select {
			case <-ctx.Done():
			case <-time.After(wait):
			}
		}
	}

	s.updateStats(func(st *PreviewStats) { st.Running = false })
}

// hasRemoteViewers reports whether anyone is consuming the host stream. The
// adaptive quality control only runs while a viewer is attached.
func (s *Service) hasRemoteViewers() bool {
	s.hostMu.Lock()
	h := s.host
	s.hostMu.Unlock()
	return h != nil && h.ActiveSessions() > 0
}

func (s *Service) updateStats(fn func(*PreviewStats)) {
	s.pvMu.Lock()
	fn(&s.pvStats)
	s.pvMu.Unlock()
}

// broadcastVideo forwards a frame to every connected viewer. It is a no-op when
// the host is not running, so the local preview keeps working standalone.
func (s *Service) broadcastVideo(hdr protocol.VideoFrameHeader, jpeg []byte) {
	s.hostMu.Lock()
	h := s.host
	s.hostMu.Unlock()
	if h == nil {
		return
	}
	h.BroadcastVideo(hdr, jpeg)
}

// onHostSessions starts streaming when the first viewer connects and stops it
// once the last one leaves, but only when the stream was started implicitly. A
// preview the user started by hand is left alone.
func (s *Service) onHostSessions(active int) {
	if active > 0 {
		s.pvMu.Lock()
		running := s.pvStats.Running
		s.pvMu.Unlock()
		if running {
			return
		}
		if err := s.StartPreview(PreviewOptions{}); err != nil {
			log.Printf("host: auto-start streaming: %v", err)
			return
		}
		s.pvMu.Lock()
		s.autoStream = true
		s.pvMu.Unlock()
		log.Printf("host: %d viewer(s) connected, streaming started", active)
		return
	}

	s.pvMu.Lock()
	auto := s.autoStream
	s.autoStream = false
	s.pvMu.Unlock()
	if auto {
		s.StopPreview()
		log.Printf("host: no viewers left, streaming stopped")
	}
}

// ServiceShutdown implements application.ServiceShutdown.
func (s *Service) ServiceShutdown() error {
	_ = s.Disconnect()
	_ = s.StopHost()
	s.stopClipboardWatch()
	s.stopPreview()
	if s.capturer != nil {
		_ = s.capturer.Close()
		s.capturer = nil
	}
	if s.media != nil {
		_ = s.media.Close()
		s.media = nil
	}
	return nil
}
