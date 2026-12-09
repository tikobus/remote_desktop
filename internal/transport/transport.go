// Package transport provides the network endpoints for host and viewer.
//
// Connections are TLS 1.3 with a self-signed certificate; peers are
// authenticated by certificate fingerprint (trust on first use) rather than by
// a public CA. Above TLS, every connection carries length-prefixed protocol
// frames (see internal/protocol).
package transport

import (
	"crypto/tls"
	"fmt"
	"net"
	"time"
)

// Server listens for incoming viewer connections on the host.
type Server struct {
	ln net.Listener
}

// Listen starts a TLS listener on addr (e.g. ":5900").
func Listen(addr string, id *Identity) (*Server, error) {
	if id == nil {
		return nil, fmt.Errorf("transport: listen: nil identity")
	}
	ln, err := tls.Listen("tcp", addr, serverTLSConfig(id))
	if err != nil {
		return nil, err
	}
	return &Server{ln: ln}, nil
}

// Addr reports the bound address.
func (s *Server) Addr() net.Addr { return s.ln.Addr() }

// Accept waits for the next viewer connection.
func (s *Server) Accept() (*Conn, error) {
	nc, err := s.ln.Accept()
	if err != nil {
		return nil, err
	}
	return newConn(nc), nil
}

// Close stops the listener.
func (s *Server) Close() error { return s.ln.Close() }

// Dial connects to a host with the given timeout and returns the framed
// connection plus the host's observed certificate fingerprint. An empty expect
// accepts any certificate (first contact); a non-empty expect pins it.
func Dial(addr string, timeout time.Duration, expect string) (*Conn, string, error) {
	var observed string
	d := &net.Dialer{Timeout: timeout}
	nc, err := tls.DialWithDialer(d, "tcp", addr, clientTLSConfig(expect, &observed))
	if err != nil {
		return nil, "", err
	}
	return newConn(nc), observed, nil
}
