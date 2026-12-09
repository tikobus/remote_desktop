// Package preview fans encoded frames out to local HTTP viewers.
//
// The frames produced by the capture pipeline are delivered to the UI as a
// multipart/x-mixed-replace MJPEG stream: <img src="/preview/stream"> renders
// it natively, so no per-frame IPC, base64 encoding or JS decoding is needed.
// The same transport will be reused by the remote viewer once the network
// layer lands (M2/M3).
package preview

import (
	"fmt"
	"net/http"
	"strconv"
	"sync"
)

// Frame is one encoded frame plus its dimensions.
type Frame struct {
	JPEG        []byte
	Width       int
	Height      int
	TimestampNS int64
}

// Hub is a broadcast fan-out for the latest frame.
//
// Slow subscribers never block the producer: each subscriber has a one-slot
// buffer and simply skips frames it could not keep up with.
type Hub struct {
	mu    sync.Mutex
	subs  map[int64]chan Frame
	next  int64
	last  *Frame
	count uint64
}

// NewHub returns an empty hub.
func NewHub() *Hub {
	return &Hub{subs: make(map[int64]chan Frame)}
}

// Publish copies f into the hub and fans it out. Copying is required because
// encoders commonly reuse their output buffer across frames.
func (h *Hub) Publish(f Frame) {
	frame := Frame{
		JPEG:        append([]byte(nil), f.JPEG...),
		Width:       f.Width,
		Height:      f.Height,
		TimestampNS: f.TimestampNS,
	}

	h.mu.Lock()
	h.last = &frame
	h.count += uint64(len(frame.JPEG))
	chans := make([]chan Frame, 0, len(h.subs))
	for _, ch := range h.subs {
		chans = append(chans, ch)
	}
	h.mu.Unlock()

	for _, ch := range chans {
		select {
		case ch <- frame:
		default:
			// Drop the stale frame so the subscriber sees the newest one.
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- frame:
			default:
			}
		}
	}
}

// SubscriberCount reports how many clients are attached to the stream.
func (h *Hub) SubscriberCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.subs)
}

// Latest reports the most recent frame, if any.
func (h *Hub) Latest() (Frame, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.last == nil {
		return Frame{}, false
	}
	return *h.last, true
}

// Since returns the number of bytes published so far; used for status output.
func (h *Hub) Bytes() uint64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.count
}

func (h *Hub) subscribe() (int64, chan Frame) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.next++
	id := h.next
	ch := make(chan Frame, 1)
	h.subs[id] = ch
	if h.last != nil {
		ch <- *h.last
	}
	return id, ch
}

func (h *Hub) unsubscribe(id int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	// The channel is intentionally left open: Publish may already hold a
	// reference to it, and sending into a buffered channel nobody reads is
	// harmless, whereas closing it would panic.
	delete(h.subs, id)
}

// ServeHTTP streams frames as multipart/x-mixed-replace until the client goes
// away. It must be mounted behind a path prefix, e.g. /preview/stream.
func (h *Hub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	header := w.Header()
	header.Set("Content-Type", "multipart/x-mixed-replace; boundary=frame")
	header.Set("Cache-Control", "no-store, no-cache, must-revalidate")
	header.Set("Pragma", "no-cache")
	header.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	id, ch := h.subscribe()
	defer h.unsubscribe(id)
	flusher.Flush()

	for {
		select {
		case <-r.Context().Done():
			return
		case f := <-ch:
			if _, err := fmt.Fprintf(w,
				"--frame\r\nContent-Type: image/jpeg\r\nContent-Length: %d\r\n\r\n", len(f.JPEG)); err != nil {
				return
			}
			if _, err := w.Write(f.JPEG); err != nil {
				return
			}
			if _, err := w.Write([]byte("\r\n")); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

// FrameHandler serves the most recent frame as a single JPEG (handy for
// debugging with curl and for the "freeze frame" UI).
func FrameHandler(h *Hub) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f, ok := h.Latest()
		if !ok {
			http.Error(w, "no frame available", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "image/jpeg")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Length", strconv.Itoa(len(f.JPEG)))
		_, _ = w.Write(f.JPEG)
	})
}
