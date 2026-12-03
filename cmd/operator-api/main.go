// operator-api serves operator IAM routes separately from runtime processes.
package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"time"

	"github.com/Karthikeyan49/Framwork/internal/config"
	"github.com/Karthikeyan49/Framwork/internal/platform/access"
	"github.com/Karthikeyan49/Framwork/internal/platform/httpserver"
	"github.com/Karthikeyan49/Framwork/internal/platform/postgres"
)

func run(ctx context.Context) error {
	addr := flag.String("listen", "127.0.0.1:8091", "Operator listener address")
	cert := flag.String("tls-cert", "", "Server certificate PEM file")
	key := flag.String("tls-key", "", "Server private key PEM file")
	clientCA := flag.String("client-ca", "", "Dedicated operator client CA PEM file")
	flag.Parse()
	if flag.NArg() != 0 || *cert == "" || *key == "" || *clientCA == "" {
		return errors.New("explicit TLS certificate, key and operator CA files are required; see -help")
	}
	pem, err := os.ReadFile(*clientCA)
	pool := x509.NewCertPool()
	if err != nil || !pool.AppendCertsFromPEM(pem) {
		return errors.New("operator client CA is unavailable")
	}
	raw, err := config.MigrationURL(os.Getenv)
	if err != nil {
		return err
	}
	db, err := postgres.Open(raw)
	if err != nil {
		return err
	}
	defer db.Close()
	probe, cancel := context.WithTimeout(ctx, 3*time.Second)
	var ready bool
	err = db.QueryRowContext(probe, `SELECT session_user='framework_migrator' AND current_user=session_user
		AND to_regclass('control.tenant_entitlements') IS NOT NULL`).Scan(&ready)
	cancel()
	if err != nil || !ready {
		return errors.New("operator database role or entitlement migration unavailable")
	}
	api := access.OperatorAPI{DB: db}
	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	server := &http.Server{
		Addr: *addr, Handler: httpserver.Handler(httpserver.Options{Logger: logger, Register: api.Register, AllowPUT: api.AcceptsPUT}),
		TLSConfig:         &tls.Config{MinVersion: tls.VersionTLS13, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: pool},
		ReadHeaderTimeout: 2 * time.Second, ReadTimeout: 5 * time.Second, WriteTimeout: 8 * time.Second, IdleTimeout: 30 * time.Second,
		// TLS handshake/HTTP parser failures may include peer data. Route logs
		// are emitted by the common sanitized HTTP middleware instead.
		ErrorLog: log.New(io.Discard, "", 0),
	}
	stopped := make(chan struct{})
	defer close(stopped)
	go func() {
		select {
		case <-ctx.Done():
			shutdown, stop := context.WithTimeout(context.Background(), 5*time.Second)
			defer stop()
			_ = server.Shutdown(shutdown)
		case <-stopped:
		}
	}()
	if err := server.ListenAndServeTLS(*cert, *key); !errors.Is(err, http.ErrServerClosed) {
		return errors.New("operator HTTPS listener unavailable")
	}
	return nil
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
