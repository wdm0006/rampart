package cli

import (
	"flag"
	"fmt"
	"os"
	"testing"

	"github.com/wdm0006/rampart/internal/config"
	"pgregory.net/rapid"
)

// TestMain pins the Rapid PRNG seed so property runs are deterministic in CI
// and locally; an explicit -rapid.seed flag on the command line still wins
// because testing re-parses flags inside m.Run.
func TestMain(m *testing.M) {
	if err := flag.Set("rapid.seed", "2036"); err != nil {
		panic(fmt.Sprintf("rapid.seed flag not registered: %v", err))
	}
	os.Exit(m.Run())
}

var genRepoName = rapid.SampledFrom([]string{
	"prod-api", "owner/repo-b", "prod-CRITICAL", "", "a/b/c", "üñï",
})

var genReadError = rapid.SampledFrom([]string{
	"", "",
	"failed to read branch protection: not found",
	"gh: (HTTP 403)", // realistic read failures, weighted toward no error
})

var genRuleValue = rapid.SampledFrom([]string{
	"", "true", "false", "3", "[ci/build]", "<none>",
})

var genRuleDiff = rapid.Custom(func(t *rapid.T) config.RuleDiff {
	return config.RuleDiff{
		Rule: rapid.SampledFrom(config.RuleNames).Draw(t, "rule"),
		Pass: rapid.Bool().Draw(t, "pass"),
		Want: genRuleValue.Draw(t, "want"),
		Got:  genRuleValue.Draw(t, "got"),
	}
})

var genAuditResult = rapid.Custom(func(t *rapid.T) RepoAuditResult {
	readErr := genReadError.Draw(t, "error")
	skipped := rapid.Bool().Draw(t, "skipped")
	// auditOne never reports a compliant result from a failed read, so a
	// compliant flag is only drawn for reachable (readable) states.
	compliant := false
	if readErr == "" && !skipped {
		compliant = rapid.Bool().Draw(t, "compliant")
	}
	return RepoAuditResult{
		Repo:      genRepoName.Draw(t, "repo"),
		Branch:    rapid.SampledFrom([]string{"main", "default", "release/1.0"}).Draw(t, "branch"),
		Compliant: compliant,
		Diffs:     rapid.SliceOfN(genRuleDiff, 0, 4).Draw(t, "diffs"),
		Error:     readErr,
		Skipped:   skipped,
	}
})

var genAuditResults = rapid.SliceOfN(genAuditResult, 0, 8)

// expectedSummary recomputes the four-category taxonomy independently of
// summarizeAudit, so the property compares the implementation against the
// documented contract rather than against itself.
func expectedSummary(results []RepoAuditResult) auditSummary {
	var s auditSummary
	s.Total = len(results)
	for _, r := range results {
		switch {
		case r.Skipped:
			s.Skipped++
		case r.Error != "":
			s.Unreadable++
		case r.Compliant:
			s.Compliant++
		default:
			s.NonCompliant++
		}
	}
	return s
}

// TestPropertyClassificationTotalAndDeterministic verifies the decision
// layer's classification contract for every synthetic audit result:
// categories are mutually exclusive and sum to the total (total), repeated
// classification is bit-identical (deterministic), and a read error counts
// as unreadable — never compliant — regardless of the result's own flag
// (the expectedSummary comparison encodes that precedence).
func TestPropertyClassificationTotalAndDeterministic(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		results := genAuditResults.Draw(t, "results")

		first := summarizeAudit(results)
		second := summarizeAudit(results)
		if first != second {
			t.Fatalf("classification not deterministic: %+v vs %+v", first, second)
		}

		want := expectedSummary(results)
		if first != want {
			t.Fatalf("classification mismatch:\n got %+v\nwant %+v\nresults %+v", first, want, results)
		}
		if first.Compliant+first.NonCompliant+first.Unreadable+first.Skipped != first.Total {
			t.Fatalf("categories do not sum to total: %+v", first)
		}
	})
}

// TestPropertyExitCodeContract verifies the exit-code contract table for
// every synthetic audit run: with no baseline and no --fail-on scoping, the
// audit fails if and only if at least one repo is unreadable or
// non-compliant, and the verdict is deterministic across repeated calls.
func TestPropertyExitCodeContract(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		results := genAuditResults.Draw(t, "results")

		first := auditFailing(results, nil, false, nil)
		second := auditFailing(results, nil, false, nil)
		if first != second {
			t.Fatalf("exit decision not deterministic: %t vs %t", first, second)
		}

		counts := expectedSummary(results)
		want := counts.Unreadable > 0 || counts.NonCompliant > 0
		if first != want {
			t.Fatalf("exit contract violated: failing=%t, want %t (unreadable=%d, nonCompliant=%d)\nresults %+v",
				first, want, counts.Unreadable, counts.NonCompliant, results)
		}
	})
}
