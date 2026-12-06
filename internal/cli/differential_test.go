package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/spf13/pflag"
	"github.com/wdm0006/rampart/internal/config"
	"github.com/wdm0006/rampart/internal/github"
	"github.com/wdm0006/rampart/internal/oracle"
	"pgregory.net/rapid"
)

// Differential model tests: generated event sequences are driven through the
// real audit and apply decision paths (runAudit / applyCmd.RunE) with the gh
// API mocked at the same seams production reads and writes through, and the
// observed decisions, emitted calls, and exit codes are compared against the
// independent reference model in internal/oracle. Together with the fixed
// decision tables in the oracle package this closes the TLA+ refinement gap:
// the implementation is pinned to the same contract TLC checks at the design
// level. See docs/formal-verification.md.

// planKind is a synthetic per-repo scenario: what a read of the repo yields
// and, for drift repos, which rules fail. The desired policy is fixed as
// require_pull_request: true, required_approvals: 1.
type planKind int

const (
	planCompliant planKind = iota
	planPROff              // require_pull_request fails
	planApprovals          // required_approvals fails (actual 2, want 1)
	planBoth               // both fail
	planChecks             // require_status_checks fails (actual on, want off)
	planReadError
	planSkipped
)

// Weighted toward compliant repos so generated sequences mix categories.
var genPlanKind = rapid.SampledFrom([]planKind{
	planCompliant, planCompliant, planPROff, planApprovals,
	planBoth, planChecks, planReadError, planSkipped,
})

// auditActual returns the classic-protection state a repo reports for a
// scenario. ruleset reads always report no protection, so the merged actual
// equals this value.
func auditActual(kind planKind) (config.Rules, error) {
	switch kind {
	case planCompliant:
		return config.Rules{RequirePullRequest: true, RequiredApprovals: 1}, nil
	case planPROff:
		return config.Rules{RequirePullRequest: false, RequiredApprovals: 1}, nil
	case planApprovals:
		return config.Rules{RequirePullRequest: true, RequiredApprovals: 2}, nil
	case planBoth:
		return config.Rules{RequirePullRequest: false, RequiredApprovals: 2}, nil
	case planChecks:
		return config.Rules{RequirePullRequest: true, RequiredApprovals: 1, RequireStatusChecks: true}, nil
	case planReadError:
		return config.Rules{}, errors.New("gh: (HTTP 403) read failed")
	case planSkipped:
		// Excluded repos are never read; unreachable.
		return config.Rules{}, nil
	}
	panic("unreachable")
}

// failingRules is the reference table mapping a scenario to the rules whose
// diffs fail under the fixed desired policy (Compare with allowStricter
// false). The oracle events are built from this table, not from production.
var failingRules = map[planKind][]string{
	planCompliant: nil,
	planPROff:     {"require_pull_request"},
	planApprovals: {"required_approvals"},
	planBoth:      {"require_pull_request", "required_approvals"},
	planChecks:    {"require_status_checks"},
	planReadError: nil,
	planSkipped:   nil,
}

type repoPlan struct {
	Repo string
	Kind planKind
	// Baselined marks failing rules grandfathered by an active baseline
	// (Drift repos only).
	Baselined map[string]bool
	// Write and Verify apply to drift repos in apply scenarios.
	Write  oracle.WriteResult
	Verify oracle.VerifyResult
}

var genWrite = rapid.SampledFrom([]oracle.WriteResult{oracle.WriteSucceeded, oracle.WriteSucceeded, oracle.WriteFailed})
var genVerify = rapid.SampledFrom([]oracle.VerifyResult{
	oracle.VerifyConfirmed, oracle.VerifyConfirmed, oracle.VerifyResidualDrift, oracle.VerifyReadError,
})

func drawPlan(t *rapid.T, i int, kindGen *rapid.Generator[planKind]) repoPlan {
	p := repoPlan{
		Repo: fmt.Sprintf("repo-%d", i),
		Kind: kindGen.Draw(t, "kind"),
	}
	p.Baselined = map[string]bool{}
	for _, rule := range failingRules[p.Kind] {
		if rapid.Bool().Draw(t, "baselined") {
			p.Baselined[rule] = true
		}
	}
	if p.Kind == planPROff { // apply-relevant drift
		p.Write = genWrite.Draw(t, "write")
		if p.Write == oracle.WriteSucceeded {
			p.Verify = genVerify.Draw(t, "verify")
		}
	}
	return p
}

