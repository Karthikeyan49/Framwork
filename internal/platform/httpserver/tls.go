package httpserver

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"os"
	"sync/atomic"
	"time"
)

const (
	tlsPollInterval = 5 * time.Second
	tlsExpiryNotice = 14 * 24 * time.Hour
	maxTLSFileBytes = 1 << 20
)

// TLSOptions contains operator-owned configuration for one listener. The zero
// value keeps the listener on HTTP. MinVersion accepts 1.2 or 1.3 (the default).
type TLSOptions struct {
	CertFile, KeyFile, ClientCAFile, MinVersion string
}

// TLS serves with a fixed protocol and client trust configuration and a
// replaceable server certificate. Each instance serves a single listener.
type TLS struct {
	options TLSOptions
	config  *tls.Config
	logger  *slog.Logger
	active  atomic.Pointer[tls.Certificate]
	// Only the polling goroutine uses these after the initial load.
	digest      [2][sha256.Size]byte
	warned      bool
	lastFailure string
}

// LoadTLS validates startup material before opening a listener. Its errors
// carry fixed reasons and never include file paths, PEM or parser diagnostics.
func LoadTLS(options TLSOptions, logger *slog.Logger) (*TLS, error) {
	if options == (TLSOptions{}) {
		return nil, nil
	}
	if options.CertFile == "" || options.KeyFile == "" {
		return nil, errors.New("server TLS requires both certificate and private key files")
	}
	config := &tls.Config{
		MinVersion: tls.VersionTLS13,
		CipherSuites: []uint16{
			tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256,
			tls.TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384,
			tls.TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305_SHA256,
			tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256,
			tls.TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384,
			tls.TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305_SHA256,
		},
		// Each new connection presents the current certificate even if the
		// client has cached session state from before a rotation.
		SessionTicketsDisabled: true,
	}
	switch options.MinVersion {
	case "", "1.3":
	case "1.2":
		config.MinVersion = tls.VersionTLS12
	default:
		return nil, errors.New("server TLS minimum version must be 1.2 or 1.3")
	}
	if options.ClientCAFile != "" {
		pem, err := readTLSFile(options.ClientCAFile, false)
		pool := x509.NewCertPool()
		if err != nil || !pool.AppendCertsFromPEM(pem) {
			return nil, errors.New("TLS client CA bundle is unavailable or invalid")
		}
		config.ClientAuth = tls.RequireAndVerifyClientCert
		config.ClientCAs = pool
	}
	serverTLS := &TLS{options: options, config: config, logger: logger}
	if _, err := serverTLS.refresh(); err != nil {
		return nil, err
	}
	config.GetCertificate = func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
		cert := serverTLS.active.Load()
		if err := checkTLSLeaf(cert.Leaf, time.Now()); err != nil {
			return nil, err
		}
		return cert, nil
	}
	return serverTLS, nil
}

// Serve runs HTTP with no TLS configuration and HTTPS only otherwise. ServeTLS
// configures HTTP/2 and refuses cleartext before invoking any route handler.
func (s *TLS) Serve(server *http.Server, listener net.Listener) error {
	if s == nil {
		return server.Serve(listener)
	}
	defer listener.Close()
	server.TLSConfig = s.config
	server.Protocols = new(http.Protocols)
	server.Protocols.SetHTTP1(true)
	server.Protocols.SetHTTP2(true)
	// Handshake and parser failures can include untrusted peer details. The
	// common HTTP middleware continues to emit sanitized request logs.
	server.ErrorLog = log.New(io.Discard, "", 0)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.watch(ctx, tlsPollInterval)
	return server.ServeTLS(listener, "", "")
}

func (s *TLS) watch(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.reload()
		}
	}
}

func (s *TLS) reload() {
	changed, err := s.refresh()
	if err != nil {
		if reason := err.Error(); reason != s.lastFailure {
			s.logger.Warn("TLS certificate reload failed; keeping last good pair", "reason", reason)
			s.lastFailure = reason
		}
	} else if changed || s.lastFailure != "" {
		s.logger.Info("TLS certificate files validated", "pair_changed", changed)
		s.lastFailure = ""
	}
}

func (s *TLS) refresh() (bool, error) {
	// Assess the currently served leaf even while the replacement is invalid.
	if current := s.active.Load(); current != nil {
		s.warnExpiry(current.Leaf)
	}
	certPEM, err := readTLSFile(s.options.CertFile, false)
	if err != nil {
		return false, errors.New("server TLS certificate file is unavailable or invalid")
	}
	keyPEM, err := readTLSFile(s.options.KeyFile, true)
	if err != nil {
		return false, err
	}
	digest := [2][sha256.Size]byte{sha256.Sum256(certPEM), sha256.Sum256(keyPEM)}
	if digest == s.digest && s.active.Load() != nil {
		return false, nil
	}
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return false, errors.New("server TLS certificate and private key are invalid or do not match")
	}
	if cert.Leaf == nil { // Also support GODEBUG=x509keypairleaf=0.
		cert.Leaf, err = x509.ParseCertificate(cert.Certificate[0])
		if err != nil {
			return false, errors.New("server TLS leaf certificate is invalid")
		}
	}
	if err := checkTLSLeaf(cert.Leaf, time.Now()); err != nil {
		return false, err
	}
	// X509KeyPair checks the leaf and key. Clients parse all included
	// certificates, so malformed intermediates must also block publication.
	for _, der := range cert.Certificate[1:] {
		if _, err := x509.ParseCertificate(der); err != nil {
			return false, errors.New("server TLS certificate chain is invalid")
		}
	}
	old := s.active.Swap(&cert)
	s.digest = digest
	if old == nil || !old.Leaf.Equal(cert.Leaf) {
		s.warned = false
	}
	s.warnExpiry(cert.Leaf)
	return true, nil
}

func checkTLSLeaf(leaf *x509.Certificate, now time.Time) error {
	if now.Before(leaf.NotBefore) {
		return errors.New("server TLS leaf certificate is not yet valid")
	}
	if !now.Before(leaf.NotAfter) {
		return errors.New("server TLS leaf certificate has expired")
	}
	return nil
}

func (s *TLS) warnExpiry(leaf *x509.Certificate) {
	if !s.warned && time.Until(leaf.NotAfter) <= tlsExpiryNotice {
		s.warned = true
		s.logger.Warn("server TLS leaf certificate expires within 14 days", "not_after", leaf.NotAfter.UTC())
	}
}

func readTLSFile(path string, private bool) ([]byte, error) {
	unavailable := errors.New("server TLS private key file is unavailable or invalid")
	// Stat before opening to reject nonregular files on platforms without a
	// nonblocking open. Follow secret-mount symlinks and check the actual file.
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, unavailable
	}
	file, err := openTLSFile(path)
	if err != nil {
		return nil, unavailable
	}
	defer file.Close()
	info, err = file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxTLSFileBytes {
		return nil, unavailable
	}
	if private && !tlsPrivateModeAllowed(info.Mode()) {
		return nil, errors.New("server TLS private key must have owner-only permissions")
	}
	raw, err := io.ReadAll(io.LimitReader(file, maxTLSFileBytes+1))
	if err != nil || len(raw) > maxTLSFileBytes {
		return nil, unavailable
	}
	return raw, nil
}
