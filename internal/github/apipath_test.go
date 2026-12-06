package github

import (
	"errors"
	"strings"
	"testing"
)

func TestAPIPathEscapesSegments(t *testing.T) {
	tests := []struct {
		name     string
		segments []string
		want     string
	}{
		{
			name:     "plain segments unchanged",
			segments: []string{"repos", "acme", "widget", "branches", "main", "protection"},
			want:     "repos/acme/widget/branches/main/protection",
		},
		{
			name:     "branch containing slash",
			segments: []string{"repos", "acme", "widget", "branches", "release/1.0", "protection"},
			want:     "repos/acme/widget/branches/release%2F1.0/protection",
		},
		{
			name:     "repo containing slash stays one segment",
			segments: []string{"repos", "a/b", "c"},
			want:     "repos/a%2Fb/c",
		},
		{
			name:     "owner with dot",
			segments: []string{"users", "some.user", "repos"},
			want:     "users/some.user/repos",
		},
		{
			name:     "branch with spaces and special characters",
			segments: []string{"repos", "acme", "widget", "branches", "feature one x?v2", "protection"},
			want:     "repos/acme/widget/branches/feature%20one%20x%3Fv2/protection",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := apiPath(tt.segments...); got != tt.want {
				t.Errorf("apiPath(%v) = %q, want %q", tt.segments, got, tt.want)
			}
		})
	}
}

// TestEndpointsEscapePathSegments asserts that every gh api endpoint builder
// escapes owner, repo and branch segments — a branch named release/1.0 must
// stay one path segment instead of mis-routing into a 404, which the read
// classifiers would otherwise treat as "no protection set".
func TestEndpointsEscapePathSegments(t *testing.T) {
	const owner, repo, branch = "acme", "widget", "release/1.0"

	if got := branchProtectionEndpoint(owner, repo, branch); got != "repos/acme/widget/branches/release%2F1.0/protection" {
		t.Errorf("branchProtectionEndpoint = %q", got)
	}
	if got := branchRulesEndpoint(owner, repo, branch); got != "repos/acme/widget/rules/branches/release%2F1.0" {
		t.Errorf("branchRulesEndpoint = %q", got)
	}
	if got := repoEndpoint(owner, "a/b"); got != "repos/acme/a%2Fb" {
		t.Errorf("repoEndpoint = %q", got)
	}
	if got := userReposEndpoint("some/user"); got != "users/some%2Fuser/repos?type=owner&per_page=100" {
		t.Errorf("userReposEndpoint = %q", got)
	}
	if got := orgReposEndpoint("some/user"); got != "orgs/some%2Fuser/repos?per_page=100" {
		t.Errorf("orgReposEndpoint = %q", got)
	}
	if got := userEndpoint("some/user"); got != "users/some%2Fuser" {
		t.Errorf("userEndpoint = %q", got)
	}
	if got := rulesetEndpoint(owner, repo, 7); got != "repos/acme/widget/rulesets/7" {
		t.Errorf("rulesetEndpoint = %q", got)
	}
	if got := rulesetsEndpoint(owner, "a/b"); got != "repos/acme/a%2Fb/rulesets" {
		t.Errorf("rulesetsEndpoint = %q", got)
	}
}

// TestListReposWarnsOnPublicOnlyFallback captures stderr and asserts that a
// GetCurrentUser failure produces a loud warning naming the owner before the
// run continues on the public-only endpoint.
func TestListReposWarnsOnPublicOnlyFallback(t *testing.T) {
	origUser, origOwnerType, origList := getCurrentUserFn, ownerTypeFn, listReposFn
	t.Cleanup(func() {
		getCurrentUserFn, ownerTypeFn, listReposFn = origUser, origOwnerType, origList
	})

	getCurrentUserFn = func() (string, error) { return "", errors.New("gh not authenticated") }
	ownerTypeFn = func(owner string) (string, error) { return "User", nil }

	var endpoints []string
	listReposFn = func(endpoint string) ([]Repo, error) {
		endpoints = append(endpoints, endpoint)
		return []Repo{{Name: "pub"}}, nil
	}

	var warnings strings.Builder
	oldWarn := warnOut
	warnOut = &warnings
	t.Cleanup(func() { warnOut = oldWarn })

	repos, err := ListRepos("octocat")
	if err != nil {
		t.Fatalf("ListRepos() error = %v, want nil (fallback continues)", err)
	}
	if len(repos) != 1 || repos[0].Name != "pub" {
		t.Errorf("repos = %+v", repos)
	}
	if len(endpoints) != 1 || endpoints[0] != "users/octocat/repos?type=owner&per_page=100" {
		t.Errorf("endpoints = %v, want the public-only fallback", endpoints)
	}
	got := warnings.String()
	if !strings.Contains(got, "public-only") || !strings.Contains(got, "octocat") || !strings.Contains(got, "private repositories will be missing") {
		t.Errorf("warning = %q, want a loud public-only fallback warning naming the owner", got)
	}
}

// TestListReposQuietWhenUserResolved asserts no warning is printed on the
// normal path — the warning must signal the degraded fallback, not the run.
func TestListReposQuietWhenUserResolved(t *testing.T) {
	origUser, origOwnerType, origList := getCurrentUserFn, ownerTypeFn, listReposFn
	t.Cleanup(func() {
		getCurrentUserFn, ownerTypeFn, listReposFn = origUser, origOwnerType, origList
	})

	getCurrentUserFn = func() (string, error) { return "octocat", nil }
	ownerTypeFn = func(owner string) (string, error) { return "User", nil }
	listReposFn = func(endpoint string) ([]Repo, error) {
		return []Repo{{Name: "r"}}, nil
	}

	var warnings strings.Builder
	oldWarn := warnOut
	warnOut = &warnings
	t.Cleanup(func() { warnOut = oldWarn })

	if _, err := ListRepos("octocat"); err != nil {
		t.Fatalf("ListRepos() error = %v", err)
	}
	if warnings.Len() != 0 {
		t.Errorf("warnings = %q, want none on the healthy path", warnings.String())
	}
}
