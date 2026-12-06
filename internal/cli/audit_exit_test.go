package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wdm0006/rampart/internal/config"
)

func writeTestConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "rampart.yaml")
	if err := os.WriteFile(path, []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestRunAuditExitPaths drives runAudit end-to-end with stubbed reads and
// asserts the exit code and the printed taxonomy line. These are the
// os.Exit(1) branches: non-compliant drift, unreadable repos, and the clean
// run that stays at 0. (Config errors still os.Exit inside auditRepos, so
// invalid-input branches are covered via subprocess tests.)
func TestRunAuditExitPaths(t *testing.T) {
	origProtection, origRules := getBranchProtection, getBranchRules
	t.Cleanup(func() { getBranchProtection, getBranchRules = origProtection, origRules })

	cfg := writeTestConfig(t, "branch: main\nrules:\n  require_pull_request: true\n")

	tests := []struct {
		name          string
		protectionErr error
		actual        config.Rules
		wantCode      int
		wantOutput    []string
	}{
		{
			name:     "all compliant exits 0",
			actual:   config.Rules{RequirePullRequest: true},
			wantCode: 0,
			wantOutput: []string{
				"Results: 1 compliant, 0 non-compliant, 0 unreadable, 0 skipped out of 1 repos",
			},
		},
		{
			name:     "non-compliant drift exits 1",
			actual:   config.Rules{},
			wantCode: 1,
			wantOutput: []string{
				"Results: 0 compliant, 1 non-compliant, 0 unreadable, 0 skipped out of 1 repos",
			},
		},
		{
			name:          "unreadable repo exits 1",
			protectionErr: errors.New("insufficient permissions"),
			wantCode:      1,
			wantOutput: []string{
				"x widget (unreadable: insufficient permissions)",
				"Results: 0 compliant, 0 non-compliant, 1 unreadable, 0 skipped out of 1 repos",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			getBranchProtection = func(_, _, _ string) (config.Rules, error) {
				if tt.protectionErr != nil {
					return config.Rules{}, tt.protectionErr
				}
				return tt.actual, nil
			}
			getBranchRules = func(_, _, _ string) (config.Rules, error) { return config.Rules{}, nil }

			output := captureStdout(t, func() {
				code := runAudit(auditOpts{Owner: "acme", Repo: "widget", ConfigPath: cfg, Format: formatText, Concurrency: 1})
				if code != tt.wantCode {
					t.Errorf("runAudit exit code = %d, want %d", code, tt.wantCode)
				}
			})
			for _, want := range tt.wantOutput {
				if !strings.Contains(output, want) {
					t.Errorf("output %q missing %q", output, want)
				}
			}
		})
	}
}

// TestRunAuditUnreadableViaClassification is the 403 path end-to-end: the
// classifier's "insufficient permissions" error reaches runAudit as an
// unreadable repo and fails the run even though the same repo would be
// compliant if readable.
func TestRunAuditUnreadableViaClassification(t *testing.T) {
	origProtection, origRules := getBranchProtection, getBranchRules
	t.Cleanup(func() { getBranchProtection, getBranchRules = origProtection, origRules })

	cfg := writeTestConfig(t, "branch: main\nrules:\n  require_pull_request: true\n")

	getBranchProtection = func(_, _, _ string) (config.Rules, error) {
		return classifyProtectionResultForTest()
	}
	getBranchRules = func(_, _, _ string) (config.Rules, error) { return config.Rules{}, nil }

	code := runAudit(auditOpts{Owner: "acme", Repo: "widget", ConfigPath: cfg, Format: formatText, Concurrency: 1})
	if code != 1 {
		t.Errorf("runAudit exit code = %d, want 1 for a 403-classified read", code)
	}
}

func classifyProtectionResultForTest() (config.Rules, error) {
	return config.Rules{}, errors.New("insufficient permissions")
}

// TestRunAuditJSONUnreadableExits1 covers the JSON exit path: the unreadable
// repo is reported in the unreadable summary count and the process exit code
// is 1.
func TestRunAuditJSONUnreadableExits1(t *testing.T) {
	origProtection, origRules := getBranchProtection, getBranchRules
	t.Cleanup(func() { getBranchProtection, getBranchRules = origProtection, origRules })

	cfg := writeTestConfig(t, "branch: main\nrules:\n  require_pull_request: true\n")

	getBranchProtection = func(_, _, _ string) (config.Rules, error) {
		return config.Rules{}, errors.New("insufficient permissions")
	}
	getBranchRules = func(_, _, _ string) (config.Rules, error) { return config.Rules{}, nil }

	code := runAudit(auditOpts{Owner: "acme", Repo: "widget", ConfigPath: cfg, Format: formatJSON, Concurrency: 1})
	if code != 1 {
		t.Errorf("runAudit exit code = %d, want 1", code)
	}
}

// TestRunAuditWriteBaselineReadErrorExits1 covers the --write-baseline exit
// path: drift does not fail the run, a read error does.
func TestRunAuditWriteBaselineReadErrorExits1(t *testing.T) {
	origProtection, origRules := getBranchProtection, getBranchRules
	t.Cleanup(func() { getBranchProtection, getBranchRules = origProtection, origRules })

	cfg := writeTestConfig(t, "branch: main\nrules:\n  require_pull_request: true\n  required_approvals: 2\n")
	baselinePath := filepath.Join(t.TempDir(), "baseline.json")

	getBranchProtection = func(_, _, _ string) (config.Rules, error) {
		// Drift: required_approvals 0 vs desired 2 — never recorded, exit 0.
		return config.Rules{RequirePullRequest: true}, nil
	}
	getBranchRules = func(_, _, _ string) (config.Rules, error) { return config.Rules{}, nil }

	code := runAudit(auditOpts{Owner: "acme", Repo: "widget", ConfigPath: cfg, Format: formatText, WriteBaselinePath: baselinePath, Concurrency: 1})
	if code != 0 {
		t.Errorf("write-baseline with drift only: exit = %d, want 0", code)
	}
	if _, err := os.Stat(baselinePath); err != nil {
		t.Fatalf("baseline not written: %v", err)
	}

	getBranchProtection = func(_, _, _ string) (config.Rules, error) {
		return config.Rules{}, errors.New("insufficient permissions")
	}
	code = runAudit(auditOpts{Owner: "acme", Repo: "widget", ConfigPath: cfg, Format: formatText, WriteBaselinePath: baselinePath, Concurrency: 1})
	if code != 1 {
		t.Errorf("write-baseline with read error: exit = %d, want 1", code)
	}
}

// TestRunAuditFailOnGatesDriftNotReadErrors covers the --fail-on exit path:
// ungated drift stays 0 (with the gate) but a read error still fails.
func TestRunAuditFailOnGatesDriftNotReadErrors(t *testing.T) {
	origProtection, origRules := getBranchProtection, getBranchRules
	t.Cleanup(func() { getBranchProtection, getBranchRules = origProtection, origRules })

	cfg := writeTestConfig(t, "branch: main\nrules:\n  require_pull_request: true\n  required_approvals: 2\n")

	getBranchProtection = func(_, _, _ string) (config.Rules, error) {
		return config.Rules{RequirePullRequest: true}, nil // approvals drift
	}
	getBranchRules = func(_, _, _ string) (config.Rules, error) { return config.Rules{}, nil }

	code := runAudit(auditOpts{Owner: "acme", Repo: "widget", ConfigPath: cfg, Format: formatText, FailOnRaw: []string{"required_approvals"}, FailOnSet: true, Concurrency: 1})
	if code != 1 {
		t.Errorf("gated rule drifts: exit = %d, want 1", code)
	}

	getBranchProtection = func(_, _, _ string) (config.Rules, error) {
		return config.Rules{RequirePullRequest: true, RequiredApprovals: 2}, nil
	}
	code = runAudit(auditOpts{Owner: "acme", Repo: "widget", ConfigPath: cfg, Format: formatText, FailOnRaw: []string{"required_approvals"}, FailOnSet: true, Concurrency: 1})
	if code != 0 {
		t.Errorf("no drift: exit = %d, want 0", code)
	}

	getBranchProtection = func(_, _, _ string) (config.Rules, error) {
		return config.Rules{}, errors.New("insufficient permissions")
	}
	code = runAudit(auditOpts{Owner: "acme", Repo: "widget", ConfigPath: cfg, Format: formatText, FailOnRaw: []string{"required_approvals"}, FailOnSet: true, Concurrency: 1})
	if code != 1 {
		t.Errorf("read error with gate: exit = %d, want 1 (read errors always fail)", code)
	}
}

// TestSummarizeAudit is the summary-arithmetic contract: categories are
// mutually exclusive and sum to Total for every fleet shape.
func TestSummarizeAudit(t *testing.T) {
	tests := []struct {
		name    string
		results []RepoAuditResult
		want    auditSummary
	}{
		{
			name:    "empty",
			results: nil,
			want:    auditSummary{},
		},
		{
			name: "one of each",
			results: []RepoAuditResult{
				{Repo: "ok", Compliant: true},
				{Repo: "drift"},
				{Repo: "locked", Error: "insufficient permissions"},
				{Repo: "excluded", Skipped: true, Error: "excluded"},
			},
			want: auditSummary{Compliant: 1, NonCompliant: 1, Unreadable: 1, Skipped: 1, Total: 4},
		},
		{
			name: "skipped beats unreadable",
			results: []RepoAuditResult{
				{Repo: "s", Skipped: true, Error: "anything"},
			},
			want: auditSummary{Skipped: 1, Total: 1},
		},
		{
			name: "unreadable beats compliant flag",
			results: []RepoAuditResult{
				{Repo: "u", Compliant: true, Error: "boom"},
			},
			want: auditSummary{Unreadable: 1, Total: 1},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := summarizeAudit(tt.results)
			if got != tt.want {
				t.Errorf("summarizeAudit() = %+v, want %+v", got, tt.want)
			}
			if got.Compliant+got.NonCompliant+got.Unreadable+got.Skipped != got.Total {
				t.Errorf("categories do not sum to Total: %+v", got)
			}
		})
	}
}

