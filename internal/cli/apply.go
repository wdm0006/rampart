package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/wdm0006/rampart/internal/config"
	"github.com/wdm0006/rampart/internal/github"
)

// setRuleset and setBranchProtection are seams so model-based tests can
// record emitted writes and script write outcomes without a real gh
// invocation, mirroring the read stubs in audit.go.
var (
	setRuleset          = github.SetRuleset
	setBranchProtection = github.SetBranchProtection
)

var applyCmd = &cobra.Command{
	Use:   "apply",
	Short: "Apply branch protection rules to non-compliant repos",
	Long:  `Applies the branch protection rules defined in rampart.yaml to any repos that don't match the desired configuration.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		owner, _ := cmd.Flags().GetString("owner")
		repo, _ := cmd.Flags().GetString("repo")
		exclude, _ := cmd.Flags().GetStringSlice("exclude")
		configPath, _ := cmd.Flags().GetString("config")
		dryRun, _ := cmd.Flags().GetBool("dry-run")
		concurrency, _ := cmd.Flags().GetInt("concurrency")

		if err := validateConcurrency(concurrency); err != nil {
			exitWithError(err.Error())
		}

		if owner == "" {
			user, err := github.GetCurrentUser()
			if err != nil {
				exitWithError(err.Error())
			}
			owner = user
		}

		results, cfg := auditRepos(owner, repo, configPath, exclude, concurrency)

		// Find non-compliant repos and resolve their effective rules
		type repoUpdate struct {
			RepoAuditResult
			EffectiveRules config.Rules
		}
		var toUpdate []repoUpdate
		classified := classifyApplyResults(results)
		for _, r := range classified.Eligible {
			toUpdate = append(toUpdate, repoUpdate{
				RepoAuditResult: r,
				EffectiveRules:  cfg.RulesForRepo(r.Repo),
			})
		}

		readErrors := len(classified.ReadErrors)
		if len(toUpdate) == 0 && readErrors == 0 {
			fmt.Println("\nAll repos are compliant. Nothing to apply.")
			return nil
		}

		if readErrors > 0 {
			fmt.Printf("\n%d repo(s) could not be read and will not be updated:\n", readErrors)
			for _, r := range classified.ReadErrors {
				fmt.Printf("  %s: read failed: %s\n", r.Repo, r.Error)
			}
		}

		if len(toUpdate) > 0 {
			fmt.Printf("\n%d repo(s) to update:\n\n", len(toUpdate))
		}

		updated := 0
		failed := readErrors
		for _, r := range toUpdate {
			unenforceable := config.UnenforceableRules(r.EffectiveRules, r.ActualRules)
			if dryRun {
				fmt.Printf("  [dry-run] %s would be updated:\n", r.Repo)
				for _, d := range r.Diffs {
					if !d.Pass {
						fmt.Printf("      %s: %s → %s\n", d.Rule, d.Got, d.Want)
					}
				}
			} else {
				fmt.Printf("  Updating %s (via ruleset)...", r.Repo)
				err := setRuleset(owner, r.Repo, r.Branch, r.EffectiveRules)
				if err != nil {
					fmt.Printf(" failed: %s\n", err)
					failed++
				} else if r.EffectiveRules.Restrictions != nil {
					// Push allowlists (restrictions) are only expressible via
					// classic branch protection — the rulesets API uses
					// bypass_actors with numeric actor IDs, which we don't
					// resolve here. Apply both so the allowlist takes effect.
					fmt.Print(" + classic restrictions...")
					if err := setBranchProtection(owner, r.Repo, r.Branch, r.EffectiveRules); err != nil {
						fmt.Printf(" failed: %s\n", err)
						failed++
					} else {
						updatedDelta, failedDelta := verifyApply(owner, r.Repo, r.Branch, r.EffectiveRules, cfg.AllowStricterRules, unenforceable)
						updated += updatedDelta
						failed += failedDelta
					}
				} else {
					updatedDelta, failedDelta := verifyApply(owner, r.Repo, r.Branch, r.EffectiveRules, cfg.AllowStricterRules, unenforceable)
					updated += updatedDelta
					failed += failedDelta
				}
			}
		}

		fmt.Println()
		if dryRun {
			fmt.Printf("Dry run complete: %d repo(s) would be updated\n", len(toUpdate))
		} else {
			fmt.Printf("Results: %d updated, %d failed, %d skipped\n", updated, failed, classified.Skipped)
		}

		if dryRun && readErrors > 0 {
			return applyResultError(false, readErrors)
		}

		return applyResultError(dryRun, failed)
	},
}

func verifyApply(owner, repo, branch string, rules config.Rules, allowStricter bool, unenforceable []string) (updated, failed int) {
	result := auditOne(owner, github.Repo{Name: repo}, config.Config{
		Branch: branch, Rules: rules, AllowStricterRules: allowStricter,
	}, nil)
	if result.Error != "" || result.Skipped {
		fmt.Printf(" failed: verification read failed: %s\n", result.Error)
		return 0, 1
	}
	if !result.Compliant {
		fmt.Println(" failed: residual drift after apply")
		for _, d := range result.Diffs {
			if !d.Pass {
				fmt.Printf("      %s: %s → %s\n", d.Rule, d.Got, d.Want)
			}
		}
		if len(unenforceable) > 0 {
			reportApplySuccess(unenforceable)
		}
		return 0, 1
	}
	if len(unenforceable) > 0 {
		return reportApplySuccess(unenforceable)
	}
	fmt.Println(" verified")
	return 1, 0
}

func reportApplySuccess(unenforceable []string) (updated, failed int) {
	updated, failed = applySuccessCounts(unenforceable)
	if len(unenforceable) == 0 {
		fmt.Println(" done")
		return updated, failed
	}

	fmt.Printf(" done, but cannot converge: %s are enforced outside the managed rampart ruleset (classic branch protection or another ruleset); relax them manually or set allow_stricter_rules: true\n",
		strings.Join(unenforceable, ", "))
	return updated, failed
}

func applySuccessCounts(unenforceable []string) (updated, failed int) {
	if len(unenforceable) > 0 {
		return 0, 1
	}
	return 1, 0
}

func shouldApply(result RepoAuditResult) bool {
	return !result.Compliant && !result.Skipped && result.Error == ""
}

type applyClassification struct {
	Eligible   []RepoAuditResult
	ReadErrors []RepoAuditResult
	Skipped    int
}

func classifyApplyResults(results []RepoAuditResult) applyClassification {
	var c applyClassification
	for _, r := range results {
		switch {
		case r.Skipped:
			c.Skipped++
		case r.Error != "":
			c.ReadErrors = append(c.ReadErrors, r)
		case shouldApply(r):
			c.Eligible = append(c.Eligible, r)
		}
	}
	return c
}

func applyResultError(dryRun bool, failed int) error {
	if dryRun || failed == 0 {
		return nil
	}

	return fmt.Errorf("%d repository update(s) failed", failed)
}

func init() {
	applyCmd.Flags().String("owner", "", "GitHub user or org to apply rules to (defaults to authenticated user)")
	applyCmd.Flags().String("repo", "", "Apply to a single repo instead of all repos")
	applyCmd.Flags().StringSlice("exclude", nil, "Repos to exclude (repeatable)")
	applyCmd.Flags().String("config", "rampart.yaml", "Path to config file")
	applyCmd.Flags().Int("concurrency", defaultConcurrency, "Number of repos to read in parallel (1 = serial)")
	applyCmd.Flags().Bool("dry-run", false, "Preview changes without applying")
}