// genAuditPlans generates a fleet plan for audit scenarios.
var genAuditPlans = rapid.Custom(func(t *rapid.T) []repoPlan {
	n := rapid.IntRange(0, 6).Draw(t, "n")
	plans := make([]repoPlan, n)
	for i := range plans {
		plans[i] = drawPlan(t, i, genPlanKind)
	}
	return plans
})

// genApplyPlans generates a fleet plan for apply scenarios. Apply drift is
// restricted to planPROff: the other drift scenarios are stricter than the
// desired policy, so apply routes them through the unenforceable-rules
// machinery, which existing unit tests pin and the oracle deliberately does
// not model (it operates at the event level of the TLA+ spec).
var genApplyPlans = rapid.Custom(func(t *rapid.T) []repoPlan {
	kindGen := rapid.SampledFrom([]planKind{
		planCompliant, planCompliant, planPROff, planPROff, planReadError, planSkipped,
	})
	n := rapid.IntRange(0, 6).Draw(t, "n")
	plans := make([]repoPlan, n)
	for i := range plans {
		plans[i] = drawPlan(t, i, kindGen)
	}
	return plans
})

func oracleEvents(plans []repoPlan) []oracle.Event {
	events := make([]oracle.Event, len(plans))
	for i, p := range plans {
		kind := oracle.Compliant
		switch p.Kind {
		case planReadError:
			kind = oracle.ReadError
		case planSkipped:
			kind = oracle.Skipped
		case planCompliant:
		default:
			kind = oracle.Drift
		}
		e := oracle.Event{Repo: p.Repo, Kind: kind, Failing: failingRules[p.Kind]}
		for _, rule := range e.Failing {
			if p.Baselined[rule] {
				e.Baselined = append(e.Baselined, rule)
			}
		}
		events[i] = e
	}
	return events
}

// auditGateSets is the space of --fail-on gates the model exercises over the
// drift universe above (nil = flag unset).
var auditGateSets = [][]string{
	nil,
	{"require_pull_request"},
	{"required_approvals"},
	{"require_status_checks"},
	{"require_pull_request", "required_approvals"},
	{"require_pull_request", "require_status_checks"},
	{"required_approvals", "require_status_checks"},
}

const diffTestConfig = "branch: main\nrules:\n  require_pull_request: true\n  required_approvals: 1\n"

// installAuditStubs points every gh read seam at the generated plan for the
// duration of the test. The stubs stay installed for the rest of the test
// binary run's lifetime of this check via t.Cleanup on the enclosing test.
func installAuditStubs(cleanup func(func()), plans []repoPlan) {
	origProtection, origRules, origList := getBranchProtection, getBranchRules, listRepos
	cleanup(func() {
		getBranchProtection, getBranchRules, listRepos = origProtection, origRules, origList
	})

	byRepo := map[string]repoPlan{}
	for _, p := range plans {
		byRepo[p.Repo] = p
	}
	listRepos = func(owner string) ([]github.Repo, error) {
		repos := make([]github.Repo, len(plans))
		for i, p := range plans {
			repos[i] = github.Repo{Name: p.Repo}
		}
		return repos, nil
	}
	getBranchRules = func(_, _, _ string) (config.Rules, error) {
		return config.NoProtectionRules(), nil
	}
	getBranchProtection = func(_, repo, _ string) (config.Rules, error) {
		p, ok := byRepo[repo]
		if !ok {
			return config.Rules{}, fmt.Errorf("unexpected repo %q", repo)
		}
		return auditActual(p.Kind)
	}
}

