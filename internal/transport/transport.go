// Package transport provides the network endpoints for host and viewer.
//
// M0 uses plain TCP. M2 will wrap these connections in TLS 1.3 with a
// self-signed certificate and fingerprint pinning (TOFU).
package transport

import (
	"net"
	"time"
)

// Server listens for incoming viewer connections on the host.
type Server struct {
	ln net.Listener
}

// Listen starts a TCP listener on addr (e.g. ":5900").
func Listen(addr string) (*Server, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	return &Server{ln: ln}, nil
}

// Addr reports the bound address.
func (s *Server) Addr() net.Addr { return s.ln.Addr() }

// Accept waits for the next viewer connection.
func (s *Server) Accept() (net.Conn, error) { return s.ln.Accept() }

// Close stops the listener.
func (s *Server) Close() error { return s.ln.Close() }

// Dial connects to a host with the given timeout.
func Dial(addr string, timeout time.Duration) (net.Conn, error) {
	return net.DialTimeout("tcp", addr, timeout)
}
