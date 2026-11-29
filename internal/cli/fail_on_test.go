package cli

import (
	"strings"
	"testing"

	"github.com/wdm0006/rampart/internal/config"
)

func TestAuditFailingFailOn(t *testing.T) {
	failing := func(repo string, rules ...string) RepoAuditResult {
		r := RepoAuditResult{Repo: repo}
		for _, rule := range rules {
			r.Diffs = append(r.Diffs, config.RuleDiff{Rule: rule, Pass: false})
		}
		return r
	}
	passing := RepoAuditResult{Repo: "ok", Compliant: true, Diffs: []config.RuleDiff{{Rule: "required_approvals", Pass: true}}}
	gate := map[string]bool{"required_approvals": true, "allow_force_pushes": true}
	base := baselineFile{Version: 1, Repos: map[string][]string{"a": {"required_approvals"}, "b": {"enforce_admins"}}}

	tests := []struct {
		name     string
		results  []RepoAuditResult
		failOn   map[string]bool
		baseline bool
		writing  bool
		want     bool
	}{
		{"only other rules drift", []RepoAuditResult{failing("a", "enforce_admins")}, gate, false, false, false},
		{"gated rule drifts", []RepoAuditResult{failing("a", "enforce_admins", "required_approvals")}, gate, false, false, true},
		{"gated rule compliant", []RepoAuditResult{passing}, gate, false, false, false},
		{"read error always fails", []RepoAuditResult{{Repo: "e", Error: "boom"}}, gate, false, false, true},
		{"skipped ignored", []RepoAuditResult{{Repo: "s", Skipped: true, Error: "x"}}, gate, false, false, false},
		{"nil failOn keeps default", []RepoAuditResult{failing("a", "enforce_admins")}, nil, false, false, true},
		{"baseline: gated but baselined", []RepoAuditResult{failing("a", "required_approvals")}, gate, true, false, false},
		{"baseline: gated and new", []RepoAuditResult{failing("a", "allow_force_pushes")}, gate, true, false, true},
		{"baseline: new but ungated", []RepoAuditResult{failing("b", "enforce_admins", "restrictions")}, gate, true, false, false},
		{"baseline: read error fails", []RepoAuditResult{{Repo: "a", Error: "boom"}}, gate, true, false, true},
		{"writing: drift passes", []RepoAuditResult{failing("a", "required_approvals")}, gate, false, true, false},
		{"writing: read error fails", []RepoAuditResult{{Repo: "e", Error: "boom"}}, gate, false, true, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var ev *baselineEval
			if tt.baseline {
				e := evaluateBaseline(tt.results, base)
				ev = &e
			}
			if got := auditFailing(tt.results, ev, tt.writing, tt.failOn); got != tt.want {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestParseFailOn(t *testing.T) {
	got, err := parseFailOn([]string{"required_approvals", " allow_force_pushes", ""}, true)
	if err != nil || len(got) != 2 || !got["required_approvals"] || !got["allow_force_pushes"] {
		t.Fatalf("got %v, %v", got, err)
	}
	if got, err := parseFailOn(nil, false); got != nil || err != nil {
		t.Errorf("unset: got %v, %v", got, err)
	}
	_, err = parseFailOn([]string{"required_approvals", "bogus", "alpha"}, true)
	if err == nil || !strings.Contains(err.Error(), "alpha, bogus") || !strings.Contains(err.Error(), "enforce_admins") {
		t.Errorf("unknown: err = %v", err)
	}
	if _, err = parseFailOn([]string{""}, true); err == nil {
		t.Error("empty selection must error")
	}
}

func TestRuleNamesCoverCompare(t *testing.T) {
	r := config.Rules{RequirePullRequest: true, RequireStatusChecks: true, RequiredChecks: []string{"ci"}, Restrictions: &config.Restrictions{}}
	valid := map[string]bool{}
	for _, n := range config.RuleNames {
		valid[n] = true
	}
	seen := map[string]bool{}
	for _, d := range config.Compare(r, config.Rules{}, false) {
		if !valid[d.Rule] {
			t.Errorf("Compare emitted %q missing from RuleNames", d.Rule)
		}
		seen[d.Rule] = true
	}
	if len(seen) != len(config.RuleNames) {
		t.Errorf("Compare emitted %d rules, RuleNames has %d", len(seen), len(config.RuleNames))
	}
}
