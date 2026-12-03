// loadgen prepares disposable fixtures and drives the development HTTP API.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Karthikeyan49/Framwork/internal/config"
	"github.com/Karthikeyan49/Framwork/internal/platform/app"
)

const defaultRate = 30

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: loadgen {seed-db|serve|seed-api|tenant|run} -help")
	}
	mode := args[0]
	flags := flag.NewFlagSet("loadgen "+mode, flag.ContinueOnError)
	// flag errors can echo arbitrary argument text. Only the help describes flags.
	flags.SetOutput(io.Discard)
	flags.Usage = func() {
		flags.SetOutput(os.Stdout)
		flags.PrintDefaults()
		flags.SetOutput(io.Discard)
	}
	var f fixture
	switch mode {
	case "tenant":
		flags.Int64Var(&f.Seed, "seed", 18, "Reproducible fixture seed")
		index := flags.Int("index", 0, "Zero-based synthetic tenant index")
		if err := parseFlags(flags, args[1:]); err != nil {
			return err
		}
		if *index < 0 || *index >= 100 {
			return errors.New("tenant index is outside 0..99")
		}
		fmt.Println(f.tenant(*index))
		return nil
	case "serve":
		database := flags.String("database", "", "Explicit disposable PostgreSQL database name")
		if err := parseFlags(flags, args[1:]); err != nil {
			return err
		}
		c, err := config.Load(os.Getenv)
		if err != nil || c.AuthIssuer != issuer || c.AuthAudience != audience || c.Environment == "production" {
			return errors.New("load API requires the local development identity and valid test configuration")
		}
		if err = probeFixtureDB(ctx, c.DatabaseURL, *database); err != nil {
			return err
		}
		return app.RunLoadAPI(ctx, c, slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: c.LogLevel})))
	case "seed-db", "seed-api", "run":
		flags.Int64Var(&f.Seed, "seed", 18, "Reproducible fixture seed")
		flags.IntVar(&f.Tenants, "tenants", 50, "Synthetic tenant count (1..100)")
		flags.IntVar(&f.Users, "users", 5, "Users per tenant (2..20)")
		flags.IntVar(&f.Records, "records", 1000000, "Total records (20..100000 per tenant, max 2000000 total)")
	default:
		return errors.New("usage: loadgen {seed-db|serve|seed-api|tenant|run} -help")
	}
	if mode == "seed-db" {
		database := flags.String("database", "", "Explicit disposable PostgreSQL database name")
		disposable := flags.Bool("disposable", false, "Confirm a dedicated fresh database and its infrastructure")
		if err := parseFlags(flags, args[1:]); err != nil {
			return err
		}
		if !f.valid() || !*disposable {
			return errors.New("seed-db requires valid fixture dimensions and -disposable")
		}
		ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
		defer cancel()
		return seedDB(ctx, f, *database)
	}
	origin := flags.String("api", "http://127.0.0.1:8080", "Loopback load API origin")
	keyPath := flags.String("dev-key", ".local/identity/private.pem", "Private key created by local development identity tooling")
	if mode == "seed-api" {
		if err := parseFlags(flags, args[1:]); err != nil {
			return err
		}
		if !f.valid() {
			return errors.New("fixture dimensions are outside the supported range")
		}
		c, err := newClient(*origin)
		if err != nil {
			return err
		}
		defer c.http.CloseIdleConnections()
		key, err := readDevKey(*keyPath)
		if err != nil {
			return err
		}
		return seedAPI(ctx, c, f, key)
	}
	var options runOptions
	flags.IntVar(&options.Rate, "rate", defaultRate, "Offered scenarios per second")
	flags.IntVar(&options.Concurrency, "concurrency", 16, "Maximum concurrent scenarios")
	flags.DurationVar(&options.Duration, "duration", 5*time.Minute, "Measurement window (1s..10m)")
	flags.DurationVar(&options.Warmup, "warmup", 15*time.Second, "Unmeasured warm-up window (0..1m)")
	budgetPath := flags.String("budgets", "tests/performance/m18-budgets.json", "Per-route budget file")
	out := flags.String("out", "", "New directory for report.json and report.md")
	gate := flags.Bool("gate", false, "Return nonzero if a budget or evidence requirement fails")
	if err := parseFlags(flags, args[1:]); err != nil {
		return err
	}
	if !f.valid() || !options.valid() || *out == "" {
		return errors.New("run requires valid fixture and load dimensions and an output directory")
	}
	if _, err := os.Lstat(*out); !os.IsNotExist(err) {
		return errors.New("report directory must be new")
	}
	b, digest, err := readBudgets(*budgetPath)
	if err != nil {
		return err
	}
	c, err := newClient(*origin)
	if err != nil {
		return err
	}
	defer c.http.CloseIdleConnections()
	key, err := readDevKey(*keyPath)
	if err != nil {
		return err
	}
	setup, cancel := context.WithTimeout(ctx, 5*time.Minute)
	w, err := prepareWorkload(setup, c, f, key)
	if err == nil {
		err = w.checkWorkflow(setup)
	}
	cancel()
	if err != nil {
		return err
	}
	warm := runPhase(ctx, f, options, options.Warmup, w.execute)
	before, _ := c.pool(ctx)
	measured := runPhase(ctx, f, options, options.Duration, w.execute)
	after, _ := c.pool(ctx)
	r := makeReport(f, options, warm, measured, b, digest, before, after)
	if err = r.write(*out); err != nil {
		return err
	}
	fmt.Printf("Wrote JSON and Markdown reports with %d budget violations.\n", len(r.Violations))
	if *gate && len(r.Violations) != 0 {
		return errors.New("load budget gate failed; see the reports")
	}
	return nil
}

func parseFlags(flags *flag.FlagSet, args []string) error {
	if err := flags.Parse(args); errors.Is(err, flag.ErrHelp) {
		return err
	} else if err != nil || flags.NArg() != 0 {
		return errors.New("invalid arguments; see -help")
	}
	return nil
}

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Args[1:])
	cancel()
	if err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
