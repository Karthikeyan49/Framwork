package app

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"log/slog"
	"path/filepath"
	"slices"
	"sync/atomic"
	"time"

	"github.com/Karthikeyan49/Framwork/db/migrations"
	"github.com/Karthikeyan49/Framwork/internal/config"
	"github.com/Karthikeyan49/Framwork/internal/platform/httpserver"
	"github.com/pressly/goose/v3"
)

var errWorkerPoolProfile = errors.New("worker pools require the hosted workspace profile")

func workerPoolProfileProbe(db *sql.DB, hosted bool) httpserver.Probe {
	return func(ctx context.Context) error {
		var compatible bool
		if err := db.QueryRowContext(ctx, `SELECT control.worker_pool_profile_matches($1)`, hosted).Scan(&compatible); err != nil {
			return errors.New("worker pool profile unavailable")
		}
		if !compatible {
			return errWorkerPoolProfile
		}
		return nil
	}
}

// Check at a fixed cadence independent of user traffic. A preview API can
// expose its health endpoints while PostgreSQL is unavailable at startup.
func watchWorkerPoolProfile(ctx context.Context, timeout time.Duration, probe httpserver.Probe, initiallyReady bool) func() bool {
	var ready atomic.Bool
	ready.Store(initiallyReady)
	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				check, cancel := context.WithTimeout(ctx, timeout)
				ready.Store(probe(check) == nil)
				cancel()
			}
		}
	}()
	return ready.Load
}

func hostedMigrationProbe(db *sql.DB) (httpserver.Probe, error) {
	files, err := fs.Glob(migrations.Files, "*.sql")
	if err != nil || len(files) == 0 {
		return nil, errors.New("embedded migrations unavailable")
	}
	versions := make([]int64, 0, len(files))
	for _, file := range files {
		version, err := goose.NumericComponent(file)
		if err != nil {
			return nil, errors.New("invalid embedded migration version")
		}
		versions = append(versions, version)
	}
	slices.Sort(versions)
	return func(ctx context.Context) error {
		var current bool
		err := db.QueryRowContext(ctx, `SELECT control.hosted_schema_matches($1::bigint[])`, versions).Scan(&current)
		if err != nil || !current {
			return errors.New("hosted workspace migrations are unavailable or out of date")
		}
		return nil
	}, nil
}

func requireHostedReady(ctx context.Context, c config.Config, logger *slog.Logger, name string, probe httpserver.Probe) error {
	ctx, cancel := context.WithTimeout(ctx, c.DependencyTimeout)
	defer cancel()
	if err := probe(ctx); err != nil {
		logger.Error("hosted workspace startup readiness failed", "dependency", name)
		return errors.New("hosted workspace " + name + " is unavailable")
	}
	return nil
}

func hostedKeyPath(path string) (string, error) {
	if config.LocalDevelopmentPath(path) {
		return "", errors.New("hosted workspaces require operator-managed key files")
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", errors.New("hosted workspace key path unavailable")
	}
	resolved, err := filepath.EvalSymlinks(absolute)
	if err != nil || config.LocalDevelopmentPath(resolved) {
		return "", errors.New("hosted workspaces require operator-managed key files")
	}
	return resolved, nil
}
