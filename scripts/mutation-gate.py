#!/usr/bin/env python3
"""Mutation gate for rampart's decision layer (formal-verification tier 3).

Applies a curated manifest of fail-closed-to-fail-open mutants to the audit
and apply decision code (exit-code mapping, unreadable counting, decision
operators), runs the test suite (differential oracle tests included) against
each mutant in a scratch copy of the repo, and fails if any mutant survives.

A surviving mutant means no test in the suite distinguishes the mutated
(fail-open) behavior from the real one - exactly the refinement gap the
differential suite exists to close.

Usage: python3 scripts/mutation-gate.py [--report=mutation-report.md]
"""

import argparse
import shutil
import subprocess
import sys
import tempfile
from pathlib import Path

REPO = Path(__file__).resolve().parent.parent

# Test packages exercised against every mutant. The differential oracle
# tests in internal/cli are the primary killers; internal/oracle and
# internal/config pin the reference model and comparison semantics.
TEST_PACKAGES = ["./internal/cli", "./internal/oracle", "./internal/config"]

# Each mutant: (id, file, direction, description, old, new).
# "fail-open" mutants weaken a fail-closed guarantee (the gated set);
# "inverse" mutants strengthen it into always-fail (decision-operator
# checks that the suite also pins the exact operator, not just its sign).
MUTANTS = [
    (
        "AUD-EXIT-TEXT-001",
        "internal/cli/audit.go",
        "fail-open",
        "text-format exit mapping: failing audit returns 0",
        "\tif failing {\n\t\treturn 1\n\t}\n\treturn 0\n}\n\n// auditError",
        "\tif failing {\n\t\treturn 0\n\t}\n\treturn 0\n}\n\n// auditError",
    ),
    (
        "AUD-EXIT-JSON-001",
        "internal/cli/audit.go",
        "fail-open",
        "JSON-format exit mapping: failing audit returns 0",
        "\t\tif failing {\n\t\t\treturn 1\n\t\t}\n\t\treturn 0\n\t}\n\n\tprintAuditText",
        "\t\tif failing {\n\t\t\treturn 0\n\t\t}\n\t\treturn 0\n\t}\n\n\tprintAuditText",
    ),
    (
        "AUD-UNREADABLE-GATE-001",
        "internal/cli/audit.go",
        "fail-open",
        "default gate: unreadable repos alone no longer fail the run (|| -> &&)",
        "counts.NonCompliant > 0 || counts.Unreadable > 0",
        "counts.NonCompliant > 0 && counts.Unreadable > 0",
    ),
    (
        "AUD-COMPLIANT-COUNT-001",
        "internal/cli/audit.go",
        "fail-open",
        "default gate: a single non-compliant repo no longer fails the run",
        "counts.NonCompliant > 0 || counts.Unreadable > 0",
        "counts.NonCompliant > 1 || counts.Unreadable > 0",
    ),
    (
        "AUD-FAILON-READERR-001",
        "internal/cli/audit.go",
        "fail-open",
        "--fail-on gate: unreadable repos no longer fail the run",
        "\t\tif r.Error != \"\" {\n\t\t\treturn true\n\t\t}",
        "\t\tif r.Error != \"\" {\n\t\t\treturn false\n\t\t}",
    ),
    (
        "AUD-FAILON-OPER-001",
        "internal/cli/audit.go",
        "fail-open",
        "--fail-on gate: diff pass/fail operator inverted",
        "if !d.Pass && failOn[d.Rule] && !ev.isBaselined(r.Repo, d.Rule) {",
        "if d.Pass && failOn[d.Rule] && !ev.isBaselined(r.Repo, d.Rule) {",
    ),
    (
        "AUD-FAILON-BASELINE-001",
        "internal/cli/audit.go",
        "inverse",
        "--fail-on gate: baseline grandfathering dropped",
        "if !d.Pass && failOn[d.Rule] && !ev.isBaselined(r.Repo, d.Rule) {",
        "if !d.Pass && failOn[d.Rule] {",
    ),
    (
        "AUD-WRITEBASELINE-READERR-001",
        "internal/cli/audit.go",
        "fail-open",
        "--write-baseline: a single unreadable repo no longer fails the run",
        "return readErrorCount(results) > 0",
        "return readErrorCount(results) > 1",
    ),
    (
        "AUD-READCOUNT-001",
        "internal/cli/baseline.go",
        "fail-open",
        "unreadable counting: read errors never counted",
        "if !r.Skipped && r.Error != \"\" {",
        "if r.Skipped && r.Error != \"\" {",
    ),
    (
        "APP-READERR-CLASSIFY-001",
        "internal/cli/apply.go",
        "fail-open",
        "apply classification: read errors silently dropped",
        "case r.Error != \"\":\n\t\t\tc.ReadErrors = append(c.ReadErrors, r)",
        "case r.Error != \"\":\n\t\t\t_ = r",
    ),
    (
        "APP-READERR-COUNT-001",
        "internal/cli/apply.go",
        "fail-open",
        "apply unreadable count forced to zero",
        "readErrors := len(classified.ReadErrors)",
        "readErrors := 0",
    ),
    (
        "APP-DRYRUN-READERR-001",
        "internal/cli/apply.go",
        "fail-open",
        "dry-run read-error exit suppressed",
        "if dryRun && readErrors > 0 {",
        "if dryRun && readErrors < 0 {",
    ),
    (
        "APP-EXIT-MAP-001",
        "internal/cli/apply.go",
        "fail-open",
        "apply exit mapping: failed updates always exit 0",
        "return applyResultError(dryRun, failed)",
        "_ = dryRun\n\t\treturn nil",
    ),
    (
        "APP-SHOULDAPPLY-READERR-001",
        "internal/cli/apply.go",
        "fail-open",
        "repos with unreadable protection become eligible for writes",
        "return !result.Compliant && !result.Skipped && result.Error == \"\"",
        "return !result.Compliant && !result.Skipped",
    ),
    (
        "APP-SHOULDAPPLY-COMPLIANT-001",
        "internal/cli/apply.go",
        "fail-open",
        "eligibility operator inverted: compliant repos are rewritten",
        "return !result.Compliant && !result.Skipped && result.Error == \"\"",
        "return result.Compliant && !result.Skipped && result.Error == \"\"",
    ),
    (
        "APP-VERIFY-READERR-001",
        "internal/cli/apply.go",
        "fail-open",
        "verification read failure no longer counts as a failed update",
        "if result.Error != \"\" || result.Skipped {",
        "if result.Error != \"\" && result.Skipped {",
    ),
    (
        "APP-RESULTERR-COND-001",
        "internal/cli/apply.go",
        "inverse",
        "applyResultError: successful apply runs report an error",
        "if dryRun || failed == 0 {",
        "if dryRun && failed == 0 {",
    ),
]


