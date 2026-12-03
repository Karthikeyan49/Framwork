package httpserver

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type testCA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	pem  []byte
}

func newTestCA(t *testing.T) testCA {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: t.Name()},
		NotBefore: now.Add(-48 * time.Hour), NotAfter: now.Add(90 * 24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return testCA{cert: cert, key: key, pem: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})}
}

func (ca testCA) roots() *x509.CertPool {
	pool := x509.NewCertPool()
	pool.AddCert(ca.cert)
	return pool
}

type testPair struct{ cert, key []byte }

func (ca testCA) issue(t *testing.T, serial int64, from, until time.Time, usage x509.ExtKeyUsage) testPair {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leaf := &x509.Certificate{
		SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: "tls-content-canary"},
		IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}, NotBefore: from, NotAfter: until,
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{usage},
	}
	der, err := x509.CreateCertificate(rand.Reader, leaf, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return testPair{
		cert: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		key:  pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}),
	}
}

func (ca testCA) serverPair(t *testing.T, serial int64) testPair {
	t.Helper()
	now := time.Now()
	return ca.issue(t, serial, now.Add(-time.Hour), now.Add(30*24*time.Hour), x509.ExtKeyUsageServerAuth)
}

func (pair testPair) files(t *testing.T) TLSOptions {
	t.Helper()
	dir := t.TempDir()
	options := TLSOptions{CertFile: filepath.Join(dir, "tls-path-canary-cert.pem"), KeyFile: filepath.Join(dir, "tls-path-canary-key.pem")}
	writeTLSFixture(t, options.CertFile, pair.cert)
	writeTLSFixture(t, options.KeyFile, pair.key)
	return options
}

func writeTLSFixture(t *testing.T, path string, contents []byte) {
	t.Helper()
	if err := os.WriteFile(path, contents, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestTLSStartupRejectsInvalidConfiguration(t *testing.T) {
	ca := newTestCA(t)
	valid := ca.serverPair(t, 2)
	other := ca.serverPair(t, 3)
	now := time.Now()
	expired := ca.issue(t, 4, now.Add(-48*time.Hour), now.Add(-time.Hour), x509.ExtKeyUsageServerAuth)
	future := ca.issue(t, 5, now.Add(time.Hour), now.Add(48*time.Hour), x509.ExtKeyUsageServerAuth)
	invalidCA := filepath.Join(t.TempDir(), "tls-path-canary-ca.pem")
	writeTLSFixture(t, invalidCA, []byte("tls-content-canary"))
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	if loaded, err := LoadTLS(TLSOptions{}, logger); err != nil || loaded != nil {
		t.Fatal("unset TLS should leave the listener on HTTP")
	}
	for _, tc := range []struct {
		name, want string
		change     func(*TLSOptions)
	}{
		{"valid pair", "", func(*TLSOptions) {}},
		{"missing cert", "requires both", func(o *TLSOptions) { o.CertFile = "" }},
		{"missing key", "requires both", func(o *TLSOptions) { o.KeyFile = "" }},
		{"CA alone", "requires both", func(o *TLSOptions) { *o = TLSOptions{ClientCAFile: invalidCA} }},
		{"minimum alone", "requires both", func(o *TLSOptions) { *o = TLSOptions{MinVersion: "1.2"} }},
		{"mismatch", "do not match", func(o *TLSOptions) { writeTLSFixture(t, o.KeyFile, other.key) }},
		{"expired", "has expired", func(o *TLSOptions) { *o = expired.files(t) }},
		{"future", "not yet valid", func(o *TLSOptions) { *o = future.files(t) }},
		{"missing file", "private key file is unavailable", func(o *TLSOptions) { o.KeyFile += ".missing" }},
		{"invalid CA", "client CA bundle", func(o *TLSOptions) { o.ClientCAFile = invalidCA }},
		{"invalid version", "must be 1.2 or 1.3", func(o *TLSOptions) { o.MinVersion = "1.1" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			options := valid.files(t)
			tc.change(&options)
			loaded, err := LoadTLS(options, logger)
			if tc.want == "" {
				if err != nil || loaded == nil {
					t.Fatalf("legal pair rejected: %v", err)
				}
				return
			}
			if loaded != nil || err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "canary") {
				t.Fatalf("wanted redacted %q refusal, got %v", tc.want, err)
			}
		})
	}
}

func TestTLSPrivateKeyModes(t *testing.T) {
	options := newTestCA(t).serverPair(t, 2).files(t)
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	for _, mode := range []os.FileMode{0o600, 0o640, 0o604} {
		if err := os.Chmod(options.KeyFile, mode); err != nil {
			t.Fatal(err)
		}
		_, err := LoadTLS(options, logger)
		if mode == 0o600 || runtime.GOOS == "windows" {
			if err != nil {
				t.Fatalf("key mode %o: %v", mode, err)
			}
		} else if err == nil || !strings.Contains(err.Error(), "owner-only") {
			t.Fatalf("key mode %o bypassed permissions policy: %v", mode, err)
		}
	}
}

func TestTLSExpiryWarning(t *testing.T) {
	ca := newTestCA(t)
	now := time.Now()
	for _, days := range []int{13, 15} {
		var out bytes.Buffer
		options := ca.issue(t, int64(days), now.Add(-time.Hour), now.AddDate(0, 0, days), x509.ExtKeyUsageServerAuth).files(t)
		serverTLS, err := LoadTLS(options, slog.New(slog.NewJSONHandler(&out, nil)))
		if err != nil {
			t.Fatal(err)
		}
		serverTLS.reload()
		if days == 13 {
			if strings.Count(out.String(), `"level":"WARN"`) != 1 || !strings.Contains(out.String(), `"not_after":`) || strings.Contains(out.String(), "canary") {
				t.Fatalf("expected one redacted structured expiry warning, got %s", &out)
			}
		} else if out.Len() != 0 {
			t.Fatal("leaf with over 14 days remaining warned")
		}
	}
}

func TestTLSReloadRejectsMalformedIntermediate(t *testing.T) {
	ca := newTestCA(t)
	files := ca.serverPair(t, 2).files(t)
	s, err := LoadTLS(files, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	before := s.active.Load()
	replacement := ca.serverPair(t, 3)
	invalidChain := append(bytes.Clone(replacement.cert), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte("tls-content-canary")})...)
	writeTLSFixture(t, files.CertFile, invalidChain)
	writeTLSFixture(t, files.KeyFile, replacement.key)
	changed, err := s.refresh()
	if changed || err == nil || err.Error() != "server TLS certificate chain is invalid" || s.active.Load() != before {
		t.Fatalf("malformed cert chain displaced the active pair: %v", err)
	}
	writeTLSFixture(t, files.CertFile, replacement.cert)
	changed, err = s.refresh()
	if !changed || err != nil || s.active.Load().Leaf.SerialNumber.Int64() != 3 {
		t.Fatalf("valid replacement did not activate: %v", err)
	}
}

