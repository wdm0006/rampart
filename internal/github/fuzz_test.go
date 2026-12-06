package github

import (
	"net/url"
	"strings"
	"testing"
)

// FuzzAPIPath checks the escaping contract on arbitrary owner/repo/branch
// values: every segment must round-trip exactly (the path must decode back
// to the inputs), so a branch named release/1.0 or a repo containing
// metacharacters can never mis-route a gh api call. Named endpoint builders
// must accept any input without panicking.
func FuzzAPIPath(f *testing.F) {
	seeds := []struct{ owner, repo, branch string }{
		{"octocat", "hello-world", "main"},
		{"wdm0006", "rampart", "release/1.0"},    // slash in a branch name
		{"some-owner", "a/b", "feature/x"},       // slash in a repo name
		{"", "", ""},                             // empty segments
		{"..", "..", ".."},                       // traversal-shaped values
		{"%2e%2e", "a%2Fb", "%zz"},               // pre-escaped and invalid escapes
		{"a b", "c d", "feature branch"},         // spaces
		{"a+b", "a$b", "a:b"},                    // segment-legal metacharacters
		{"üñî", "репо", "бранч"},                 // non-ASCII
		{"\x00", "\xff\xfe", "\x01\x02"},         // control bytes / invalid UTF-8
		{"repo?query=1", "br#anch", "br?anch#x"}, // URL structure characters
		{";o=1", "a,b", "v@1.0"},                 // reserved characters left unescaped
		{"x\x00y", "z\x7f", "\xc3\x28"},          // mixed invalid UTF-8
	}
	for _, s := range seeds {
		f.Add(s.owner, s.repo, s.branch)
	}
	f.Fuzz(func(t *testing.T, owner, repo, branch string) {
		inputs := []string{"repos", owner, repo, "branches", branch, "protection"}
		out := apiPath("repos", owner, repo, "branches", branch, "protection")

		parts := strings.Split(out, "/")
		if len(parts) != len(inputs) {
			t.Fatalf("apiPath(%q) split into %d segments, want %d: %q",
				inputs, len(parts), len(inputs), out)
		}
		for i, in := range inputs {
			got, err := url.PathUnescape(parts[i])
			if err != nil {
				t.Fatalf("segment %d of %q is not a valid escape sequence: %v", i, out, err)
			}
			if got != in {
				t.Fatalf("segment %d of %q round-tripped to %q, want %q", i, out, got, in)
			}
		}

		// Named builders compose the same escaping; none may panic.
		_ = repoEndpoint(owner, repo)
		_ = branchProtectionEndpoint(owner, repo, branch)
		_ = branchRulesEndpoint(owner, repo, branch)
		_ = rulesetsEndpoint(owner, repo)
		_ = rulesetEndpoint(owner, repo, 42)
		_ = userReposEndpoint(owner)
		_ = orgReposEndpoint(owner)
		_ = userEndpoint(owner)
	})
}
