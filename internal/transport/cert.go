package transport

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Identity is the host's long-lived TLS identity. Peers authenticate it by
// fingerprint instead of by a CA chain, so the certificate only needs to be
// stable — not publicly trusted.
type Identity struct {
	Cert        tls.Certificate
	Fingerprint string // lowercase hex SHA-256 of the DER certificate
	Generated   bool   // true when the certificate was created by this call
}

// DefaultCertDir returns the per-user directory where the identity is stored.
func DefaultCertDir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("transport: locate config dir: %w", err)
	}
	return filepath.Join(base, "RemoteDesk", "tls"), nil
}

// LoadOrCreateIdentity reads the identity from dir, creating a self-signed
// certificate on first use. Keeping it stable is what makes fingerprint
// pinning (TOFU) usable: a per-run certificate would look like a new host to
// every peer on every start.
func LoadOrCreateIdentity(dir string) (*Identity, error) {
	certPath := filepath.Join(dir, "cert.pem")
	keyPath := filepath.Join(dir, "key.pem")

	cert, err := tls.LoadX509KeyPair(certPath, keyPath)
	switch {
	case err == nil:
		fp, err := FingerprintOf(cert)
		if err != nil {
			return nil, err
		}
		return &Identity{Cert: cert, Fingerprint: fp}, nil
	case errors.Is(err, os.ErrNotExist):
		// fall through and generate
	default:
		return nil, fmt.Errorf("transport: load identity: %w", err)
	}

	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("transport: create cert dir: %w", err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("transport: generate key: %w", err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, fmt.Errorf("transport: serial: %w", err)
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "RemoteDesk", Organization: []string{"RemoteDesk"}},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.AddDate(10, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              []string{"localhost", "remotedesk.local"},
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, fmt.Errorf("transport: create certificate: %w", err)
	}

	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, fmt.Errorf("transport: marshal key: %w", err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})

	if err := os.WriteFile(certPath, certPEM, 0o600); err != nil {
		return nil, fmt.Errorf("transport: write certificate: %w", err)
	}
	if err := os.WriteFile(keyPath, keyPEM, 0o600); err != nil {
		return nil, fmt.Errorf("transport: write key: %w", err)
	}

	cert, err = tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, fmt.Errorf("transport: reload identity: %w", err)
	}
	return &Identity{
		Cert:        cert,
		Fingerprint: FingerprintDER(der),
		Generated:   true,
	}, nil
}

// FingerprintOf hashes the leaf certificate of an established connection.
func FingerprintOf(cert tls.Certificate) (string, error) {
	if len(cert.Certificate) == 0 {
		return "", errors.New("transport: certificate has no leaf")
	}
	return FingerprintDER(cert.Certificate[0]), nil
}

// FingerprintDER returns the lowercase hex SHA-256 of a DER certificate.
func FingerprintDER(der []byte) string {
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:])
}

// FormatFingerprint groups a hex fingerprint for display: "ab12 cd34 ...".
func FormatFingerprint(fp string) string {
	var b strings.Builder
	for i := 0; i < len(fp); i += 4 {
		if i > 0 {
			b.WriteByte(' ')
		}
		end := min(i+4, len(fp))
		b.WriteString(fp[i:end])
	}
	return b.String()
}

// serverTLSConfig wraps the identity for listening.
func serverTLSConfig(id *Identity) *tls.Config {
	return &tls.Config{
		Certificates: []tls.Certificate{id.Cert},
		MinVersion:   tls.VersionTLS13,
	}
}

// clientTLSConfig trusts nothing by CA: the peer is identified purely by the
// certificate fingerprint. When expect is empty the connection is accepted and
// the observed fingerprint is reported back to the caller, which is the
// "trust on first use" half of pinning.
func clientTLSConfig(expect string, observed *string) *tls.Config {
	return &tls.Config{
		MinVersion:         tls.VersionTLS13,
		InsecureSkipVerify: true, // identity is checked by fingerprint below
		VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			if len(rawCerts) == 0 {
				return errors.New("transport: peer sent no certificate")
			}
			fp := FingerprintDER(rawCerts[0])
			if observed != nil {
				*observed = fp
			}
			if expect != "" && !strings.EqualFold(expect, fp) {
				return fmt.Errorf("transport: fingerprint mismatch: peer is %s, expected %s", fp, expect)
			}
			return nil
		},
	}
}
