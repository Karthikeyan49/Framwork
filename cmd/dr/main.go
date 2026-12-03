// dr is the database-free helper of the backup and restore drill (ADR073,
// docs/operations/DR_DRILL_RUNBOOK.md). scripts/dr-drill.sh calls it; it never reads a DSN,
// a password or .env, and prints only key ids, counts, hashes and the report.
//
//	dr keygen -key FILE                 create a 32-byte operator key (mode 0600, never overwrites)
//	dr key-id -key FILE                 print the public key id
//	dr encrypt -key FILE                stdin -> encrypted stdout
//	dr decrypt -key FILE                encrypted stdin -> stdout (non-zero on any tampering)
//	dr wal-tar -key FILE -dir DIR       decrypt shipped WAL files into one tar on stdout
//	dr fingerprint-sql                  print the fingerprint SQL for psql -qAt
//	dr compare -source A -restored B    compare two fingerprints (non-zero on difference)
//	dr report -dir DIR                  write DIR/report.json and DIR/dr_drill.prom (non-zero unless PASS)
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Karthikeyan49/Framwork/internal/dr"
)

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: dr keygen|key-id|encrypt|decrypt|wal-tar|fingerprint-sql|compare|report")
	}
	fs := flag.NewFlagSet("dr "+args[0], flag.ContinueOnError)
	fs.SetOutput(stderr)
	keyFile := fs.String("key", "", "Operator backup key file")
	dir := fs.String("dir", "", "Directory")
	source := fs.String("source", "", "Source fingerprint JSON")
	restored := fs.String("restored", "", "Restored fingerprint JSON")
	if err := fs.Parse(args[1:]); err != nil || fs.NArg() != 0 {
		return errors.New("invalid arguments; see -help")
	}
	key := func() ([]byte, error) {
		if *keyFile == "" {
			return nil, errors.New("-key is required")
		}
		return dr.LoadKey(*keyFile)
	}
	switch args[0] {
	case "keygen":
		if *keyFile == "" {
			return errors.New("-key is required")
		}
		id, err := dr.GenerateKey(*keyFile)
		if err != nil {
			return err
		}
		fmt.Fprintln(stdout, id)
	case "key-id":
		k, err := key()
		if err != nil {
			return err
		}
		fmt.Fprintln(stdout, dr.KeyID(k))
	case "encrypt", "decrypt":
		k, err := key()
		if err != nil {
			return err
		}
		if args[0] == "encrypt" {
			_, err = dr.Encrypt(stdout, stdin, k)
		} else {
			_, err = dr.Decrypt(stdout, stdin, k)
		}
		return err
	case "wal-tar":
		k, err := key()
		if err != nil {
			return err
		}
		if *dir == "" {
			return errors.New("-dir is required")
		}
		n, err := dr.WriteWALTar(stdout, *dir, k)
		if err != nil {
			return err
		}
		fmt.Fprintf(stderr, "decrypted %d WAL file(s)\n", n)
	case "fingerprint-sql":
		_, err := io.WriteString(stdout, dr.FingerprintSQL)
		return err
	case "compare":
		a, err := readFingerprint(*source)
		if err != nil {
			return err
		}
		b, err := readFingerprint(*restored)
		if err != nil {
			return err
		}
		diffs := dr.Compare(a, b)
		problems := append(a.Invariants(), b.Invariants()...)
		out, _ := json.MarshalIndent(map[string]any{"differences": diffs, "invariant_problems": problems}, "", "  ")
		fmt.Fprintln(stdout, string(out))
		if len(diffs)+len(problems) > 0 {
			return errors.New("fingerprints differ or an invariant failed")
		}
	case "report":
		if *dir == "" {
			return errors.New("-dir is required")
		}
		return report(*dir, stdout)
	default:
		return errors.New("unknown command")
	}
	return nil
}

func readFingerprint(path string) (dr.Fingerprint, error) {
	if path == "" {
		return dr.Fingerprint{}, errors.New("-source and -restored are required")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return dr.Fingerprint{}, errors.New("fingerprint file unreadable")
	}
	return dr.ParseFingerprint(raw)
}

func report(dir string, stdout io.Writer) error {
	timings, source, restored, drill, inputErr := dr.ReadDrillDir(dir)
	if timings == nil {
		timings = dr.Timings{}
	}
	r := dr.BuildReport(timings, source, restored, drill, time.Now())
	if inputErr != nil {
		r.Checks = append(r.Checks, dr.Check{Name: "inputs_complete", Result: "FAIL", Detail: inputErr.Error()})
		r.Result = "FAIL"
	}
	raw, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	if err = os.WriteFile(filepath.Join(dir, "report.json"), raw, 0o600); err != nil {
		return errors.New("report not writable")
	}
	if err = os.WriteFile(filepath.Join(dir, "dr_drill.prom"), []byte(r.Textfile()), 0o644); err != nil {
		return errors.New("metrics textfile not writable")
	}
	var summary bytes.Buffer
	fmt.Fprintf(&summary, "DR drill %s: RPO %.1fs (objective %ds), RTO %.1fs (objective %ds)\n", r.Result, r.Measured.RPOSeconds, dr.RPOObjectiveSeconds, r.Measured.RTOSeconds, dr.RTOObjectiveSeconds)
	for _, c := range r.Checks {
		fmt.Fprintf(&summary, "  %-4s %s %s\n", c.Result, c.Name, strings.TrimSpace(c.Detail))
	}
	_, _ = stdout.Write(summary.Bytes())
	if r.Result != "PASS" {
		return errors.New("DR drill FAILED; see report.json")
	}
	return nil
}

func main() {
	if err := run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
