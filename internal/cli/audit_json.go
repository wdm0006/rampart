package cli

import (
	"encoding/json"
	"fmt"
	"io"
)

const (
	formatText = "text"
	formatJSON = "json"
)

func validateFormat(format string) error {
	if format != formatText && format != formatJSON {
		return fmt.Errorf("invalid --format %q (must be %q or %q)", format, formatText, formatJSON)
	}
	return nil
}

type jsonDiff struct {
	Rule string `json:"rule"`
	Pass bool   `json:"pass"`
	Want string `json:"want"`
	Got  string `json:"got"`
	// Baselined is true for a failing rule grandfathered by --baseline.
	Baselined bool `json:"baselined"`
}

type jsonRepo struct {
	Repo   string     `json:"repo"`
	Branch string     `json:"branch"`
	Status string     `json:"status"`
	Error  string     `json:"error"`
	Diffs  []jsonDiff `json:"diffs"`
	// NewlyFailing and NewlyFixed are set by --compare-to.
	NewlyFailing []string `json:"newly_failing,omitempty"`
	NewlyFixed   []string `json:"newly_fixed,omitempty"`
}

type jsonSummary struct {
	Compliant    int `json:"compliant"`
	NonCompliant int `json:"non_compliant"`
	Unreadable   int `json:"unreadable"`
	Skipped      int `json:"skipped"`
	Total        int `json:"total"`
}

type jsonAudit struct {
	Owner   string      `json:"owner"`
	Config  string      `json:"config"`
	Branch  string      `json:"branch"`
	Summary jsonSummary `json:"summary"`
	Repos   []jsonRepo  `json:"repos"`
	// BaselineFixed lists baseline entries that now pass (--baseline only).
	BaselineFixed []string `json:"baseline_fixed,omitempty"`
	// Compare is the fleet-level change set (--compare-to only).
	Compare *jsonCompare `json:"compare,omitempty"`
}

// repoStatus maps a result into the shared taxonomy: explicitly skipped,
// unreadable (read error), compliant, or non_compliant. "error" was the
// pre-unreadable name of the unreadable category and is still accepted when
// reading previous runs.
func repoStatus(r RepoAuditResult) string {
	switch {
	case r.Skipped:
		return "skipped"
	case r.Error != "":
		return "unreadable"
	case r.Compliant:
		return "compliant"
	default:
		return "non_compliant"
	}
}

func buildAuditJSON(owner, configPath, branch string, results []RepoAuditResult, ev *baselineEval, cmp *compareEval) jsonAudit {
	counts := summarizeAudit(results)
	out := jsonAudit{
		Owner:  owner,
		Config: configPath,
		Branch: branch,
		Summary: jsonSummary{
			Compliant:    counts.Compliant,
			NonCompliant: counts.NonCompliant,
			Unreadable:   counts.Unreadable,
			Skipped:      counts.Skipped,
			Total:        counts.Total,
		},
		Repos: make([]jsonRepo, 0, len(results)),
	}
	for _, r := range results {
		repo := jsonRepo{
			Repo:   r.Repo,
			Branch: r.Branch,
			Status: repoStatus(r),
			Error:  r.Error,
			Diffs:  make([]jsonDiff, 0, len(r.Diffs)),
		}
		for _, d := range r.Diffs {
			repo.Diffs = append(repo.Diffs, jsonDiff{Rule: d.Rule, Pass: d.Pass, Want: d.Want, Got: d.Got, Baselined: !d.Pass && ev.isBaselined(r.Repo, d.Rule)})
		}
		if cmp != nil {
			ch := cmp.Changes[r.Repo]
			repo.NewlyFailing = ch.NewlyFailing
			repo.NewlyFixed = ch.NewlyFixed
		}
		out.Repos = append(out.Repos, repo)
	}
	if ev != nil {
		out.BaselineFixed = append(out.BaselineFixed, ev.Fixed...)
	}
	if cmp != nil {
		out.Compare = &jsonCompare{NewRepos: append([]string{}, cmp.NewRepos...), RemovedRepos: append([]string{}, cmp.RemovedRepos...)}
	}
	return out
}

func writeAuditJSON(w io.Writer, a jsonAudit) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(a)
}
