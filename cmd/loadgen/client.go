package main

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"strconv"
	"time"

	"github.com/Karthikeyan49/Framwork/internal/identity"
	"github.com/Karthikeyan49/Framwork/internal/platform/app"
	"github.com/Karthikeyan49/Framwork/internal/runtime/data"
	"github.com/Karthikeyan49/Framwork/internal/tenant"
)

type apiClient struct {
	origin string
	http   *http.Client
}

func newClient(origin string) (apiClient, error) {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "http" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" ||
		!net.ParseIP(u.Hostname()).IsLoopback() || u.Port() == "" {
		return apiClient{}, errors.New("API target must be an explicit plain HTTP loopback origin with a port")
	}
	transport := &http.Transport{MaxIdleConns: 256, MaxIdleConnsPerHost: 256, IdleConnTimeout: 30 * time.Second}
	return apiClient{origin: origin, http: &http.Client{Transport: transport, Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

type sample struct {
	class     string
	latency   time.Duration
	database  time.Duration
	hasDBTime bool
	attempted bool
	failure   string
}

func (c apiClient) call(ctx context.Context, class, method, path, token string, input, output any) sample {
	s := sample{class: class}
	var raw []byte
	if input != nil {
		var err error
		raw, err = json.Marshal(input)
		if err != nil {
			s.failure = "client_encode"
			return s
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, c.origin+path, bytes.NewReader(raw))
	if err != nil {
		s.failure = "client_request"
		return s
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if input != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	start := time.Now()
	s.attempted = true
	res, err := c.http.Do(req)
	if err != nil {
		s.latency = time.Since(start)
		var timeout net.Error
		s.failure = "transport"
		if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &timeout) && timeout.Timeout() {
			s.failure = "timeout"
		}
		return s
	}
	defer res.Body.Close()
	const maxResponse = 6 << 20
	var body []byte
	var size int64
	reader := io.LimitReader(res.Body, maxResponse+1)
	if output == nil {
		size, err = io.Copy(io.Discard, reader)
	} else {
		body, err = io.ReadAll(reader)
		size = int64(len(body))
	}
	s.latency = time.Since(start)
	ns, timingErr := strconv.ParseInt(res.Header.Get(app.LoadDatabaseTimeHeader), 10, 64)
	if timingErr == nil && ns >= 0 {
		s.database, s.hasDBTime = time.Duration(ns), true
	}
	switch {
	case err != nil:
		s.failure = "response_read"
	case size > maxResponse:
		s.failure = "response_limit"
	case res.StatusCode < 200 || res.StatusCode >= 300:
		s.failure = fmt.Sprintf("http_%d", res.StatusCode)
	case output != nil && json.Unmarshal(body, output) != nil:
		s.failure = "response_shape"
	}
	return s
}

func (s sample) err() error {
	if s.failure != "" {
		return fmt.Errorf("%s: %s", s.class, s.failure)
	}
	return nil
}

func (c apiClient) pool(ctx context.Context) (app.LoadPool, error) {
	// Pointer fields distinguish an unknown response from genuine zero counters.
	var stats struct {
		Instance string `json:"instance"`
		Count    *int64 `json:"wait_count"`
		NS       *int64 `json:"wait_ns"`
	}
	if s := c.call(ctx, "pool", http.MethodGet, app.LoadPoolPath, "", nil, &stats); s.failure != "" ||
		stats.Instance == "" || stats.Count == nil || stats.NS == nil || *stats.Count < 0 || *stats.NS < 0 {
		return app.LoadPool{}, errors.New("load API pool telemetry unavailable")
	}
	return app.LoadPool{Instance: stats.Instance, WaitCount: *stats.Count, WaitNS: *stats.NS}, nil
}

func readDevKey(path string) (*rsa.PrivateKey, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 16<<10 || (runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0) {
		return nil, errors.New("local development signing key unavailable or has unsafe permissions")
	}
	raw, err := os.ReadFile(path)
	block, _ := pem.Decode(raw)
	if err != nil || block == nil || block.Type != "PRIVATE KEY" {
		return nil, errors.New("local development signing key is invalid")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	key, ok := parsed.(*rsa.PrivateKey)
	if err != nil || !ok || key.N.BitLen() < 2048 {
		return nil, errors.New("local development signing key is invalid")
	}
	return key, nil
}

func signedInput(header, claims any) string {
	h, _ := json.Marshal(header)
	b, _ := json.Marshal(claims)
	return base64.RawURLEncoding.EncodeToString(h) + "." + base64.RawURLEncoding.EncodeToString(b)
}

func devToken(key *rsa.PrivateKey, subject string) (string, error) {
	now := time.Now().Unix()
	input := signedInput(map[string]string{"alg": "RS256", "typ": "at+jwt", "kid": "local-v1"},
		map[string]any{"iss": issuer, "aud": audience, "sub": subject, "iat": now, "nbf": now, "exp": now + 900})
	digest := sha256.Sum256([]byte(input))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		return "", errors.New("development token signing failed")
	}
	return input + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

type serviceIdentity struct {
	id, credential string
	key            ed25519.PrivateKey
}

func (c apiClient) service(ctx context.Context, root, owner string) (serviceIdentity, error) {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return serviceIdentity{}, errors.New("service credential generation failed")
	}
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return serviceIdentity{}, errors.New("service credential encoding failed")
	}
	id := newKey()
	var created struct {
		Credential string `json:"credential_id"`
	}
	s := c.call(ctx, "service_setup", http.MethodPost, root+"/service-principals", owner, map[string]any{
		"principal_id": id, "name": "Synthetic load agent", "role": "member",
		"allow":      []identity.ServiceGrant{{AppID: dataApp, EntityID: "entity.contact", Action: "query"}},
		"credential": map[string]any{"algorithm": "EdDSA", "public_key": der},
	}, &created)
	if s.failure == "" && !tenant.ValidID(created.Credential) {
		s.failure = "response_shape"
	}
	return serviceIdentity{id, created.Credential, key}, s.err()
}

func newKey() string { return fixtureID(rand.Text()) }

func (s serviceIdentity) exchange(ctx context.Context, c apiClient, tenantID string) (string, sample) {
	now := time.Now().Unix()
	input := signedInput(map[string]string{"alg": "EdDSA", "kid": s.credential, "typ": "JWT"},
		map[string]any{"iss": s.id, "sub": s.id, "aud": identity.ServiceAudience(tenantID), "iat": now, "exp": now + 120, "jti": rand.Text()})
	assertion := input + "." + base64.RawURLEncoding.EncodeToString(ed25519.Sign(s.key, []byte(input)))
	var output struct {
		AccessToken string `json:"access_token"`
		TokenType   string `json:"token_type"`
		ExpiresIn   int    `json:"expires_in"`
	}
	result := c.call(ctx, "service_exchange", http.MethodPost, "/v1/tenants/"+tenantID+"/service-token", "", map[string]string{
		"grant_type": "client_credentials", "client_assertion_type": identity.ServiceAssertionType, "client_assertion": assertion,
	}, &output)
	if result.failure == "" && (output.AccessToken == "" || output.TokenType != "Bearer" || output.ExpiresIn != 300) {
		result.failure = "response_shape"
	}
	return output.AccessToken, result
}

func recordQuery() data.Query {
	return data.Query{Projection: []string{"field.contact.id", "field.contact.name", "field.contact.status", "field.contact.balance"}, Limit: 25}
}
