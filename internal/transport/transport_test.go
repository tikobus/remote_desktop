package transport

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mogu/remotedesk/internal/protocol"
)

func TestLoadOrCreateIdentityIsStable(t *testing.T) {
	dir := t.TempDir()

	first, err := LoadOrCreateIdentity(dir)
	if err != nil {
		t.Fatalf("create identity: %v", err)
	}
	if !first.Generated {
		t.Fatal("first call should generate a certificate")
	}
	if len(first.Fingerprint) != 64 {
		t.Fatalf("fingerprint length = %d, want 64", len(first.Fingerprint))
	}

	second, err := LoadOrCreateIdentity(dir)
	if err != nil {
		t.Fatalf("reload identity: %v", err)
	}
	if second.Generated {
		t.Fatal("second call should reuse the certificate")
	}
	if second.Fingerprint != first.Fingerprint {
		t.Fatalf("fingerprint changed: %s != %s", second.Fingerprint, first.Fingerprint)
	}
}

func TestListenDialRoundTrip(t *testing.T) {
	id, err := LoadOrCreateIdentity(t.TempDir())
	if err != nil {
		t.Fatalf("identity: %v", err)
	}
	srv, err := Listen("127.0.0.1:0", id)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer srv.Close()

	type readResult struct {
		ping protocol.Ping
		conn *Conn
		err  error
	}
	accepted := make(chan readResult, 1)
	go func() {
		c, err := srv.Accept()
		if err != nil {
			accepted <- readResult{err: err}
			return
		}
		// The TLS handshake is lazy: it only runs once a side reads or
		// writes, so the test server must read before dialing can finish.
		_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
		var p protocol.Ping
		err = c.ReadJSON(protocol.MsgPing, &p)
		accepted <- readResult{ping: p, conn: c, err: err}
	}()

	conn, fp, err := Dial(srv.Addr().String(), 3*time.Second, id.Fingerprint)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	if fp != id.Fingerprint {
		t.Fatalf("fingerprint = %s, want %s", fp, id.Fingerprint)
	}

	if err := conn.WriteJSON(protocol.MsgPing, protocol.Ping{Seq: 7, TimestampNS: 42}); err != nil {
		t.Fatalf("write: %v", err)
	}

	got := <-accepted
	if got.err != nil {
		t.Fatalf("server read: %v", got.err)
	}
	defer got.conn.Close()
	if got.ping.Seq != 7 || got.ping.TimestampNS != 42 {
		t.Fatalf("ping payload = %+v", got.ping)
	}
}

func TestDialRejectsWrongFingerprint(t *testing.T) {
	id, err := LoadOrCreateIdentity(t.TempDir())
	if err != nil {
		t.Fatalf("identity: %v", err)
	}
	srv, err := Listen("127.0.0.1:0", id)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer srv.Close()
	go func() {
		if c, err := srv.Accept(); err == nil {
			_, _ = c.ReadFrame() // drive the handshake to completion
			_ = c.Close()
		}
	}()

	_, _, err = Dial(srv.Addr().String(), 3*time.Second, strings.Repeat("ab", 32))
	if err == nil {
		t.Fatal("dial with wrong fingerprint should fail")
	}
	if !strings.Contains(err.Error(), "fingerprint mismatch") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestReadJSONRejectsWrongType(t *testing.T) {
	id, err := LoadOrCreateIdentity(t.TempDir())
	if err != nil {
		t.Fatalf("identity: %v", err)
	}
	srv, err := Listen("127.0.0.1:0", id)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer srv.Close()
	go func() {
		if c, err := srv.Accept(); err == nil {
			_ = c.WriteJSON(protocol.MsgPong, protocol.Pong{Seq: 1})
			c.Close()
		}
	}()

	conn, _, err := Dial(srv.Addr().String(), 3*time.Second, "")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	var p protocol.Ping
	err = conn.ReadJSON(protocol.MsgPing, &p)
	var uf *UnexpectedFrameError
	if !IsUnexpectedFrame(err, &uf) {
		t.Fatalf("want UnexpectedFrameError, got %v", err)
	}
	if uf.Want != protocol.MsgPing || uf.Got != protocol.MsgPong {
		t.Fatalf("unexpected frame types: %+v", uf)
	}
}

func TestDefaultCertDir(t *testing.T) {
	dir, err := DefaultCertDir()
	if err != nil {
		t.Skipf("no user config dir: %v", err)
	}
	if !strings.Contains(filepath.Base(dir), "tls") {
		t.Fatalf("cert dir = %s", dir)
	}
}

func TestFormatFingerprint(t *testing.T) {
	got := FormatFingerprint("abcdef0123456789")
	if got != "abcd ef01 2345 6789" {
		t.Fatalf("FormatFingerprint = %q", got)
	}
}
