package app

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strconv"

	"github.com/Karthikeyan49/Framwork/internal/config"
	"github.com/Karthikeyan49/Framwork/internal/platform/postgres"
)

const LoadPoolPath = "/_loadgen/pool"
const LoadDatabaseTimeHeader = "X-Loadgen-DB-Nanoseconds"

// RunLoadAPI is only called by the separate loadgen executable. No normal API
// flags, request headers, tenant settings or environment variables enable it.
func RunLoadAPI(ctx context.Context, c config.Config, logger *slog.Logger) error {
	host, _, err := net.SplitHostPort(c.HTTPAddr)
	if err != nil || !net.ParseIP(host).IsLoopback() || (c.Environment != "test" && c.Environment != "development") ||
		c.OIDC != nil || c.AIProviderFile != "" || c.ToolCatalogFile != "" || c.HTTPServerTLS.CertFile != "" ||
		!c.WorkflowsEnabled || c.ServiceTokenKeyFile == "" || refuseOperatorCredentials(os.Getenv, logger) {
		return errors.New("load API requires isolated loopback development configuration with workflows and service tokens enabled")
	}
	return run(ctx, "framework-api", c, logger, true)
}

type LoadPool struct {
	Instance  string `json:"instance"`
	WaitCount int64  `json:"wait_count"`
	WaitNS    int64  `json:"wait_ns"`
}

func measureLoadRequests(next http.Handler, db *sql.DB) http.Handler {
	instance := rand.Text()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == LoadPoolPath {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			s := db.Stats()
			_ = json.NewEncoder(w).Encode(LoadPool{Instance: instance, WaitCount: s.WaitCount, WaitNS: s.WaitDuration.Nanoseconds()})
			return
		}
		ctx, timing := postgres.WithQueryTiming(r.Context())
		next.ServeHTTP(&loadResponse{ResponseWriter: w, timing: timing}, r.WithContext(ctx))
	})
}

type loadResponse struct {
	http.ResponseWriter
	timing *postgres.QueryTiming
	wrote  bool
}

func (w *loadResponse) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *loadResponse) WriteHeader(status int) {
	if !w.wrote {
		w.Header().Set(LoadDatabaseTimeHeader, strconv.FormatInt(w.timing.Elapsed().Nanoseconds(), 10))
		w.wrote = true
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *loadResponse) Write(p []byte) (int, error) {
	if !w.wrote {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(p)
}
