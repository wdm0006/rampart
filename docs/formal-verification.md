# Formal verification: TLA+ model of the audit/apply decision

Rampart's decision layer — how a repo's audit outcome maps to the process
exit code and to the decision to write branch protection — is modeled as a
TLA+ spec in [`spec/tla/AuditApply.tla`](../spec/tla/AuditApply.tla) and
exhaustively model-checked by [TLC](https://github.com/tlaplus/tlaplus). The
check runs on every push and pull request (the `tla-model-check` CI job).

## Scope: what the model is, and is not

**The model abstracts one rampart run.** Each repository is read once and
lands in exactly one of the four taxonomy states from `summarizeAudit()`
(`internal/cli/audit.go`):

| Model state   | Rampart meaning                                                    |
| ------------- | ------------------------------------------------------------------ |
| `Compliant`   | readable, protection matches the config                            |
| `Violation`   | readable but non-compliant (drift)                                 |
| `Unreadable`  | read error: API error, rate limit, **timeout**, malformed response |
| `Skipped`     | explicitly excluded via `--exclude`                                |

Reads are nondeterministic, so TLC explores **every** possible assignment of
outcomes to repos. Once all reads finish, the exit decision of
`auditFailing()` is taken, then the apply phase writes (modeled as one write
API call: `github.SetRuleset` / `SetBranchProtection`) only to eligible
repos — readable non-compliant repos that are not skipped, per
`classifyApplyResults()` (`internal/cli/apply.go`) — and a post-write
verification re-read (`verifyApply()`) either reports success or fails.

**The refinement gap: TLC verifies the model, not the Go code.** The spec is
a hand-written abstraction of the decision logic; it is intentionally small
(no rules, diffs, baselines, or concurrency). A green TLC run means the
*design* satisfies the properties below under all interleavings and all
outcome assignments — it does not prove the Go implementation does. The gap
is accepted for the formal-verification ladder and narrowed by the
differential/mutation-testing tier below, which pins the implementation to
the same oracle decisions. If `auditFailing`, `classifyApplyResults`,
`summarizeAudit`, or `verifyApply` change behavior, this spec must be
updated in the same change.

## Tier 3: differential testing against an independent oracle

`internal/oracle` is a deliberately separate reference model of the same
decisions: `Classify` maps audit events (compliant, drift with failing-rule
sets, baseline-grandfathered drift, read errors, skips) to counts and exit
codes, and `Apply` maps apply events (write outcomes, verification
re-reads, dry-run) to writes, failures, and exit codes. It is structured
differently from the production code — count-driven and table-driven rather
than control-flow-driven — so a shared misreading of the contract is
unlikely.

`internal/cli/differential_test.go` drives Rapid-generated event sequences
(read failures, exclusions, baseline drift, dry-run vs apply, write
failures, verification outcomes) through the real production entry points
(`runAudit`, `applyCmd.RunE`) over stubbed gh seams, and asserts three
things against the oracle on every run: the process exit code, the emitted
write calls (order and targets), and the printed decision lines. The
failing-rule table in the test is the reference decision table: it maps each
synthetic scenario to the rules whose diffs must fail, independently of
`config.Compare`.

## Tier 3b: mutation gate

`scripts/mutation-gate.py` applies a curated manifest of
fail-closed-to-fail-open mutants to the decision layer — exit-code mapping
(`if failing { return 1 }` → `return 0` in both formats), unreadable
counting (`readErrorCount`, `classifyApplyResults`), and decision operators
(`shouldApply`, the `--fail-on` gate, `applyResultError`) — runs the test
suite against each mutant in a scratch copy of the repo, and fails if any
mutant survives. A surviving mutant means no test distinguishes the mutated
(fail-open) behavior from the real one; the gate runs as the `mutation-gate`
CI job and uploads its report as an artifact.

## Properties proved (and where each comes from)

Every invariant traces to a contract line in the README's [Exit
contract](../README.md#exit-contract) and `apply` sections:

| Invariant (spec/tla/AuditApply.tla) | Statement | Contract source |
| --- | --- | --- |
| `ExitCodeContract` | The audit exits 0 **iff** unreadable = 0 and violations = 0; skipped repos never flip the exit code on their own. | README, Exit contract: *"Non-compliant repositories exit non-zero"* and *"Unreadable repositories exit non-zero ... Read errors always fail"* |
| `NoWriteToIneligible` | A write API call only ever targets a repo read as non-compliant, i.e. never after a fail-closed (unreadable/skipped) decision. | README, Exit contract: *"Unreadable repositories ... fails the run rather than being silently skipped"*; `apply.go`: repos that *"could not be read ... will not be updated"* |
| `NoErrorReportedAsSuccess` | An unreadable or skipped repo is never written and never reported as applied; a timeout or read error can never surface as success. | README, Exit contract: *"reported as unreadable and fails the run rather than being silently skipped"* |
| `SuccessOnlyAfterVerifiedWrite` | Success is only ever reported for a repo whose post-write verification re-read passed. | README, apply: *"reports `verified` only when it is compliant"*; *"residual drift or verification read failures exit non-zero"* |

## How to run it

Locally (any JDK 11+):

```sh
curl -sSfL -o tla2tools.jar \
  https://github.com/tlaplus/tlaplus/releases/download/v1.8.0/tla2tools.jar
java -cp tla2tools.jar tlc2.TLC -config spec/tla/AuditApply.cfg spec/tla/AuditApply.tla
```

The model is bounded at 3 repos (`CONSTANT Repos = {r1, r2, r3}` in
`AuditApply.cfg`): 468 distinct states, checked exhaustively in well under a
second. CI runs the same command pinned to tla2tools v1.8.0 (sha256
`28db9aefb82351b746c3d87cfab58a9c82ae704ebcc9ee7544b79e68462d6f1b`), so the
check stays in the minutes-not-hours budget; the deadlock check is disabled
because the run has a legitimate terminal state (all repos read, exit
decided, each eligible repo written/failed/verified).

Latest local run (tla2tools 1.8.0, 3 repos):

```
Model checking completed. No error has been found.
953 states generated, 468 distinct states found, 0 states left on queue.
The depth of the complete state graph search is 11.
```
