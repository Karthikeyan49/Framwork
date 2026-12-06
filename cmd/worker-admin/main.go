// worker-admin manages independently provisioned worker DB principals.
// Runtime processes never receive the operator credential.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"
	"time"

	"github.com/Karthikeyan49/Framwork/internal/audit"
	"github.com/Karthikeyan49/Framwork/internal/config"
	"github.com/Karthikeyan49/Framwork/internal/platform/jobs"
	"github.com/Karthikeyan49/Framwork/internal/platform/postgres"
	"github.com/Karthikeyan49/Framwork/internal/tenant"
)

type options struct {
	principal, tenantID, operator    string
	check, disable, pool, poolConfig bool
	burst                            int
}

var (
	poolPrincipal = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)
	operatorRef   = regexp.MustCompile(`^[A-Za-z0-9._:/@+-]{1,64}$`)
)

func parseOptions(args []string, getenv func(string) string, help io.Writer) (options, error) {
	var o options
	flags := flag.NewFlagSet("worker-admin", flag.ContinueOnError)
	// Flag parse errors can quote the supplied value. Print only fixed errors.
	flags.SetOutput(io.Discard)
	flags.StringVar(&o.principal, "principal", "", "DB LOGIN role provisioned by the operator")
	flags.StringVar(&o.tenantID, "tenant", "", "assigned tenant UUID")
	flags.BoolVar(&o.disable, "disable", false, "revoke the assignment or disable pool scheduling")
	flags.StringVar(&o.operator, "operator", "", "reviewed change reference, no secrets")
	flags.BoolVar(&o.check, "check", false, "check the current worker binding without operator privileges")
	flags.BoolVar(&o.pool, "pool", false, "add or remove a hosted pool membership")
	flags.BoolVar(&o.poolConfig, "pool-config", false, "configure hosted pool scheduling")
	flags.IntVar(&o.burst, "pool-burst", 1, "jobs per tenant turn, 1 through 16")
	err := flags.Parse(args)
	if errors.Is(err, flag.ErrHelp) {
		flags.SetOutput(help)
		flags.Usage()
		return options{}, err
	}
	if err != nil || flags.NArg() != 0 {
		return options{}, errors.New("invalid worker-admin arguments")
	}
	burstSet := false
	flags.Visit(func(f *flag.Flag) { burstSet = burstSet || f.Name == "pool-burst" })
	if o.check {
		if o.principal != "" || o.tenantID != "" || o.operator != "" || o.disable || o.pool || o.poolConfig || burstSet {
			return options{}, errors.New("check accepts no assignment flags")
		}
		return o, nil
	}
	if o.pool && o.poolConfig || burstSet && (!o.poolConfig || o.disable) {
		return options{}, errors.New("invalid worker pool mode")
	}
	if o.pool || o.poolConfig {
		c := config.Config{Environment: getenv("APP_ENV"), HostedWorkspaces: getenv("HOSTED_WORKSPACES_ENABLED") == "true"}
		if !c.HostedWorkspaceProfile() {
			return options{}, errors.New("worker pools require the hosted workspace profile")
		}
		if !operatorRef.MatchString(o.operator) {
			return options{}, errors.New("a reviewed operator reference is required")
		}
	}
	if o.poolConfig {
		if o.principal != "" || o.tenantID != "" || o.burst < 1 || o.burst > 16 {
			return options{}, errors.New("pool configuration requires a burst from 1 through 16 and no assignment")
		}
		if o.disable {
			o.burst = 0
		}
		return o, nil
	}
	if len(o.principal) < 1 || len(o.principal) > 63 || !tenant.ValidID(o.tenantID) || len(o.operator) < 1 || len(o.operator) > 64 ||
		o.pool && !poolPrincipal.MatchString(o.principal) {
		return options{}, errors.New("explicit principal and tenant required")
	}
	return o, nil
}

func run() error {
	o, err := parseOptions(os.Args[1:], os.Getenv, os.Stderr)
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	if err != nil {
		return err
	}
	if o.check {
		db, err := postgres.Open(os.Getenv("WORKER_DATABASE_URL"))
		if err != nil {
			return err
		}
		defer db.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if jobs.CheckRole(ctx, db, "framework_worker") != nil {
			return errors.New("worker audience is unavailable or unassigned")
		}
		return nil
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
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return errors.New("operator transaction unavailable")
	}
	defer tx.Rollback()
	if o.pool || o.poolConfig {
		if _, err = tx.ExecContext(ctx, `SELECT set_config('app.operator_ref',$1,true)`, o.operator); err != nil {
			return errors.New("worker pool operator reference unavailable")
		}
		if o.poolConfig {
			_, err = tx.ExecContext(ctx, `SELECT control.configure_worker_pools($1)`, o.burst)
		} else {
			_, err = tx.ExecContext(ctx, `SELECT control.assign_worker_pool_member($1,$2::uuid,$3)`, o.principal, o.tenantID, !o.disable)
		}
		if err != nil {
			return errors.New("worker pool change denied; inspect the hosted profile, operator role and assignment")
		}
	} else {
		if _, err = tx.ExecContext(ctx, `SELECT control.assign_worker($1,$2::uuid,$3)`, o.principal, o.tenantID, !o.disable); err != nil {
			return errors.New("worker assignment denied; inspect operator role and tenant assignment")
		}
		if err = (audit.Postgres{}).Append(ctx, tx, audit.Entry{TenantID: o.tenantID, Action: "operator.worker_assignment", Resource: o.principal, Allow: true, PolicyVersion: "operator-m9r-v1", RequestID: o.operator, State: audit.State{OperatorRef: o.operator}}); err != nil {
			return errors.New("worker assignment audit failed; transaction rolled back")
		}
	}
	if tx.Commit() != nil {
		return errors.New("assignment commit outcome unconfirmed; inspect assignment and audit before retrying")
	}
	fmt.Println("Worker configuration recorded.")
	return nil
}
func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
