package app

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"io"
	"log/slog"
	"net/url"
	"strings"
	"testing"

	"github.com/Karthikeyan49/Framwork/internal/config"
	"github.com/Karthikeyan49/Framwork/internal/platform/httpserver"
)

func TestAPITLSConfiguration(t *testing.T) {
	values := map[string]string{
		// Built at runtime so no credential-shaped literal is committed.
		"DATABASE_URL": (&url.URL{Scheme: "postgres", User: url.UserPassword("app", "test"), Host: "localhost", Path: "/test"}).String(),
		"REDIS_URL":    "redis://localhost:6379/0",
	}
	getenv := func(key string) string { return values[key] }
	c, err := config.Load(getenv)
	if err != nil || c.HTTPServerTLS != (httpserver.TLSOptions{}) {
		t.Fatalf("unset environment should leave TLS disabled: %v", err)
	}
	values["HTTP_TLS_CERT_FILE"] = "environment-cert-canary"
	values["HTTP_TLS_KEY_FILE"] = "environment-key-canary"
	values["HTTP_TLS_CLIENT_CA_FILE"] = "environment-ca-canary"
	values["HTTP_TLS_MIN_VERSION"] = "1.2"
	c, err = config.Load(getenv)
	want := httpserver.TLSOptions{CertFile: values["HTTP_TLS_CERT_FILE"], KeyFile: values["HTTP_TLS_KEY_FILE"], ClientCAFile: values["HTTP_TLS_CLIENT_CA_FILE"], MinVersion: "1.2"}
	if err != nil || c.HTTPServerTLS != want {
		t.Fatalf("HTTP_TLS environment was not loaded: %v", err)
	}
	var help bytes.Buffer
	if err := parseAPITLSFlags(&c.HTTPServerTLS, []string{"-help"}, &help); !errors.Is(err, flag.ErrHelp) || !strings.Contains(help.String(), "-tls-key") || strings.Contains(help.String(), "canary") {
		t.Fatal("API help failed or exposed a configured path")
	}
	if err := parseAPITLSFlags(&c.HTTPServerTLS, []string{"-unexpected-canary"}, &help); err == nil || strings.Contains(err.Error(), "canary") || c.HTTPServerTLS != want {
		t.Fatal("API arguments were accepted, exposed or applied after a parse failure")
	}
	if err := parseAPITLSFlags(&c.HTTPServerTLS, []string{"-tls-cert", "flag-cert", "-tls-min-version", "1.3", "-client-ca="}, io.Discard); err != nil {
		t.Fatal(err)
	}
	want.CertFile, want.MinVersion, want.ClientCAFile = "flag-cert", "1.3", ""
	if c.HTTPServerTLS != want {
		t.Fatal("explicit flags must override only their own environment settings")
	}
}

func TestAPITLSInvalidOptionsFailBeforeDependencies(t *testing.T) {
	c := config.Config{HTTPServerTLS: httpserver.TLSOptions{CertFile: "api-startup-canary"}}
	err := Run(context.Background(), "framework-api", c, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	var tlsErr apiTLSConfigError
	if !errors.As(err, &tlsErr) || !strings.Contains(tlsErr.Error(), "requires both") || strings.Contains(tlsErr.Error(), "canary") {
		t.Fatalf("API did not refuse incomplete TLS configuration before dependency startup: %v", err)
	}
}
