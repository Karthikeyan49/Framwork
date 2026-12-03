// bundle is the offline operator tool of ADR077: it exports an application document as a
// versioned, hash-pinned bundle, verifies a bundle and plans its import against a target catalog
// (a dry run: nothing is written anywhere), and prints the data dictionary. It opens no database
// and no network connection; tenant imports go through the audited API route, which appends a
// draft revision only.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/Karthikeyan49/Framwork/internal/compiler"
	"github.com/Karthikeyan49/Framwork/internal/metadata"
	"github.com/Karthikeyan49/Framwork/internal/portability"
	"github.com/Karthikeyan49/Framwork/internal/tools"
)

const usage = `usage:
  bundle export -source app.json -out app.bundle [-tool-catalog catalog.json] [-tenant uuid]
  bundle verify -in app.bundle -hash sha256 [-app app.id] [-namespace ns] [-tool-catalog catalog.json] [-tenant uuid] [-secrets-dir dir]
  bundle dictionary (-in app.bundle | -source app.json) [-format json|markdown] [-tool-catalog catalog.json] [-tenant uuid]`

// maxSourceBytes bounds a source document read from disk (the large authoring envelope).
const maxSourceBytes = metadata.MaxLargeBytes + metadata.RequestEnvelopeBytes

func main() {
	os.Exit(run(context.Background(), os.Args[1:], os.Stdout, os.Stderr))
}

// run returns 0 on success, 1 on a refusal or failure and 2 on a usage error. Messages carry
// closed codes and hashes only, never file contents, paths of secrets or secret values.
func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) < 1 {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	fs := flag.NewFlagSet("bundle "+args[0], flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	source := fs.String("source", "", "application document (JSON)")
	in := fs.String("in", "", "bundle archive")
	out := fs.String("out", "", "bundle archive to write")
	hash := fs.String("hash", "", "expected bundle hash")
	app := fs.String("app", "", "target application id")
	namespace := fs.String("namespace", "", "target namespace")
	catalogFile := fs.String("tool-catalog", "", "operator tool catalog (tool-catalog-v1)")
	tenant := fs.String("tenant", "", "tenant whose view of the tool catalog applies")
	secretsDir := fs.String("secrets-dir", "", "tool secrets directory (presence check only)")
	format := fs.String("format", "json", "dictionary format: json or markdown")
	if err := fs.Parse(args[1:]); err != nil || fs.NArg() != 0 {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	catalog, err := loadCatalog(*catalogFile, *tenant)
	if err != nil {
		fmt.Fprintln(stderr, "tool catalog unavailable or invalid")
		return 1
	}
	fail := func(err error) int {
		var refusal *portability.Refusal
		if errors.As(err, &refusal) {
			fmt.Fprintln(stderr, "refused:", refusal.Code)
			for _, d := range refusal.Diagnostics {
				fmt.Fprintf(stderr, "  %s %s\n", d.Code, d.Path)
			}
			return 1
		}
		fmt.Fprintln(stderr, "failed:", err)
		return 1
	}
	switch args[0] {
	case "export":
		if *source == "" || *out == "" {
			fmt.Fprintln(stderr, usage)
			return 2
		}
		b, err := exportSource(*source, catalog)
		if err != nil {
			return fail(err)
		}
		archive, err := b.Archive()
		if err != nil {
			return fail(err)
		}
		if err = os.WriteFile(*out, archive, 0o644); err != nil {
			return fail(errors.New("cannot write the bundle"))
		}
		fmt.Fprintln(stdout, b.Hash())
		return 0
	case "verify":
		if *in == "" || *hash == "" {
			fmt.Fprintln(stderr, usage)
			return 2
		}
		b, err := openFile(*in, *hash)
		if err != nil {
			return fail(err)
		}
		target := portability.Target{AppID: *app, Namespace: *namespace, Catalog: catalog}
		if target.AppID == "" {
			target.AppID = b.Manifest().Application.AppID
		}
		if *secretsDir != "" {
			target.Secrets = presence{tools.FileSecrets{Dir: *secretsDir}}
		}
		plan, err := portability.PlanImport(ctx, b, target)
		if err != nil {
			return fail(err)
		}
		return printJSON(stdout, plan.Report)
	case "dictionary":
		var program compiler.Program
		switch {
		case *in != "" && *source == "":
			b, err := openFile(*in, *hash)
			if err != nil {
				return fail(err)
			}
			program = b.Program()
		case *source != "" && *in == "":
			b, err := exportSource(*source, catalog)
			if err != nil {
				return fail(err)
			}
			program = b.Program()
		default:
			fmt.Fprintln(stderr, usage)
			return 2
		}
		d, err := portability.BuildDictionary(program)
		if err != nil {
			return fail(err)
		}
		switch *format {
		case "json":
			return printJSON(stdout, d)
		case "markdown":
			_, _ = stdout.Write(d.Markdown())
			return 0
		}
		fmt.Fprintln(stderr, usage)
		return 2
	}
	fmt.Fprintln(stderr, usage)
	return 2
}

func loadCatalog(path, tenant string) (compiler.Catalog, error) {
	c := compiler.PlatformCatalog()
	c.ToolCatalog = tools.EmptyCatalog()
	c.Tenant = tenant
	if path == "" {
		return c, nil
	}
	raw, err := readBounded(path, tools.MaxCatalogBytes)
	if err != nil {
		return c, err
	}
	if c.ToolCatalog, err = tools.LoadCatalog(raw); err != nil {
		return c, err
	}
	return c, nil
}

func exportSource(path string, catalog compiler.Catalog) (portability.Bundle, error) {
	raw, err := readBounded(path, maxSourceBytes)
	if err != nil {
		return portability.Bundle{}, errors.New("cannot read the source document")
	}
	validator, err := metadata.NewValidator()
	if err != nil {
		return portability.Bundle{}, err
	}
	source, err := validator.Parse(raw)
	if err != nil {
		return portability.Bundle{}, &portability.Refusal{Code: portability.CodeSourceInvalid}
	}
	program, diagnostics := compiler.Compile(source, catalog)
	if !program.Valid() {
		return portability.Bundle{}, &portability.Refusal{Code: portability.CodeCompileFailed, Diagnostics: diagnostics}
	}
	// The offline export has no stored revision: provenance records the time only.
	return portability.Export(source, program, catalog.ToolCatalog, &portability.Provenance{ExportedAt: time.Now().UTC().Format(time.RFC3339)})
}

func openFile(path, hash string) (portability.Bundle, error) {
	raw, err := readBounded(path, portability.MaxArchiveBytes)
	if err != nil {
		return portability.Bundle{}, &portability.Refusal{Code: portability.CodeTooLarge}
	}
	return portability.Open(raw, hash)
}

func readBounded(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(raw)) > limit {
		return nil, errors.New("file too large")
	}
	return raw, nil
}

func printJSON(w io.Writer, v any) int {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return 1
	}
	_, _ = w.Write(append(raw, '\n'))
	return 0
}

// presence checks that a secret reference resolves; the value is discarded immediately.
type presence struct{ secrets tools.FileSecrets }

func (p presence) Has(ctx context.Context, ref string) bool {
	_, err := p.secrets.Resolve(ctx, ref)
	return err == nil
}
