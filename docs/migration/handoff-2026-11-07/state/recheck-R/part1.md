# Independent re-check of the fix for TH-01 and TH-09 (`abd00d3`)

Reviewer worktree: `/home/user/recheck`, branch `review/takeover-third-recheck`, at `abd00d3` (branch `claude/framework-m10-m14-integrator-jjdkta`). Range under check: `860e9c7..abd00d3`, one commit: `internal/ai/redact.go` +30/-10,
`internal/ai/redact_prose_test.go` +99, `internal/ai/redact_shapes_test.go` +2 (`git diff --numstat`). The documents that describe it are the integrator's facts file (`AGENT_FACTS.md`, not in the tree), ADR104 Amendment C item 16 a and b, and the third review
([TAKEOVER_THIRD_INDEPENDENT_REVIEW.md](TAKEOVER_THIRD_INDEPENDENT_REVIEW.md), TH-01 to TH-08), which were read first with `AGENTS.md` and `CLAUDE.md`.

Written by a reviewer that did not write the fix. It changed no product code, test or ADR: every probe was an untracked package or file of this worktree (`internal/zzf33` = `f33a0b5:internal/ai/redact.go` and `redact_fold.go`, `internal/zzprev` = the same at `05575d4`,
`internal/zzhead` = the two files of this tree with `package ai` renamed (`diff` against the integrator's copy: empty), `internal/zzdiff` = the probe tests; `redact_fold.go` is byte-identical at the three revisions, so every differential is `redact.go` against `redact.go`)
and was deleted before this file was committed. A negative control edited one tracked file, ran the tests, restored it with `git checkout -- <file>` and proved the restore with `git diff --quiet -- <file>`. The integrator's probe sources
(`zzdiff` and the three scratch packages) were reused as tools; the repository prose of `05575d4` was exported with `git archive` into the scratch directory, so nothing in another worktree was opened. **Every secret-shaped input was generated at run time** from a label by
a seeded generator (random alphanumerics of the eight shapes of the third review: letters and digits, letters only, lower case only, upper case only, digits only, one symbol of the eleven that the code counts, one punctuation mark that it does not count, two words and a
hyphen); a leak is "the generated value is a substring of the output". This file names shapes and writes `<S>`, `<T>`, `<U>` for generated values; it holds no secret-shaped literal and no escape of a surrogate. Nothing of any `.env` was read; no database was touched;
`/home/user/Framwork`, `/home/user/gate`, `/home/user/docs-third`, `/home/user/review-third`, `/home/user/triage-probes`, `main` and every other branch were not touched; nothing was pushed.

Notation: A = `f33a0b5`, B = `05575d4`, C = `abd00d3` (the fix). "Redacts" means the generated value is gone from the output; "leaks" that it is in it; a table cell `A B C` has one letter per version, `.` redacted, `L` leaks.
Host: 4 cores, 15 GB, Go 1.27.3 through `./scripts/go.sh` (`GOTOOLCHAIN=local`). One heavy process of mine at a time. Another agent brought up Docker and the frontend during the first half hour, so absolute timings are noisy; the cost figures are ratios taken in
one process, and the noise is given next to them.
