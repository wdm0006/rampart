package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wdm0006/rampart/internal/config"
)

func TestNewReportDataCounts(t *testing.T) {
	tests := []struct {
		name             string
		results          []RepoAuditResult
		wantTotal        int
		wantCompliant    int
		wantNonCompliant int
		wantUnreadable   int
		wantSkipped      int
	}{
		{
			name:      "empty",
			results:   nil,
			wantTotal: 0,
		},
		{
			name: "mixed classifications",
			results: []RepoAuditResult{
				{Repo: "compliant-a", Compliant: true},
				{Repo: "compliant-b", Compliant: true},
				{Repo: "noncompliant", Compliant: false},
				{Repo: "unreadable", Error: "boom"},
				{Repo: "skipped", Skipped: true, Error: "excluded"},
			},
			wantTotal:        5,
			wantCompliant:    2,
			wantNonCompliant: 1,
			wantUnreadable:   1,
			wantSkipped:      1,
		},
		{
			name: "unreadable but compliant flag true still unreadable",
			results: []RepoAuditResult{
				{Repo: "unreadable-compliant", Compliant: true, Error: "boom"},
			},
			wantTotal:      1,
			wantUnreadable: 1,
		},
		{
			name: "skipped takes precedence over error",
			results: []RepoAuditResult{
				{Repo: "skipped", Skipped: true, Error: "insufficient permissions"},
			},
			wantTotal:   1,
			wantSkipped: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := newReportData("owner", "rampart.yaml", "main", tt.results)

			if data.Total != tt.wantTotal {
				t.Errorf("Total = %d, want %d", data.Total, tt.wantTotal)
			}
			if data.Compliant != tt.wantCompliant {
				t.Errorf("Compliant = %d, want %d", data.Compliant, tt.wantCompliant)
			}
			if data.NonCompliant != tt.wantNonCompliant {
				t.Errorf("NonCompliant = %d, want %d", data.NonCompliant, tt.wantNonCompliant)
			}
			if data.Unreadable != tt.wantUnreadable {
				t.Errorf("Unreadable = %d, want %d", data.Unreadable, tt.wantUnreadable)
			}
			if data.Skipped != tt.wantSkipped {
				t.Errorf("Skipped = %d, want %d", data.Skipped, tt.wantSkipped)
			}
			if got := data.Compliant + data.NonCompliant + data.Unreadable + data.Skipped; got != data.Total {
				t.Errorf("Compliant+NonCompliant+Unreadable+Skipped = %d, want Total %d", got, data.Total)
			}
		})
	}
}

// TestNewReportDataMatchesAuditSummary asserts that the report summary counts
// agree with the shared audit taxonomy (summarizeAudit): an errored,
// non-skipped repo is unreadable, and only genuinely compliant repos count as
// compliant.
func TestNewReportDataMatchesAuditSummary(t *testing.T) {
	results := []RepoAuditResult{
		{Repo: "ok-1", Compliant: true},
		{Repo: "ok-2", Compliant: true},
		{Repo: "drift", Compliant: false},
		{Repo: "unreadable", Error: "boom"},
		{Repo: "excluded", Skipped: true, Error: "excluded"},
		{Repo: "no-perms-403", Error: "insufficient permissions"},
	}

	data := newReportData("owner", "rampart.yaml", "main", results)
	counts := summarizeAudit(results)

	if data.Total != counts.Total {
		t.Errorf("Total = %d, want %d", data.Total, counts.Total)
	}
	if data.NonCompliant != counts.NonCompliant {
		t.Errorf("NonCompliant = %d, want %d", data.NonCompliant, counts.NonCompliant)
	}
	if data.Unreadable != counts.Unreadable {
		t.Errorf("Unreadable = %d, want %d", data.Unreadable, counts.Unreadable)
	}
	if data.Skipped != counts.Skipped {
		t.Errorf("Skipped = %d, want %d", data.Skipped, counts.Skipped)
	}
	if data.Compliant != counts.Compliant {
		t.Errorf("Compliant = %d, want %d", data.Compliant, counts.Compliant)
	}
}

func TestGenerateReport(t *testing.T) {
	results := []RepoAuditResult{
		{Repo: "passing-repo", Branch: "main", Compliant: true},
		{
			Repo:      "failing-repo",
			Branch:    "main",
			Compliant: false,
			Diffs: []config.RuleDiff{
				{Rule: "required_approvals", Pass: false, Want: "2", Got: "1"},
			},
		},
		{Repo: "skipped-repo", Skipped: true, Error: "excluded"},
	}
	data := newReportData("acme", "rampart.yaml", "main", results)

	path := filepath.Join(t.TempDir(), "report.html")
	if err := generateReport(path, data); err != nil {
		t.Fatalf("generateReport returned error: %v", err)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading report file: %v", err)
	}
	out := string(raw)

	wantContains := []string{
		"passing-repo",
		"failing-repo",
		"skipped-repo",
		"badge pass\">PASS",
		"badge fail\">FAIL",
		"badge skip\">SKIPPED",
		"required_approvals",
		// The failing rule's Want and Got should render in the diff table.
		"<td>2</td>",
		"<td>1</td>",
	}
	for _, want := range wantContains {
		if !strings.Contains(out, want) {
			t.Errorf("report output missing %q", want)
		}
	}
}