func TestDifferentialAuditAgainstOracle(t *testing.T) {
	cleanup := t.Cleanup
	// One shared scratch dir; per-iteration artifacts are unique files in it.
	scratch := t.TempDir()
	cfgPath := filepath.Join(scratch, "rampart.yaml")
	if err := os.WriteFile(cfgPath, []byte(diffTestConfig), 0o644); err != nil {
		t.Fatal(err)
	}
	rapid.Check(t, func(t *rapid.T) {
		plans := genAuditPlans.Draw(t, "plans")

		writingBaseline := rapid.Bool().Draw(t, "writing-baseline")
		hasBaseline := !writingBaseline && rapid.Bool().Draw(t, "has-baseline")
		gate := rapid.SampledFrom(auditGateSets).Draw(t, "fail-on")

		installAuditStubs(cleanup, plans)

		var exclude []string
		for _, p := range plans {
			if p.Kind == planSkipped {
				exclude = append(exclude, p.Repo)
			}
		}

		opts := auditOpts{
			Owner:       "acme",
			ConfigPath:  cfgPath,
			Format:      formatText,
			Concurrency: 1,
			Exclude:     exclude,
		}
		tempName := func(pattern string) string {
			f, err := os.CreateTemp(scratch, pattern)
			if err != nil {
				t.Fatal(err)
			}
			name := f.Name()
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}
			return name
		}
		if writingBaseline {
			opts.WriteBaselinePath = tempName("write-baseline-*.json")
		}
		if hasBaseline {
			b := baselineFile{Version: baselineVersion, Repos: map[string][]string{}}
			for _, p := range plans {
				for _, rule := range failingRules[p.Kind] {
					if p.Baselined[rule] {
						b.Repos[p.Repo] = append(b.Repos[p.Repo], rule)
					}
				}
			}
			for repo := range b.Repos {
				sort.Strings(b.Repos[repo])
			}
			opts.BaselinePath = tempName("baseline-*.json")
			if err := writeBaseline(opts.BaselinePath, b); err != nil {
				t.Fatal(err)
			}
		}
		if gate != nil {
			opts.FailOnRaw = gate
			opts.FailOnSet = true
		}

		// Counts: production classification vs the reference taxonomy.
		results, _ := auditRepos("acme", "", opts.ConfigPath, exclude, 1)
		got := summarizeAudit(results)
		want := oracle.Classify(oracleEvents(plans))
		if got.Compliant != want.Compliant || got.NonCompliant != want.NonCompliant ||
			got.Unreadable != want.Unreadable || got.Skipped != want.Skipped || got.Total != want.Total {
			t.Fatalf("classification mismatch:\n got %+v\nwant %+v\nplans %+v", got, want, plans)
		}

		// Exit code: production decision vs the reference decision table.
		mode := oracle.AuditMode{
			FailOn:          nil,
			HasBaseline:     hasBaseline,
			WritingBaseline: writingBaseline,
		}
		if gate != nil {
			mode.FailOn = map[string]bool{}
			for _, r := range gate {
				mode.FailOn[r] = true
			}
		}
		if code := runAudit(opts); code != mode.ExitCode(oracleEvents(plans)) {
			t.Fatalf("exit code = %d, want %d\nplans %+v\nmode %+v", code, mode.ExitCode(oracleEvents(plans)), plans, mode)
		}
	})
}

