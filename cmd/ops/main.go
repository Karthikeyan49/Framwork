// ops is the operator CLI for tenant data residency and governed audit retention (ADR073).
// It connects with the operator credential (MIGRATION_DATABASE_URL), never runs in a runtime
// process or the AI tool catalog, audits every database action in the same transaction, and
// prints only identifiers, revisions, counts, hashes and file names.
//
//	ops residency get    -tenant UUID -operator REF
//	ops residency set    -tenant UUID -region LABEL [-ai-cross-region] -expected-revision N -operator REF
//	ops retention get    -tenant UUID -operator REF
//	ops retention set    -tenant UUID -days N [-legal-hold] -expected-revision N -operator REF
//	ops retention run    -tenant UUID -archive-dir DIR -operator REF [-batch N] [-max-batches N] [-dry-run]
//	ops retention verify -archive-dir DIR [-tenant UUID -operator REF]
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/Karthikeyan49/Framwork/internal/audit"
	"github.com/Karthikeyan49/Framwork/internal/config"
	"github.com/Karthikeyan49/Framwork/internal/platform/postgres"
	"github.com/Karthikeyan49/Framwork/internal/tenant"
)

const policyVersion = "operator-operations-v1"

// command is one parsed invocation.
type command struct {
	area, verb, tenantID, operator, region, archiveDir string
	crossRegion, legalHold, dryRun                     bool
	days, batch, maxBatches                            int
	expected                                           int64
}

var errUsage = errors.New("usage: ops residency get|set, ops retention get|set|run|verify; see -help of each")

func parse(args []string, stderr io.Writer) (command, error) {
	if len(args) < 2 {
		return command{}, errUsage
	}
	c := command{area: args[0], verb: args[1]}
	fs := flag.NewFlagSet("ops "+c.area+" "+c.verb, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&c.tenantID, "tenant", "", "Tenant UUID")
	fs.StringVar(&c.operator, "operator", "", "Operator change/ticket reference ([A-Za-z0-9._:/@+-], at most 64; no secrets)")
	fs.Int64Var(&c.expected, "expected-revision", -1, "Current revision (0 creates the terms)")
	switch c.area + " " + c.verb {
	case "residency get", "retention get":
	case "residency set":
		fs.StringVar(&c.region, "region", "", "Home region label, for example eu-west-1")
		fs.BoolVar(&c.crossRegion, "ai-cross-region", false, "Allow AI processing outside the home region")
	case "retention set":
		fs.IntVar(&c.days, "days", 0, fmt.Sprintf("Retention in days (%d to %d)", audit.RetentionFloorDays, audit.RetentionMaxDays))
		fs.BoolVar(&c.legalHold, "legal-hold", false, "Suspend pruning")
	case "retention run":
		fs.StringVar(&c.archiveDir, "archive-dir", "", "Existing directory that receives the archives")
		fs.IntVar(&c.batch, "batch", 1000, fmt.Sprintf("Entries per archive (1 to %d)", audit.MaxRetentionBatch))
		fs.IntVar(&c.maxBatches, "max-batches", 1, "Archives to write in this invocation (1 to 1000)")
		fs.BoolVar(&c.dryRun, "dry-run", false, "Report the next batch; archive and delete nothing")
	case "retention verify":
		fs.StringVar(&c.archiveDir, "archive-dir", "", "Directory of archives to verify (offline)")
	default:
		return command{}, errUsage
	}
	if err := fs.Parse(args[2:]); err != nil || fs.NArg() != 0 {
		return command{}, errUsage
	}
	if c.area+" "+c.verb == "retention verify" {
		if c.archiveDir == "" {
			return command{}, errors.New("-archive-dir is required")
		}
		if c.tenantID == "" && c.operator == "" {
			return c, nil
		}
	}
	if !tenant.ValidID(c.tenantID) || !tenant.ValidOperatorRef(c.operator) {
		return command{}, errors.New("-tenant (UUID) and -operator (reference) are required")
	}
	switch c.area + " " + c.verb {
	case "residency set":
		if !tenant.ValidRegion(c.region) || c.expected < 0 {
			return command{}, errors.New("-region (label) and -expected-revision are required")
		}
	case "retention set":
		if !(audit.RetentionTerms{Days: c.days}).Valid() || c.expected < 0 {
			return command{}, fmt.Errorf("-days (%d to %d) and -expected-revision are required", audit.RetentionFloorDays, audit.RetentionMaxDays)
		}
	case "retention run":
		if c.batch < 1 || c.batch > audit.MaxRetentionBatch || c.maxBatches < 1 || c.maxBatches > 1000 || (c.archiveDir == "" && !c.dryRun) {
			return command{}, errors.New("-archive-dir, -batch and -max-batches are invalid")
		}
		if c.archiveDir != "" {
			info, err := os.Stat(c.archiveDir)
			if err != nil || !info.IsDir() {
				return command{}, errors.New("-archive-dir must be an existing directory")
			}
		}
	}
	return c, nil
}

