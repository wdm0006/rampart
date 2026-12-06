package cli

import (
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"sync"

	"github.com/spf13/cobra"
	"github.com/wdm0006/rampart/internal/config"
	"github.com/wdm0006/rampart/internal/github"
)

// RepoAuditResult holds the audit result for a single repo
type RepoAuditResult struct {
	Repo        string
	Branch      string
	Compliant   bool
	Diffs       []config.RuleDiff
	ActualRules config.Rules
	Error       string
	Skipped     bool
}

// progressOut receives the "Fetching"/"Auditing" progress lines; audit
// --format json redirects it to stderr so stdout stays valid JSON.
var progressOut io.Writer = os.Stdout

const defaultConcurrency = 4

var (
	getBranchProtection = github.GetBranchProtection
	getBranchRules      = github.GetBranchRules
	// listRepos is a seam so model-based tests can drive generated repo
	// lists without a real gh invocation, mirroring the read stubs above.
	listRepos = github.ListRepos
)

var auditCmd = &cobra.Command{
	Use:   "audit",
	Short: "Check repos against branch protection config",
	Long:  `Audits GitHub repos for a user or organization against the rules defined in rampart.yaml. Exits non-zero if any repos are non-compliant or unreadable.`,
	Run: func(cmd *cobra.Command, args []string) {
		opts := auditOpts{
			Owner:             flagString(cmd, "owner"),
			Repo:              flagString(cmd, "repo"),
			Exclude:           flagStringSlice(cmd, "exclude"),
			ConfigPath:        flagString(cmd, "config"),
			ReportPath:        flagString(cmd, "report"),
			Format:            flagString(cmd, "format"),
			Concurrency:       flagInt(cmd, "concurrency"),
			BaselinePath:      flagString(cmd, "baseline"),
			WriteBaselinePath: flagString(cmd, "write-baseline"),
			CompareToPath:     flagString(cmd, "compare-to"),
			FailOnRaw:         flagStringSlice(cmd, "fail-on"),
			FailOnSet:         cmd.Flags().Changed("fail-on"),
		}
		os.Exit(runAudit(opts))
	},
}

func flagString(cmd *cobra.Command, name string) string {
	v, _ := cmd.Flags().GetString(name)
	return v
}

func flagStringSlice(cmd *cobra.Command, name string) []string {
	v, _ := cmd.Flags().GetStringSlice(name)
	return v
}

func flagInt(cmd *cobra.Command, name string) int {
	v, _ := cmd.Flags().GetInt(name)
	return v
}

// auditOpts is the flag surface of the audit command, separated from cobra
// flag parsing so the exit paths return a code instead of calling os.Exit
// and can be exercised in-process by tests.
type auditOpts struct {
	Owner             string
	Repo              string
	Exclude           []string
	ConfigPath        string
	ReportPath        string
	Format            string
	Concurrency       int
	BaselinePath      string
	WriteBaselinePath string
	CompareToPath     string
	FailOnRaw         []string
	// FailOnSet mirrors cobra's Changed("fail-on") so an unset flag stays
	// unset even when pflag hands back an empty slice.
	FailOnSet bool
}

// runAudit runs one audit and returns the process exit code: non-zero when
// inputs are invalid or any repo is non-compliant or unreadable.
func runAudit(opts auditOpts) int {
	failOn, err := parseFailOn(opts.FailOnRaw, opts.FailOnSet)
	if err != nil {
		return auditError(err.Error())
	}

	if err := validateConcurrency(opts.Concurrency); err != nil {
		return auditError(err.Error())
	}
	if err := validateFormat(opts.Format); err != nil {
		return auditError(err.Error())
	}
	if opts.BaselinePath != "" && opts.WriteBaselinePath != "" {
		return auditError("--baseline and --write-baseline cannot be used together")
	}
	var base baselineFile
	if opts.BaselinePath != "" {
		if base, err = loadBaseline(opts.BaselinePath); err != nil {
			return auditError(err.Error())
		}
	}
	var prevRun jsonAudit
	if opts.CompareToPath != "" {
		if prevRun, err = loadPreviousRun(opts.CompareToPath); err != nil {
			return auditError(err.Error())
		}
	}
	if opts.Format == formatJSON {
		progressOut = os.Stderr
	}

	owner := opts.Owner
	if owner == "" {
		// Default to current user
		user, err := github.GetCurrentUser()
		if err != nil {
			return auditError(err.Error())
		}
		owner = user
	}

	results, cfg := auditRepos(owner, opts.Repo, opts.ConfigPath, opts.Exclude, opts.Concurrency)
	var ev *baselineEval
	if opts.BaselinePath != "" {
		e := evaluateBaseline(results, base)
		ev = &e
	}
	var cmp *compareEval
	if opts.CompareToPath != "" {
		c := evaluateCompare(results, prevRun)
		cmp = &c
	}
	appendStepSummary(owner, results, ev, cmp, os.Stderr)
	if opts.WriteBaselinePath != "" {
		if err := writeBaseline(opts.WriteBaselinePath, buildBaseline(results)); err != nil {
			return auditError(err.Error())
		}
		fmt.Fprintf(os.Stderr, "Baseline written to %s\n", opts.WriteBaselinePath)
	}
	// With --write-baseline only read errors fail: they are never recorded.
	failing := auditFailing(results, ev, opts.WriteBaselinePath != "", failOn)

	if opts.Format == formatJSON {
		if err := writeAuditJSON(os.Stdout, buildAuditJSON(owner, opts.ConfigPath, cfg.Branch, results, ev, cmp)); err != nil {
			return auditError(err.Error())
		}
		if opts.ReportPath != "" {
			data := newReportData(owner, opts.ConfigPath, cfg.Branch, results)
			if err := generateReport(opts.ReportPath, data); err != nil {
				return auditError(err.Error())
			}
			fmt.Fprintf(os.Stderr, "Report written to %s\n", opts.ReportPath)
		}
		if failing {
			return 1
		}
		return 0
	}

	printAuditText(results, ev, cmp)

	if opts.ReportPath != "" {
		data := newReportData(owner, opts.ConfigPath, cfg.Branch, results)
		if err := generateReport(opts.ReportPath, data); err != nil {
			return auditError(err.Error())
		}
		fmt.Printf("\nReport written to %s\n", opts.ReportPath)
	}

	if failing {
		return 1
	}
	return 0
}

