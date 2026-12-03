// operator-api serves operator IAM routes separately from runtime processes.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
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
	cert := flag.String("tls-cert", "", "Server certificate PEM file (OPERATOR_TLS_CERT_FILE)")
	key := flag.String("tls-key", "", "Server private key PEM file (OPERATOR_TLS_KEY_FILE)")
	clientCA := flag.String("client-ca", "", "Dedicated operator client CA PEM file (OPERATOR_TLS_CLIENT_CA_FILE)")
	*cert, *key, *clientCA = os.Getenv("OPERATOR_TLS_CERT_FILE"), os.Getenv("OPERATOR_TLS_KEY_FILE"), os.Getenv("OPERATOR_TLS_CLIENT_CA_FILE")
	flag.Parse()
	if flag.NArg() != 0 || *cert == "" || *key == "" || *clientCA == "" {
		return errors.New("explicit TLS certificate, key and operator CA files are required; see -help")
	}
	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	serverTLS, err := httpserver.LoadTLS(httpserver.TLSOptions{CertFile: *cert, KeyFile: *key, ClientCAFile: *clientCA, MinVersion: "1.3"}, logger)
	if err != nil {
		return err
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
	server := &http.Server{
		Addr: *addr, Handler: httpserver.Handler(httpserver.Options{Logger: logger, Register: api.Register, AllowPUT: api.AcceptsPUT}),
		ReadHeaderTimeout: 2 * time.Second, ReadTimeout: 5 * time.Second, WriteTimeout: 8 * time.Second, IdleTimeout: 30 * time.Second,
	}
	listener, err := net.Listen("tcp", server.Addr)
	if err != nil {
		return errors.New("operator HTTPS listener unavailable")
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
	if err := serverTLS.Serve(server, listener); !errors.Is(err, http.ErrServerClosed) {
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