func serveTLSFixture(t *testing.T, s *TLS, h http.Handler) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := New(listener.Addr().String(), h)
	done := make(chan error, 1)
	go func() { done <- s.Serve(server, listener) }()
	t.Cleanup(func() {
		_ = server.Close()
		if err := <-done; !errors.Is(err, http.ErrServerClosed) {
			t.Errorf("listener exited unexpectedly: %v", err)
		}
	})
	return listener.Addr().String()
}

func getTLSFixture(t *testing.T, url string, config *tls.Config) (*http.Response, error) {
	t.Helper()
	transport := &http.Transport{TLSClientConfig: config, ForceAttemptHTTP2: true}
	t.Cleanup(transport.CloseIdleConnections)
	client := &http.Client{Transport: transport, Timeout: 3 * time.Second}
	response, err := client.Get(url + "/healthz")
	if err == nil {
		response.Body.Close()
	}
	return response, err
}

func TestTLSProtocolsAndPlainHTTPRefusal(t *testing.T) {
	ca := newTestCA(t)
	for _, floor := range []string{"", "1.2"} {
		t.Run("floor="+floor, func(t *testing.T) {
			opts := options()
			files := ca.serverPair(t, 2).files(t)
			files.MinVersion = floor
			s, err := LoadTLS(files, opts.Logger)
			if err != nil {
				t.Fatal(err)
			}
			var handled atomic.Int32
			handler := Handler(opts)
			addr := serveTLSFixture(t, s, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				handled.Add(1)
				handler.ServeHTTP(w, r)
			}))
			roots := ca.roots()
			for _, tc := range []struct {
				version uint16
				suite   uint16
				allow   bool
			}{
				{tls.VersionTLS11, tls.TLS_ECDHE_ECDSA_WITH_AES_128_CBC_SHA, false},
				{tls.VersionTLS12, tls.TLS_ECDHE_ECDSA_WITH_AES_128_CBC_SHA, false},
				{tls.VersionTLS12, tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256, floor == "1.2"},
				{tls.VersionTLS13, 0, true},
			} {
				before := handled.Load()
				clientTLS := &tls.Config{RootCAs: roots, MinVersion: tc.version, MaxVersion: tc.version}
				if tc.suite != 0 {
					clientTLS.CipherSuites = []uint16{tc.suite}
				}
				response, err := getTLSFixture(t, "https://"+addr, clientTLS)
				if tc.allow {
					if err != nil || response.StatusCode != http.StatusOK || response.ProtoMajor != 2 || response.TLS.NegotiatedProtocol != "h2" || response.TLS.Version != tc.version || handled.Load() != before+1 {
						t.Fatalf("TLS %#x suite %#x did not serve verified HTTP/2: %v", tc.version, tc.suite, err)
					}
				} else if err == nil || handled.Load() != before {
					t.Fatalf("TLS %#x suite %#x reached a handler", tc.version, tc.suite)
				}
			}
			before := handled.Load()
			response, err := getTLSFixture(t, "http://"+addr, nil)
			if err != nil || response.StatusCode != http.StatusBadRequest || response.Header.Get("Location") != "" || handled.Load() != before {
				t.Fatalf("plaintext request was not refused before routing: %v", err)
			}
		})
	}
	plain := serveTLSFixture(t, nil, Handler(options()))
	response, err := getTLSFixture(t, "http://"+plain, nil)
	if err != nil || response.StatusCode != http.StatusOK || response.ProtoMajor != 1 || response.TLS != nil {
		t.Fatalf("legacy HTTP listener did not serve healthz: %v", err)
	}
}