func TestDifferentialApplyAgainstOracle(t *testing.T) {
	scratch := t.TempDir()
	cfgPath := filepath.Join(scratch, "rampart.yaml")
	if err := os.WriteFile(cfgPath, []byte(diffTestConfig), 0o644); err != nil {
		t.Fatal(err)
	}
	rapid.Check(t, func(t *rapid.T) {
		plans := genApplyPlans.Draw(t, "plans")
		dryRun := rapid.Bool().Draw(t, "dry-run")

		// Stubs: reads are phase-aware (audit read, then verification
		// re-read), writes are recorded in call order.
		origProtection, origRules, origList := getBranchProtection, getBranchRules, listRepos
		origSetRuleset, origSetProtection := setRuleset, setBranchProtection
		defer func() {
			getBranchProtection, getBranchRules, listRepos = origProtection, origRules, origList
			setRuleset, setBranchProtection = origSetRuleset, origSetProtection
		}()

		byRepo := map[string]repoPlan{}
		for _, p := range plans {
			byRepo[p.Repo] = p
		}
		var exclusions []string
		for _, p := range plans {
			if p.Kind == planSkipped {
				exclusions = append(exclusions, p.Repo)
			}
		}

		listRepos = func(owner string) ([]github.Repo, error) {
			repos := make([]github.Repo, len(plans))
			for i, p := range plans {
				repos[i] = github.Repo{Name: p.Repo}
			}
			return repos, nil
		}
		getBranchRules = func(_, _, _ string) (config.Rules, error) {
			return config.NoProtectionRules(), nil
		}
		reads := map[string]int{}
		compliantActual := config.Rules{RequirePullRequest: true, RequiredApprovals: 1}
		getBranchProtection = func(_, repo, _ string) (config.Rules, error) {
			p, ok := byRepo[repo]
			if !ok {
				return config.Rules{}, fmt.Errorf("unexpected repo %q", repo)
			}
			reads[repo]++
			switch p.Kind {
			case planReadError:
				return config.Rules{}, errors.New("gh: (HTTP 403) read failed")
			case planSkipped:
				return config.Rules{}, nil
			case planCompliant:
				return compliantActual, nil
			default:
				if reads[repo] > 1 { // verification re-read
					switch p.Verify {
					case oracle.VerifyConfirmed:
						return compliantActual, nil
					case oracle.VerifyResidualDrift:
						return auditActual(p.Kind)
					case oracle.VerifyReadError:
						return config.Rules{}, errors.New("gh: (HTTP 403) verify read failed")
					}
				}
				return auditActual(p.Kind)
			}
		}
		var writes []string
		setRuleset = func(owner, repo, branch string, rules config.Rules) error {
			writes = append(writes, repo)
			if byRepo[repo].Write == oracle.WriteFailed {
				return errors.New("gh: (HTTP 422) write failed")
			}
			return nil
		}
		protectionWrites := 0
		setBranchProtection = func(owner, repo, branch string, rules config.Rules) error {
			protectionWrites++
			return nil
		}

		// Flags.
		flags := map[string]string{
			"owner":       "acme",
			"config":      cfgPath,
			"dry-run":     fmt.Sprintf("%t", dryRun),
			"concurrency": "1",
		}
		if len(exclusions) > 0 {
			flags["exclude"] = strings.Join(exclusions, ",")
		}
		type savedFlag struct {
			f     *pflag.Flag
			old   string
			slice []string // set when the flag value is a pflag.SliceValue
		}
		var saved []savedFlag
		for name, value := range flags {
			f := applyCmd.Flags().Lookup(name)
			sv := savedFlag{f: f, old: f.Value.String()}
			if sliceVal, ok := f.Value.(pflag.SliceValue); ok {
				sv.slice = sliceVal.GetSlice()
			}
			saved = append(saved, sv)
			if err := f.Value.Set(value); err != nil {
				t.Fatal(err)
			}
		}
		defer func() {
			for _, s := range saved {
				if s.slice != nil || s.old == "[]" {
					if sliceVal, ok := s.f.Value.(pflag.SliceValue); ok {
						_ = sliceVal.Replace(s.slice)
						continue
					}
				}
				_ = s.f.Value.Set(s.old)
			}
		}()

		// Capture stdout around the run so the counts line is checkable.
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		oldStdout := os.Stdout
		os.Stdout = w
		runErr := applyCmd.RunE(applyCmd, nil)
		os.Stdout = oldStdout
		_ = w.Close()
		output, readErr := io.ReadAll(r)
		_ = r.Close()
		if readErr != nil {
			t.Fatal(readErr)
		}

		// The reference decision.
		events := make([]oracle.ApplyEvent, len(plans))
		for i, p := range plans {
			events[i] = oracle.ApplyEvent{
				Event:  oracleEvents([]repoPlan{p})[0],
				Write:  p.Write,
				Verify: p.Verify,
			}
		}
		decision := oracle.Apply(events, oracle.ApplyMode{DryRun: dryRun})

		exit := 0
		if runErr != nil {
			exit = 1
		}
		if exit != decision.ExitCode {
			t.Fatalf("exit code = %d, want %d\nplans %+v\ndryRun %t\noutput %s", exit, decision.ExitCode, plans, dryRun, output)
		}
		if !reflect.DeepEqual(writes, decision.Writes) {
			t.Fatalf("emitted writes = %v, want %v\nplans %+v", writes, decision.Writes, plans)
		}
		if protectionWrites != 0 {
			t.Fatalf("classic protection written %d time(s) without restrictions in config", protectionWrites)
		}

		out := string(output)
		// With nothing eligible and no read errors, apply early-returns the
		// "All repos are compliant" message and prints no summary line.
		if decision.WouldWrite == 0 && decision.Failed == 0 {
			if !strings.Contains(out, "All repos are compliant. Nothing to apply.") {
				t.Fatalf("expected compliant-fleet early return, got:\n%s", out)
			}
			return
		}
		if dryRun {
			wantLine := fmt.Sprintf("Dry run complete: %d repo(s) would be updated", decision.WouldWrite)
			if !strings.Contains(out, wantLine) {
				t.Fatalf("dry-run output missing %q:\n%s", wantLine, out)
			}
			return
		}
		m := resultsLine.FindStringSubmatch(out)
		if m == nil {
			t.Fatalf("output missing results line:\n%s", out)
		}
		var updated, failed, skipped int
		if _, err := fmt.Sscanf(m[0], "Results: %d updated, %d failed, %d skipped", &updated, &failed, &skipped); err != nil {
			t.Fatal(err)
		}
		if updated != decision.Updated || failed != decision.Failed || skipped != decision.Skipped {
			t.Fatalf("results line reports %d updated, %d failed, %d skipped; want %+v\nplans %+v",
				updated, failed, skipped, decision, plans)
		}
	})
}

var resultsLine = regexp.MustCompile(`Results: \d+ updated, \d+ failed, \d+ skipped`)