func evidence(c command, action, resource string, allow bool) audit.Entry {
	return audit.Entry{TenantID: c.tenantID, Action: action, Resource: resource, Allow: allow, PolicyVersion: policyVersion, RequestID: c.operator,
		State: audit.State{OperatorRef: c.operator}}
}

// inTx runs fn and its audit entry in one operator transaction.
func inTx(ctx context.Context, db *sql.DB, isolation sql.IsolationLevel, fn func(context.Context, *sql.Tx) (audit.Entry, any, error)) (any, error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: isolation})
	if err != nil {
		return nil, errors.New("operator database unavailable")
	}
	defer tx.Rollback()
	entry, out, err := fn(ctx, tx)
	if err != nil {
		return nil, err
	}
	if (audit.Postgres{}).Append(ctx, tx, entry) != nil {
		return nil, errors.New("audit append failed; the transaction was rolled back")
	}
	if tx.Commit() != nil {
		return nil, errors.New("commit outcome could not be confirmed; read the terms and the audit evidence before retrying")
	}
	return out, nil
}

// refusal audits a refused retention run in its own transaction and returns err.
func refusal(ctx context.Context, db *sql.DB, c command, refused error) error {
	_, err := inTx(ctx, db, sql.LevelReadCommitted, func(context.Context, *sql.Tx) (audit.Entry, any, error) {
		e := evidence(c, "operator.audit_retention.refused", "audit_retention", false)
		e.State.RefusalCode = audit.RefusalCode(refused)
		return e, nil, nil
	})
	if err != nil {
		return err
	}
	return refused
}

func operatorError(err error) error {
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return errors.New("tenant or terms not found (or not the operator role)")
	case errors.Is(err, tenant.ErrResidencyConflict), errors.Is(err, audit.ErrRetentionConflict):
		return errors.New("revision conflict: read the current terms and retry with their revision")
	case errors.Is(err, tenant.ErrResidencyInput), errors.Is(err, audit.ErrRetentionInput):
		return errors.New("invalid terms")
	case audit.RefusalCode(err) != "":
		return err
	}
	return errors.New("operator action failed; check archive files and committed database evidence before retrying")
}

