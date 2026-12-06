# Changelog

## v1.0.0

The production-readiness milestone. Rampart now fails closed everywhere protection state cannot be fully read, the configuration surface is stable as of this release, and releases are signed, attested, and built by a fully gated pipeline.

### Features

- Configuration that is missing its `rules` block, has no rules, or contains semantically invalid counts is a hard error for both `audit` and `apply`, with a message pointing at `rampart init`. An empty policy is never interpreted as "no desired protection".
- The configuration surface is stable as of v1.0.0; breaking changes are reserved for the next major release.
- Audit and apply treat repositories whose protection state cannot be read as **unreadable failures** — a distinct category from non-compliant and explicitly skipped — and both commands exit non-zero when any unreadable repository or write failure occurred. Partial GitHub state is never reported as compliance.
- `apply` only prints "All repos are compliant" and exits 0 when zero updates were needed **and** zero repositories were unreadable; repositories with read errors are counted as failures even in dry-run.
- Nested ruleset parameter decode failures propagate as per-repo errors; no rule is ever marked enabled with fabricated zero-value parameters.
- When GitHub CLI authentication is broken, `audit` warns loudly on stderr that it is falling back to public-only repositories instead of silently narrowing scope.
- All owner, repository, and branch path segments in GitHub API calls are URL-escaped, so names like `release/1.0` cannot mis-route into the "no protection" 404 path.
- Apply re-audits repositories after successful writes and reports `verified` only when protection matches policy.
- `audit --write-baseline` and `--baseline` record existing failing rules and gate fleet adoption on new drift.

### Bug Fixes

- Rejected multi-document YAML configuration files instead of silently ignoring policy after the first document.
- Fixed fail-open behavior where protection-read failures could let `apply` report compliance and exit successfully (issues #37, #38).

### Release and CI

- Releases are signed with keyless cosign and ship an SPDX SBOM per archive; a CI release dry-run verifies signatures before publish.
- Module tidiness is enforced in CI (`go mod tidy` drift fails the build) instead of mutating `go.mod` at release time.
- New CI gates: golangci-lint, govulncheck, a coverage ratchet floored at 79.5% (measured 79.7% at adoption), and a Go 1.21/1.22/1.23/1.26 × linux/darwin/windows build matrix.
- The GoReleaser action is pinned to a fixed version, and the Homebrew formula was migrated to `homebrew_casks` for GoReleaser v2.16+.
- Documentation now states the fail-closed exit contract, the public-only fallback caveat, and configuration stability.


## v0.10.0

### Features

- Add `audit --write-baseline` and `--baseline` to record existing failing rules and gate fleet adoption on new drift. Read errors always fail; text, JSON, and GitHub Actions summaries identify baselined failures and entries that now pass.

### Bug Fixes

- Re-audit repositories after successful `apply` writes and report `verified` only when protection matches policy. Residual drift or verification read failures now count as failures and return a non-zero exit status.

## v0.8.1

### Bug Fixes

- Reject configuration files that contain multiple YAML documents instead of silently ignoring policy defined after the first document.
- Fail closed when an effective branch rule's parameters cannot be parsed, instead of silently dropping the rule's settings and reporting weaker protection than GitHub enforces.
- Count repositories that could not be read during `apply` as failures, so the command exits non-zero (including in dry-run) rather than reporting "all repos are compliant".

## v0.8.0

### Features

- Reject unknown configuration keys and malformed repository override globs instead of silently ignoring policy mistakes.

### Bug Fixes

- Audit private repositories owned by the authenticated user instead of silently limiting user-owned fleet audits to public repositories.
- Fail audits when effective rulesets or contributing ruleset details cannot be read, preventing partial GitHub state from being reported as compliant.
- Correctly audit `enforce_admins` when protection comes from repository rulesets.
- Paginate managed ruleset lookup so `apply` updates an existing `rampart` ruleset even when it is not on the first API page.
- Return a failing exit status when repository updates fail.
- Make `apply` fail explicitly when classic branch protection or another ruleset keeps a repository stricter than the configured policy, instead of reporting a successful update that cannot converge.
- Keep merged required-check ordering deterministic so unchanged audits and HTML reports produce stable output.

## v0.7.0

### Features

- Add `restrictions` (push allowlist) support for protected branches. Specify `restrictions: {users, teams, apps}` under `rules` (or in an override) to limit direct pushes to listed actors. Audit compares set-equality; with `allow_stricter_rules: true`, an actual allowlist that is a subset of the configured one passes. Apply writes the allowlist via classic branch protection. Resolves [#5](https://github.com/wdm0006/rampart/issues/5).

## v0.6.0

### Features

- Add GitHub rulesets API support. Audit now checks both classic branch protection and rulesets, merging the most restrictive combination. Apply now creates or updates a repository ruleset named "rampart" instead of using the classic API. This supports repos that use the newer rulesets-based protection.

### Bug Fixes

- Fix `allow_force_pushes` and `allow_deletions` audit for unprotected repos. Previously, repos with no branch protection (404) incorrectly reported these fields as `false` instead of `true` (no protection means everything is allowed).

## v0.5.0

### Features

- Add per-repo rule overrides with glob pattern support. Use the `overrides` section in `rampart.yaml` to apply different rules to repos matching patterns like `prod-*` or `infra-*`. Only specified fields are overridden; everything else inherits from the base config. Overrides work with both `audit` and `apply`.
- Update `rampart config` help to document the new overrides section.

## v0.4.1

### Features

- Add `rampart config` command that displays a detailed reference for all `rampart.yaml` configuration options, including types, defaults, descriptions, and an example config.

## v0.4.0

### Bug Fixes

- Fix organization owner support: `--owner` now correctly lists all accessible repos (including private) when the owner is a GitHub organization. Previously, the `users/` API endpoint was used for orgs, which silently returned only public repos.

### Features

- Add `allow_stricter_rules` config option: when set to `true`, repos that exceed your minimum protection config are treated as compliant. For example, if you require 1 approval but a repo requires 2, it will pass instead of being flagged as non-compliant.

## v0.3.0

- Add `--report` flag to audit command for self-contained HTML report output.

## v0.1.0

- Initial release: `audit`, `apply`, and `init` commands.
- YAML-based config for branch protection rules.
- Support for `default` branch resolution.
- Homebrew tap distribution.