def apply_mutant(src: Path, dst: Path, old: str, new: str) -> None:
    rel = src.relative_to(REPO)
    text = src.read_text()
    count = text.count(old)
    if count != 1:
        raise SystemExit(
            f"mutant anchor for {rel} matched {count} times (want 1); "
            "the manifest is stale - fix the anchor"
        )
    dst.write_text(text.replace(old, new))


def run_suite(workdir: Path) -> subprocess.CompletedProcess:
    return subprocess.run(
        ["go", "test", *TEST_PACKAGES],
        cwd=workdir,
        capture_output=True,
        text=True,
        timeout=600,
    )


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--report", default=str(REPO / "mutation-report.md"))
    args = ap.parse_args()

    go = shutil.which("go")
    if not go:
        raise SystemExit("go not found in PATH")

    results = []
    with tempfile.TemporaryDirectory(prefix="rampart-mutants-") as tmp:
        workdir = Path(tmp) / "rampart"
        shutil.copytree(
            REPO,
            workdir,
            ignore=shutil.ignore_patterns(".git", "dist", "testdata/rapid"),
        )

        for mid, rel, direction, desc, old, new in MUTANTS:
            src = REPO / rel
            apply_mutant(src, workdir / rel, old, new)
            # A mutant must compile (tests included) before it can be judged:
            # a build failure is a broken manifest entry, not a kill.
            vet = subprocess.run(
                ["go", "vet", "./internal/cli"],
                cwd=workdir,
                capture_output=True,
                text=True,
                timeout=300,
            )
            if vet.returncode != 0:
                raise SystemExit(
                    f"mutant {mid} does not compile; fix the manifest:\n{vet.stderr}"
                )
            proc = run_suite(workdir)
            status = "killed" if proc.returncode != 0 else "SURVIVED"
            results.append((mid, rel, direction, desc, status))
            print(f"[{status:8}] {mid}: {desc}", flush=True)
            # Revert.
            shutil.copy2(src, workdir / rel)

    # Pristine sanity: the unmutated suite must be green, else every "kill"
    # is meaningless.
    pristine = run_suite(REPO)
    pristine_ok = pristine.returncode == 0

    killed = sum(1 for r in results if r[4] == "killed")
    survivors = [r for r in results if r[4] != "killed"]

    lines = [
        "# Mutation report - decision layer",
        "",
        f"Suite: `go test {' '.join(TEST_PACKAGES)}` | "
        f"mutants: {len(results)} | killed: {killed} | survived: {len(survivors)} | "
        f"pristine suite: {'green' if pristine_ok else 'RED (invalidates run)'}",
        "",
        "| Mutant | Direction | Target | Status |",
        "|---|---|---|---|",
    ]
    for mid, rel, direction, desc, status in results:
        target = f"`{rel}` - {desc}"
        lines.append(f"| `{mid}` | {direction} | {target} | {status} |")
    lines.append("")
    if survivors:
        lines.append(
            "**Gate: FAILED** - surviving mutants ("
            + ", ".join(m[0] for m in survivors)
            + ") are fail-open behaviors no test distinguishes from the real one."
        )
    elif pristine_ok:
        lines.append("**Gate: PASSED** - every mutant killed by the suite.")
    else:
        lines.append("**Gate: FAILED** - pristine suite is red; kills are meaningless.")

    report = "\n".join(lines) + "\n"
    Path(args.report).write_text(report)
    print(report)

    if survivors or not pristine_ok:
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