func TestTLSOptionalClientAuthentication(t *testing.T) {
	serverCA, clientCA, untrustedCA := newTestCA(t), newTestCA(t), newTestCA(t)
	opts := options()
	files := serverCA.serverPair(t, 2).files(t)
	files.ClientCAFile = filepath.Join(t.TempDir(), "client-ca.pem")
	writeTLSFixture(t, files.ClientCAFile, clientCA.pem)
	s, err := LoadTLS(files, opts.Logger)
	if err != nil {
		t.Fatal(err)
	}
	var verified atomic.Int32
	addr := serveTLSFixture(t, s, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(r.TLS.VerifiedChains) > 0 {
			verified.Add(1)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	client := &tls.Config{RootCAs: serverCA.roots()}
	if _, err := getTLSFixture(t, "https://"+addr, client); err == nil {
		t.Fatal("client without a certificate passed mutual TLS")
	}
	for _, tc := range []struct {
		name string
		ca   testCA
		want bool
	}{{"untrusted", untrustedCA, false}, {"trusted", clientCA, true}} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Now()
			pair := tc.ca.issue(t, 2, now.Add(-time.Hour), now.Add(time.Hour), x509.ExtKeyUsageClientAuth)
			cert, err := tls.X509KeyPair(pair.cert, pair.key)
			if err != nil {
				t.Fatal(err)
			}
			client := client.Clone()
			// Send even the untrusted leaf to exercise server verification.
			client.GetClientCertificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) { return &cert, nil }
			response, err := getTLSFixture(t, "https://"+addr, client)
			if (err == nil) != tc.want || tc.want && response.StatusCode != http.StatusNoContent {
				t.Fatalf("unexpected mutual TLS result: %v", err)
			}
		})
	}
	if verified.Load() != 1 {
		t.Fatalf("verified request count = %d, want 1", verified.Load())
	}
}

type tlsTestLog struct {
	mu  sync.Mutex
	out bytes.Buffer
}

func (l *tlsTestLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.out.Write(p)
}

func (l *tlsTestLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.out.String()
}

func (l *tlsTestLog) waitFor(t *testing.T, message string) {
	t.Helper()
	deadline := time.Now().Add(2 * tlsPollInterval)
	for !strings.Contains(l.String(), message) {
		if time.Now().After(deadline) {
			t.Fatalf("TLS listener did not log %q", message)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func TestTLSPollingRetainsLastGoodPairAndRotatesWithoutRestart(t *testing.T) {
	ca := newTestCA(t)
	files := ca.serverPair(t, 2).files(t)
	replacement := ca.serverPair(t, 3)
	logs := &tlsTestLog{}
	opts := options()
	opts.Logger = slog.New(slog.NewJSONHandler(logs, nil))
	s, err := LoadTLS(files, opts.Logger)
	if err != nil {
		t.Fatal(err)
	}
	addr := serveTLSFixture(t, s, Handler(opts))
	client := &tls.Config{RootCAs: ca.roots(), ClientSessionCache: tls.NewLRUClientSessionCache(1)}
	checkSerial := func(want int64) {
		t.Helper()
		response, err := getTLSFixture(t, "https://"+addr, client)
		if err != nil || response.StatusCode != http.StatusOK || response.TLS.PeerCertificates[0].SerialNumber.Int64() != want || response.TLS.DidResume {
			t.Fatalf("new handshake did not serve certificate %d: %v", want, err)
		}
	}
	checkSerial(2)
	// Deploy the leaf first to create a mismatched on-disk pair. Stage
	// the key only after the production polling loop has rejected it.
	writeTLSFixture(t, files.CertFile, replacement.cert)
	logs.waitFor(t, "reload failed")
	checkSerial(2)
	staged := filepath.Join(filepath.Dir(files.KeyFile), "staged-key.pem")
	writeTLSFixture(t, staged, replacement.key)
	if err := os.Rename(staged, files.KeyFile); err != nil {
		t.Fatal(err)
	}
	logs.waitFor(t, "certificate files validated")
	checkSerial(3)
	if strings.Contains(logs.String(), "canary") {
		t.Fatal("TLS logs revealed file paths or certificate contents")
	}
}