func execute(ctx context.Context, c command, db *sql.DB, stdout io.Writer) error {
	var out any
	var err error
	switch c.area + " " + c.verb {
	case "residency get":
		out, err = inTx(ctx, db, sql.LevelReadCommitted, func(ctx context.Context, tx *sql.Tx) (audit.Entry, any, error) {
			r, err := (tenant.Store{}).OperatorResidency(ctx, tx, c.tenantID)
			e := evidence(c, "operator.residency.read", "residency", true)
			e.State.ResidencyRevision = r.Revision
			return e, r, err
		})
	case "residency set":
		out, err = inTx(ctx, db, sql.LevelReadCommitted, func(ctx context.Context, tx *sql.Tx) (audit.Entry, any, error) {
			terms := tenant.ResidencyTerms{HomeRegion: c.region, AICrossRegion: c.crossRegion}
			r, changed, err := (tenant.Store{}).SetResidency(ctx, tx, c.tenantID, c.expected, terms, c.operator)
			e := evidence(c, "operator.residency.put", "residency", true)
			if !changed {
				e.Action = "operator.residency.unchanged"
			}
			cross := r.AICrossRegion
			e.State.ResidencyRegion, e.State.ResidencyRevision, e.State.AICrossRegion = r.HomeRegion, r.Revision, &cross
			return e, r, err
		})
	case "retention get":
		out, err = inTx(ctx, db, sql.LevelReadCommitted, func(ctx context.Context, tx *sql.Tx) (audit.Entry, any, error) {
			p, err := audit.OperatorRetention(ctx, tx, c.tenantID)
			e := evidence(c, "operator.audit_retention.read", "audit_retention", true)
			e.State.RetentionRevision = p.Revision
			return e, p, err
		})
	case "retention set":
		out, err = inTx(ctx, db, sql.LevelReadCommitted, func(ctx context.Context, tx *sql.Tx) (audit.Entry, any, error) {
			p, changed, err := audit.SetRetention(ctx, tx, c.tenantID, c.expected, audit.RetentionTerms{Days: c.days, LegalHold: c.legalHold}, c.operator)
			e := evidence(c, "operator.audit_retention.put", "audit_retention", true)
			if !changed {
				e.Action = "operator.audit_retention.unchanged"
			}
			hold := p.LegalHold
			e.State.RetentionRevision, e.State.RetentionDays, e.State.LegalHold = p.Revision, int64(p.Days), &hold
			return e, p, err
		})
	case "retention run":
		out, err = runRetention(ctx, c, db)
	case "retention verify":
		out, err = inTx(ctx, db, sql.LevelRepeatableRead, func(ctx context.Context, tx *sql.Tx) (audit.Entry, any, error) {
			check, err := audit.VerifyCommittedArchives(ctx, tx, c.archiveDir, c.tenantID)
			e := evidence(c, "operator.audit_retention.verified", "audit_retention", err == nil && len(check.Problems) == 0)
			return e, check, err
		})
	default:
		return errUsage
	}
	if err != nil {
		return operatorError(err)
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(out); err != nil {
		return errors.New("operator result could not be written")
	}
	if check, ok := out.(audit.ArchiveCheck); ok && len(check.Problems) > 0 {
		return fmt.Errorf("%d archive problem(s)", len(check.Problems))
	}
	return nil
}

type runResult struct {
	DryRun   bool                    `json:"dry_run"`
	Archives []audit.ArchiveManifest `json:"archives"`
	Done     bool                    `json:"nothing_left_to_prune"`
}

func runRetention(ctx context.Context, c command, db *sql.DB) (runResult, error) {
	result := runResult{DryRun: c.dryRun, Archives: []audit.ArchiveManifest{}}
	for i := 0; i < c.maxBatches; i++ {
		var plan audit.RetentionPlan
		var planErr error
		_, err := inTx(ctx, db, sql.LevelRepeatableRead, func(ctx context.Context, tx *sql.Tx) (audit.Entry, any, error) {
			plan, planErr = audit.PlanRetention(ctx, tx, c.tenantID, c.batch)
			if planErr != nil && audit.RefusalCode(planErr) == "" && !errors.Is(planErr, audit.ErrNothingToPrune) {
				return audit.Entry{}, nil, planErr
			}
			e := evidence(c, "operator.audit_retention.planned", "audit_retention", planErr == nil || errors.Is(planErr, audit.ErrNothingToPrune))
			e.State.RetentionRevision, e.State.RetentionSeq, e.State.RetentionEntries, e.State.ArchiveHash = plan.PolicyRevision, plan.Seq, plan.Count(), plan.ArchiveSHA256
			e.State.RefusalCode = audit.RefusalCode(planErr)
			if !c.dryRun && planErr == nil {
				// A real run audits the applied (or refused) deletion, not the plan.
				return audit.Entry{}, nil, errSkipAudit
			}
			return e, nil, nil
		})
		if err != nil && !errors.Is(err, errSkipAudit) {
			return result, err
		}
		if errors.Is(planErr, audit.ErrNothingToPrune) {
			result.Done = true
			return result, nil
		}
		if planErr != nil {
			return result, planErr
		}
		manifest := plan.Manifest()
		if c.dryRun {
			result.Archives = append(result.Archives, manifest)
			return result, nil
		}
		if manifest, err = audit.WriteArchive(c.archiveDir, plan); err != nil {
			_, auditErr := inTx(ctx, db, sql.LevelReadCommitted, func(context.Context, *sql.Tx) (audit.Entry, any, error) {
				entry := evidence(c, "operator.audit_retention.archive_failed", "audit_retention", false)
				entry.State.RetentionSeq, entry.State.RetentionRevision = plan.Seq, plan.PolicyRevision
				return entry, nil, nil
			})
			if auditErr != nil {
				return result, auditErr
			}
			return result, err
		}
		_, err = inTx(ctx, db, sql.LevelReadCommitted, func(ctx context.Context, tx *sql.Tx) (audit.Entry, any, error) {
			run, err := audit.ApplyRetention(ctx, tx, manifest, c.operator)
			e := evidence(c, "operator.audit_retention.applied", "audit_retention", true)
			e.State.RetentionRevision, e.State.RetentionSeq, e.State.RetentionEntries, e.State.ArchiveHash = run.PolicyRevision, manifest.Seq, run.Deleted, manifest.ArchiveSHA256
			return e, nil, err
		})
		if code := audit.RefusalCode(err); code != "" {
			return result, refusal(ctx, db, c, err)
		}
		if err != nil {
			return result, err
		}
		result.Archives = append(result.Archives, manifest)
	}
	return result, nil
}

var errSkipAudit = errors.New("plan only")

func run(args []string, getenv func(string) string, stdout, stderr io.Writer) error {
	c, err := parse(args, stderr)
	if err != nil {
		return err
	}
	if c.area+" "+c.verb == "retention verify" && c.tenantID == "" {
		check, err := audit.VerifyArchives(c.archiveDir)
		if err != nil {
			return errors.New("archive directory unreadable")
		}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err = enc.Encode(check); err != nil {
			return err
		}
		if len(check.Problems) > 0 {
			return fmt.Errorf("%d archive problem(s)", len(check.Problems))
		}
		return nil
	}
	raw, err := config.MigrationURL(getenv)
	if err != nil {
		return err
	}
	db, err := postgres.Open(raw)
	if err != nil {
		return errors.New("operator database configuration invalid")
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	var operator bool
	if db.QueryRowContext(ctx, `SELECT session_user='framework_migrator' AND current_user=session_user
		AND to_regclass('control.tenant_residency') IS NOT NULL AND to_regclass('audit.retention_runs') IS NOT NULL`).Scan(&operator) != nil || !operator {
		return errors.New("operator database role or migration 99 unavailable")
	}
	return execute(ctx, c, db, stdout)
}

func main() {
	if err := run(os.Args[1:], os.Getenv, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
