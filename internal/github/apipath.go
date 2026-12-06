package github

import (
	"net/url"
	"strconv"
	"strings"
)

// apiPath joins path segments into a gh api endpoint path, escaping every
// segment with url.PathEscape so a value containing "/" (a branch named
// release/1.0, a repo named a/b) stays a single path segment instead of
// mis-routing the request — an unescaped slash makes GitHub 404, which the
// read classifiers then misread as "no protection set".
func apiPath(segments ...string) string {
	escaped := make([]string, len(segments))
	for i, s := range segments {
		escaped[i] = url.PathEscape(s)
	}
	return strings.Join(escaped, "/")
}

// Named endpoint builders: every gh api path in the package is composed
// through one of these, so escaping is applied in exactly one place.

func userReposEndpoint(owner string) string {
	return apiPath("users", owner, "repos") + "?type=owner&per_page=100"
}

func orgReposEndpoint(owner string) string {
	return apiPath("orgs", owner, "repos") + "?per_page=100"
}

func userEndpoint(owner string) string {
	return apiPath("users", owner)
}

func repoEndpoint(owner, name string) string {
	return apiPath("repos", owner, name)
}

func branchProtectionEndpoint(owner, repo, branch string) string {
	return apiPath("repos", owner, repo, "branches", branch, "protection")
}

func branchRulesEndpoint(owner, repo, branch string) string {
	return apiPath("repos", owner, repo, "rules", "branches", branch)
}

func rulesetEndpoint(owner, repo string, rulesetID int) string {
	return apiPath("repos", owner, repo, "rulesets", strconv.Itoa(rulesetID))
}

func rulesetsEndpoint(owner, repo string) string {
	return apiPath("repos", owner, repo, "rulesets")
}