// auditError reports a fatal audit problem on stderr and yields exit code 1.
func auditError(msg string) int {
	fmt.Fprintln(os.Stderr, "Error:", msg)
	return 1
}

// printAuditText prints the per-repo results and summary in text format.
func printAuditText(results []RepoAuditResult, ev *baselineEval, cmp *compareEval) {
	for _, r := range results {
		if r.Skipped {
			fmt.Printf("  - %s (skipped: %s)\n", r.Repo, r.Error)
			continue
		}
		if r.Error != "" {
			fmt.Printf("  x %s (unreadable: %s)\n", r.Repo, r.Error)
			continue
		}
		if r.Compliant {
			fmt.Printf("  ✓ %s\n", r.Repo)
		} else {
			fmt.Printf("  ✗ %s\n", r.Repo)
			for _, d := range r.Diffs {
				if !d.Pass {
					tag := ""
					if ev.isBaselined(r.Repo, d.Rule) {
						tag = " (baselined)"
					}
					fmt.Printf("      %s: want %s, got %s%s\n", d.Rule, d.Want, d.Got, tag)
				}
			}
		}
	}

	fmt.Println()
	counts := summarizeAudit(results)
	fmt.Printf("Results: %d compliant, %d non-compliant, %d unreadable, %d skipped out of %d repos\n",
		counts.Compliant, counts.NonCompliant, counts.Unreadable, counts.Skipped, counts.Total)
	if ev != nil {
		printBaselineText(os.Stdout, *ev)
	}
	if cmp != nil {
		printCompareText(os.Stdout, *cmp, results)
	}
}

func init() {
	auditCmd.Flags().String("owner", "", "GitHub user or org to audit (defaults to authenticated user)")
	auditCmd.Flags().String("repo", "", "Audit a single repo instead of all repos")
	auditCmd.Flags().StringSlice("exclude", nil, "Repos to exclude (repeatable)")
	auditCmd.Flags().String("config", "rampart.yaml", "Path to config file")
	auditCmd.Flags().String("format", formatText, "Output format: text or json (json goes to stdout)")
	auditCmd.Flags().Int("concurrency", defaultConcurrency, "Number of repos to read in parallel (1 = serial)")
	auditCmd.Flags().String("baseline", "", "Only fail on drift not recorded in this baseline file (read errors always fail)")
	auditCmd.Flags().String("write-baseline", "", "Record current failing rules to this file; exits 1 only on read errors")
	auditCmd.Flags().String("compare-to", "", "Report rules newly failing/fixed versus a previous --format json output (exit code unchanged)")
	auditCmd.Flags().StringSlice("fail-on", nil, "Only these rules affect the exit status (repeatable/comma-separated); other drift is still reported, read errors always fail")
	auditCmd.Flags().String("report", "", "Write an HTML report to the given file path")
}

// auditRepos is the shared audit engine used by both audit and apply commands
func auditRepos(owner, repo, configPath string, exclude []string, concurrency int) ([]RepoAuditResult, config.Config) {
	cfg, err := config.Load(configPath)
	if err != nil {
		exitWithError(err.Error())
	}

	var repos []github.Repo
	if repo != "" {
		if cfg.Branch == "default" {
			r, err := github.GetRepo(owner, repo)
			if err != nil {
				exitWithError(err.Error())
			}
			repos = []github.Repo{r}
		} else {
			repos = []github.Repo{{Name: repo}}
		}
	} else {
		_, _ = fmt.Fprintf(progressOut, "Fetching repos for %s...\n", owner)
		repos, err = listRepos(owner)
		if err != nil {
			exitWithError(err.Error())
		}
	}

	excludeSet := make(map[string]bool)
	for _, e := range exclude {
		excludeSet[e] = true
	}

	_, _ = fmt.Fprintf(progressOut, "Auditing %d repos against %s (branch: %s)\n\n", len(repos), configPath, cfg.Branch)

	return auditAll(owner, repos, cfg, excludeSet, concurrency), cfg
}

