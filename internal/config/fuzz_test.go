package config

import (
	"os"
	"path"
	"path/filepath"
	"testing"
)

// validBasePolicy is written next to the fuzzed file so inputs that say
// `extends: base.yaml` exercise the inheritance path — and the cycle where
// base extends the fuzzed policy back.
const validBasePolicy = `extends: rampart.yaml
branch: main
rules:
  require_pull_request: true
  required_approvals: 1
  dismiss_stale_reviews: true
  enforce_admins: true
`

// fuzzSeedConfigs mixes realistic policies with adversarial inputs: empty
// and separator-only documents, unknown fields, negative counts, malformed
// globs, extends cycles, YAML merge keys, and control characters.
var fuzzSeedConfigs = []string{
	"",
	"\n\n",
	"---\n",
	"null\n",
	"123\n",
	"rules: {}\n",
	"rules: null\n",
	"rules: [not, a, mapping]\n",
	"unknown_field: true\nrules:\n  require_pull_request: true\n",
	"rules:\n  require_pull_request: true\n  no_such_rule: true\n",
	"not yaml at all: [unclosed\n",
	"\tindented with a tab: 1\n",
	"branch: main\nrules:\n  require_pull_request: true\n  required_approvals: 2\n  dismiss_stale_reviews: true\n  require_status_checks: true\n  strict_status_checks: true\n  required_checks: [ci/build, ci/test]\n  enforce_admins: true\noverrides:\n  - repos: [\"prod-*\", \"*-critical\"]\n    rules:\n      required_approvals: 3\n      required_checks: [ci/e2e]\n",
	"extends: base.yaml\nrules:\n  required_approvals: 2\n",
	"extends: base.yaml\noverrides:\n  - repos: [legacy-*]\n    rules:\n      required_checks: []\n",
	"extends: base.yaml\nbranch: main\n", // extends cycle: base extends the fuzzed policy back
	"extends: ../../etc/passwd\n",
	"extends: https://example.com/policy.yaml\n",
	"extends: [1, 2, 3]\n",
	"rules:\n  required_approvals: -1\n",
	"overrides:\n  - repos: [x]\n    rules:\n      required_approvals: -5\n",
	"overrides:\n  - repos: [\"[bad\", \"**\", \"a\\x00b\"]\n    rules:\n      required_approvals: 1\n",
	"rules: &r\n  require_pull_request: true\noverrides:\n  - repos: [x]\n    rules: *r\n",
	"branch: [nested]\nrules: {require_pull_request: true}\n",
	"branch: 42\nrules: {require_pull_request: true}\n",
	"rules: {require_pull_request: true, required_checks: \"scalar-not-list\"}\n",
	"overrides: not-a-list\n",
	"overrides:\n  - repos: 7\n    rules: {}\n",
}

// FuzzLoad feeds arbitrary bytes through the full config load path: file
// read, YAML parse, unknown-field rejection, override validation, and
// inheritance. The contract is that every input either returns a well-formed
// Config or an error — never a panic, a hang, or a fail-open result.
func FuzzLoad(f *testing.F) {
	for _, s := range fuzzSeedConfigs {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		dir := t.TempDir()
		base := filepath.Join(dir, "base.yaml")
		if err := os.WriteFile(base, []byte(validBasePolicy), 0o600); err != nil {
			t.Fatal(err)
		}
		cfgPath := filepath.Join(dir, "rampart.yaml")
		if err := os.WriteFile(cfgPath, data, 0o600); err != nil {
			t.Fatal(err)
		}

		cfg, err := Load(cfgPath)
		if err != nil {
			return
		}
		// The fail-closed contract: a config that loads must configure
		// protection, and must classify arbitrary repo names without
		// panicking on hostile glob patterns.
		if isZeroRules(cfg.Rules) {
			t.Fatalf("Load accepted a config with no rules: %q", data)
		}
		for _, name := range fuzzRepoNames {
			_ = cfg.RulesForRepo(name)
		}
	})
}

// fuzzRepoNames mixes realistic names with values that stress glob matching:
// slashes, brackets, empty segments, and non-ASCII.
var fuzzRepoNames = []string{
	"prod-api",
	"owner/repo",
	"prod-CRITICAL",
	"a/b/c",
	"", "-]", "[^", "..", "..%2f..", "üñï",
}

// FuzzOverrideGlobs fuzzes repo glob patterns through matching and the
// merge that follows a match. Matching must be a total function (any
// pattern/repo pair yields a bool, never a panic), and applying overrides
// must never panic regardless of pattern syntax.
func FuzzOverrideGlobs(f *testing.F) {
	seeds := []struct{ p1, p2, repo string }{
		{"prod-*", "*-critical", "prod-api"},
		{"prod-*", "*-critical", "prod-CRITICAL"},
		{"owner/*", "owner/repo", "owner/repo"},
		{"[a-z]*/x", "**", "a/x"},
		{"[", "a[!b", "a"},
		{"{x,y}", "a\\", "{x,y}"},
		{"", "", ""},
		{"..", "..%2f..", "../.."},
		{"p*", "ü*\\u00f1", "üñï"},
		{"*/*/*", "x", "a/b/c"},
	}
	for _, s := range seeds {
		f.Add(s.p1, s.p2, s.repo)
	}
	f.Fuzz(func(t *testing.T, p1, p2, repo string) {
		o := Override{Repos: []string{p1, p2}}
		_ = o.matchesRepo(repo)

		// Invalid pattern syntax is a config error, not a silent
		// never-matching pattern: Load must reject it.
		for _, p := range o.Repos {
			if _, err := path.Match(p, ""); err != nil {
				t.Skip()
			}
		}

		approvals := 3
		cfg := Config{
			Branch: "main",
			Rules:  Rules{RequirePullRequest: true, RequiredApprovals: 1, RequiredChecks: []string{}},
			Overrides: []Override{
				{Repos: o.Repos, Rules: OverrideRules{RequiredApprovals: &approvals}},
			},
		}
		_ = cfg.RulesForRepo(repo)
	})
}
