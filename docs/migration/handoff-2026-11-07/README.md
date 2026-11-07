# Handoff of 7 November 2026: milestone line M10-M14, the redactor fix of TH-01 and TH-09

This folder is a wrap-up. The owner stopped the previous session and moved the work to another assistant; nothing in it is a verdict. Start with [NEXT_SESSION_PROMPT.md](NEXT_SESSION_PROMPT.md): it is the complete prompt for a new conversation (the state of the branches, what is done, what is not, the owner's decisions, the standing rules). Everything here is documentation: no file in this folder is compiled, run or wired into a build, a test or `make check`.

## Contents

| path | what it is |
|---|---|
| `NEXT_SESSION_PROMPT.md` | the resume prompt |
| `state/AGENT_FACTS.md`, `state/AGENT_FACTS_v2.md` | the integrator's facts for the first form (`abd00d3`) and the second form (`45edf24`) of the fix; the second wins where they differ; figures with the log that holds each |
| `state/R2_INTERIM.md` | the second re-check's interim message (RS-01 to RS-03) and the integrator's plan after it |
| `state/fixmsg2.txt`, `state/fixmsg3.txt` | drafts of the final commit message of `45edf24` (the commit still has a placeholder message); `fixmsg3.txt` is the later one and its figures from the second re-check come from its interim message: check them against `state/recheck-R2/` |
| `state/briefs/` | the briefs that were given to the helper agents (a template for the two-agent protocol: documents, independent re-check, gate) |
| `state/recheck-R/`, `state/recheck-R2/` | the notes, drafts, scripts and logs of the first re-check (lost to a container restart; drafts saved) and of the second (stopped at a usage limit) |
| `state/v2/`, `state/v3/`, `state/triage/` | the integrator's logs, mutation scripts (`mut_v2.py`, `mut_v3.py`, `mut.py`) and the first form's work in progress (`.go.txt`) |
| `state/gate/` | the gate agent's runbook and runner for this class of host (`runbook.md`, `gate.sh`, helpers) |
| `state/secretscan.sh` | the local secret scan of the added lines of a revision range |
| `state/th-report.md` | the integrator's working copy of the third review's summary |
| `probes/zzdiff/*.go.txt` | the differential generators and probes (renamed from `.go` so that nothing compiles them) |
| `probes/wrappers/` | the exported wrappers that the probes use over scratch copies of `redact.go` |

Two probe files of the third review that held credential-shaped literals (`zz_review_cost_test.go`, `zz_review_other_test.go`) were left out on purpose, as the owner's rule is that no secret-looking literal is committed; the third review's report condenses what they did.

## How to use the probes (needs a Go 1.27.3 checkout of this repository)

1. In a scratch checkout, make the scratch packages: `state/recheck-R2/regen.sh` shows how (`git show <rev>:internal/ai/redact.go` and `redact_fold.go` into `internal/zzf33` for `f33a0b5`, `internal/zzprev` for `05575d4`, `internal/zzfirst` for `abd00d3`, `internal/zzhead` for the tree, with `package ai` renamed), then copy the wrappers of `probes/wrappers/<pkg>/` next to each (drop the `.txt`).
2. Copy `probes/zzdiff/*.go.txt` to `internal/zzdiff/*.go` (drop the `.txt`).
3. Run, for example: `RC_N=100000 RC_LABEL=recheck/run1 ./scripts/go.sh test -count=1 -run TestRCSecretsDifferential -v ./internal/zzdiff` (3 minutes) and `RC_N=40000 RC_LABEL=recheck/run3 RC_DIMS=1 RC_GROUPS=40 ...`; `ZZ_COMBOS=40000 ... -run TestZZSQLDifferential`; `TestRCOrdinaryPrice`, `TestRCOrdinaryMixture`, `TestRCProperty`; R2's `TestR2*`. Every secret-shaped value is generated at run time from a label.
4. Delete every scratch package and probe file before committing (`git status --porcelain --untracked-files=all` must show only what you mean to commit). These scratch packages must never be committed as Go code.

## Open markers in the documents

13 `<<RECHECK>>` and 1 `<<GATE>>` markers stand where a link to the second re-check's report, its review status, or the gate record goes (list in the prompt, section 4). `TAKEOVER_THIRD_FIX_RECHECK.md` has 12 `PENDING-*` markers. Do not remove a marker until the thing it stands for exists.