// auditAll audits repos with at most concurrency reads in flight. Results are
// placed by input index so output order matches the repo list for any value.
func auditAll(owner string, repos []github.Repo, cfg config.Config, excludeSet map[string]bool, concurrency int) []RepoAuditResult {
	results := make([]RepoAuditResult, len(repos))
	if concurrency < 1 {
		concurrency = 1
	}
	if concurrency > len(repos) {
		concurrency = len(repos)
	}
	jobs := make(chan int)
	var wg sync.WaitGroup
	for w := 0; w < concurrency; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				results[i] = auditOne(owner, repos[i], cfg, excludeSet)
			}
		}()
	}
	for i := range repos {
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	return results
}

// auditOne reads and compares a single repo. Read failures surface as
// unreadable results (Error != "" without Skipped) and fail the run; only
// explicitly excluded repos are skipped.
func auditOne(owner string, r github.Repo, cfg config.Config, excludeSet map[string]bool) RepoAuditResult {
	if excludeSet[r.Name] {
		return RepoAuditResult{Repo: r.Name, Skipped: true, Error: "excluded"}
	}

	branch := cfg.Branch
	if branch == "default" {
		branch = r.DefaultBranch
	}

	// Get classic branch protection rules
	classicRules, err := getBranchProtection(owner, r.Name, branch)
	if err != nil {
		return RepoAuditResult{Repo: r.Name, Error: err.Error()}
	}

	// Get ruleset-based rules
	rulesetRules, err := getBranchRules(owner, r.Name, branch)
	if err != nil {
		return RepoAuditResult{Repo: r.Name, Branch: branch, Error: err.Error()}
	}

	// Merge: the effective protection is the most restrictive
	// combination of classic protection and rulesets
	actual := config.MergeProtective(classicRules, rulesetRules)

	effectiveRules := cfg.RulesForRepo(r.Name)
	diffs := config.Compare(effectiveRules, actual, cfg.AllowStricterRules)
	compliant := true
	for _, d := range diffs {
		if !d.Pass {
			compliant = false
			break
		}
	}

	return RepoAuditResult{
		Repo:        r.Name,
		Branch:      branch,
		Compliant:   compliant,
		Diffs:       diffs,
		ActualRules: actual,
	}
}

// validateConcurrency rejects values below 1.
func validateConcurrency(n int) error {
	if n < 1 {
		return fmt.Errorf("invalid --concurrency %d (must be >= 1)", n)
	}
	return nil
}

// parseFailOn validates --fail-on names against the known rules. It returns
// nil (no scoping) when the flag was not set; a set flag with no names or an
// unknown name is an error so the gate can never silently cover nothing.
func parseFailOn(names []string, set bool) (map[string]bool, error) {
	if !set {
		return nil, nil
	}
	valid := map[string]bool{}
	for _, n := range config.RuleNames {
		valid[n] = true
	}
	out := map[string]bool{}
	var unknown []string
	for _, n := range names {
		n = strings.TrimSpace(n)
		if n == "" {
			continue
		}
		if !valid[n] {
			unknown = append(unknown, n)
			continue
		}
		out[n] = true
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		return nil, fmt.Errorf("unknown --fail-on rule(s): %s (valid: %s)", strings.Join(unknown, ", "), strings.Join(config.RuleNames, ", "))
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("--fail-on requires at least one rule (valid: %s)", strings.Join(config.RuleNames, ", "))
	}
	return out, nil
}

// auditFailing decides the audit exit status. With a baseline only new
// failures and read errors fail; when writing a baseline only read errors do,
// since they are never recorded. A non-nil failOn restricts which rules count
// as failures; read errors always fail.
func auditFailing(results []RepoAuditResult, ev *baselineEval, writingBaseline bool, failOn map[string]bool) bool {
	if writingBaseline {
		return readErrorCount(results) > 0
	}
	if failOn == nil {
		if ev != nil {
			return ev.NewFailures > 0
		}
		counts := summarizeAudit(results)
		return counts.NonCompliant > 0 || counts.Unreadable > 0
	}
	for _, r := range results {
		if r.Skipped {
			continue
		}
		if r.Error != "" {
			return true
		}
		for _, d := range r.Diffs {
			if !d.Pass && failOn[d.Rule] && !ev.isBaselined(r.Repo, d.Rule) {
				return true
			}
		}
	}
	return false
}

// summarizeAudit classifies every result into the four-category taxonomy
// shared by the text, JSON, step-summary and HTML report outputs. A result is
// either explicitly skipped, unreadable (read error), non-compliant, or
// compliant; the categories are mutually exclusive and always sum to Total.
func summarizeAudit(results []RepoAuditResult) auditSummary {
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

type auditSummary struct {
	Compliant    int
	NonCompliant int
	Unreadable   int
	Skipped      int
	Total        int
}