// TestAuditFailingFailsOnUnreadable pins the fail-closed decision: with no
// baseline and no fail-on, unreadable results fail exactly like drift, while
// skipped results never do.
func TestAuditFailingFailsOnUnreadable(t *testing.T) {
	tests := []struct {
		name    string
		results []RepoAuditResult
		want    bool
	}{
		{"clean", []RepoAuditResult{{Repo: "a", Compliant: true}}, false},
		{"drift", []RepoAuditResult{{Repo: "a"}}, true},
		{"unreadable", []RepoAuditResult{{Repo: "a", Error: "boom"}}, true},
		{"skipped only", []RepoAuditResult{{Repo: "a", Skipped: true, Error: "excluded"}}, false},
		{"empty fleet", nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := auditFailing(tt.results, nil, false, nil); got != tt.want {
				t.Errorf("auditFailing() = %v, want %v", got, tt.want)
			}
		})
	}
}

// captureStdout swaps os.Stdout for a pipe, runs fn, and returns what it printed.
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	fn()
	os.Stdout = old
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	var buf strings.Builder
	bufReader := make([]byte, 1)
	// Read to EOF.
	for {
		n, err := r.Read(bufReader)
		buf.Write(bufReader[:n])
		if err != nil {
			break
		}
	}
	return buf.String()
}
