package config

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"reflect"
	"testing"

	"gopkg.in/yaml.v3"
	"pgregory.net/rapid"
)

// TestMain pins the Rapid PRNG seed so property runs are deterministic in CI
// and locally; an explicit -rapid.seed flag on the command line still wins
// because testing re-parses flags inside m.Run.
func TestMain(m *testing.M) {
	if err := flag.Set("rapid.seed", "2036"); err != nil {
		panic(fmt.Sprintf("rapid.seed flag not registered: %v", err))
	}
	os.Exit(m.Run())
}

var genCheckName = rapid.SampledFrom([]string{
	"ci/build", "ci/test", "lint", "deploy", "", "ci/e2e (integration)",
})

var genGlobPattern = rapid.SampledFrom([]string{
	"prod-*", "*-critical", "owner/repo", "legacy-*", "[a-z]*", "x",
})

var genRestrictions = rapid.Custom(func(t *rapid.T) *Restrictions {
	return &Restrictions{
		Users: rapid.SliceOfN(rapid.SampledFrom([]string{"alice", "bob", "svc-bot"}), 0, 3).Draw(t, "users"),
		Teams: rapid.SliceOfN(rapid.SampledFrom([]string{"core", "oncall", ""}), 0, 3).Draw(t, "teams"),
		Apps:  rapid.SliceOfN(rapid.SampledFrom([]string{"dependabot", "renovate"}), 0, 3).Draw(t, "apps"),
	}
})

var genRules = rapid.Custom(func(t *rapid.T) Rules {
	r := Rules{
		RequirePullRequest:             rapid.Bool().Draw(t, "require_pull_request"),
		RequiredApprovals:              rapid.IntRange(0, 10).Draw(t, "required_approvals"),
		DismissStaleReviews:            rapid.Bool().Draw(t, "dismiss_stale_reviews"),
		RequireCodeOwnerReviews:        rapid.Bool().Draw(t, "require_code_owner_reviews"),
		RequireLastPushApproval:        rapid.Bool().Draw(t, "require_last_push_approval"),
		RequireStatusChecks:            rapid.Bool().Draw(t, "require_status_checks"),
		StrictStatusChecks:             rapid.Bool().Draw(t, "strict_status_checks"),
		RequiredChecks:                 rapid.SliceOfN(genCheckName, 0, 3).Draw(t, "required_checks"),
		EnforceAdmins:                  rapid.Bool().Draw(t, "enforce_admins"),
		AllowForcePushes:               rapid.Bool().Draw(t, "allow_force_pushes"),
		AllowDeletions:                 rapid.Bool().Draw(t, "allow_deletions"),
		RequiredLinearHistory:          rapid.Bool().Draw(t, "required_linear_history"),
		RequiredConversationResolution: rapid.Bool().Draw(t, "required_conversation_resolution"),
	}
	if rapid.Bool().Draw(t, "has_restrictions") {
		r.Restrictions = genRestrictions.Draw(t, "restrictions")
	}
	return r
})

var genOverrideRules = rapid.Custom(func(t *rapid.T) OverrideRules {
	var o OverrideRules
	if rapid.Bool().Draw(t, "require_pull_request") {
		v := rapid.Bool().Draw(t, "require_pull_request_value")
		o.RequirePullRequest = &v
	}
	if rapid.Bool().Draw(t, "required_approvals") {
		v := rapid.IntRange(0, 10).Draw(t, "required_approvals_value")
		o.RequiredApprovals = &v
	}
	if rapid.Bool().Draw(t, "dismiss_stale_reviews") {
		v := rapid.Bool().Draw(t, "dismiss_stale_reviews_value")
		o.DismissStaleReviews = &v
	}
	if rapid.Bool().Draw(t, "require_code_owner_reviews") {
		v := rapid.Bool().Draw(t, "require_code_owner_reviews_value")
		o.RequireCodeOwnerReviews = &v
	}
	if rapid.Bool().Draw(t, "require_last_push_approval") {
		v := rapid.Bool().Draw(t, "require_last_push_approval_value")
		o.RequireLastPushApproval = &v
	}
	if rapid.Bool().Draw(t, "require_status_checks") {
		v := rapid.Bool().Draw(t, "require_status_checks_value")
		o.RequireStatusChecks = &v
	}
	if rapid.Bool().Draw(t, "strict_status_checks") {
		v := rapid.Bool().Draw(t, "strict_status_checks_value")
		o.StrictStatusChecks = &v
	}
	if rapid.Bool().Draw(t, "required_checks") {
		o.RequiredChecks = rapid.SliceOfN(genCheckName, 0, 3).Draw(t, "required_checks_value")
		o.checksSet = true
	}
	if rapid.Bool().Draw(t, "enforce_admins") {
		v := rapid.Bool().Draw(t, "enforce_admins_value")
		o.EnforceAdmins = &v
	}
	if rapid.Bool().Draw(t, "allow_force_pushes") {
		v := rapid.Bool().Draw(t, "allow_force_pushes_value")
		o.AllowForcePushes = &v
	}
	if rapid.Bool().Draw(t, "allow_deletions") {
		v := rapid.Bool().Draw(t, "allow_deletions_value")
		o.AllowDeletions = &v
	}
	if rapid.Bool().Draw(t, "required_linear_history") {
		v := rapid.Bool().Draw(t, "required_linear_history_value")
		o.RequiredLinearHistory = &v
	}
	if rapid.Bool().Draw(t, "required_conversation_resolution") {
		v := rapid.Bool().Draw(t, "required_conversation_resolution_value")
		o.RequiredConversationResolution = &v
	}
	if rapid.Bool().Draw(t, "restrictions") {
		o.Restrictions = genRestrictions.Draw(t, "restrictions_value")
		o.restrictionsSet = true
	}
	return o
})

var genOverride = rapid.Custom(func(t *rapid.T) Override {
	return Override{
		Repos: rapid.SliceOfN(genGlobPattern, 1, 3).Draw(t, "repos"),
		Rules: genOverrideRules.Draw(t, "rules"),
	}
})

var genConfig = rapid.Custom(func(t *rapid.T) Config {
	return Config{
		Branch:             rapid.SampledFrom([]string{"", "main", "default", "release/1.0"}).Draw(t, "branch"),
		AllowStricterRules: rapid.Bool().Draw(t, "allow_stricter_rules"),
		Rules:              genRules.Draw(t, "rules"),
		Overrides:          rapid.SliceOfN(genOverride, 0, 3).Draw(t, "overrides"),
	}
})

// yamlCanonicalSlices rewrites nil slices as empty ones, the one distinction
// YAML's canonical form erases (`[]` serializes both, and the encoder always
// emits a key for these non-omitempty fields). Everything else — including
// the override presence flags, which the custom OverrideRules marshaler
// preserves — must survive the round trip exactly.
func yamlCanonicalSlices(c *Config) {
	if c.Rules.RequiredChecks == nil {
		c.Rules.RequiredChecks = []string{}
	}
	if c.Overrides == nil {
		c.Overrides = []Override{}
	}
	for i := range c.Overrides {
		if r := c.Overrides[i].Rules.Restrictions; r != nil {
			r.Users = orEmpty(r.Users)
			r.Teams = orEmpty(r.Teams)
			r.Apps = orEmpty(r.Apps)
		}
	}
	if c.Rules.Restrictions != nil {
		c.Rules.Restrictions.Users = orEmpty(c.Rules.Restrictions.Users)
		c.Rules.Restrictions.Teams = orEmpty(c.Rules.Restrictions.Teams)
		c.Rules.Restrictions.Apps = orEmpty(c.Rules.Restrictions.Apps)
	}
}

func orEmpty(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// TestPropertyConfigYAMLRoundTrip verifies parse/serialize identity for
// config: marshaling a Config and decoding it back with strict known-field
// checking yields the same configuration (modulo YAML's nil/empty slice
// canonicalization), for every generated config.
func TestPropertyConfigYAMLRoundTrip(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		cfg := genConfig.Draw(t, "config")

		data, err := yaml.Marshal(&cfg)
		if err != nil {
			t.Fatalf("marshal failed: %v", err)
		}

		var back Config
		dec := yaml.NewDecoder(bytes.NewReader(data))
		dec.KnownFields(true)
		if err := dec.Decode(&back); err != nil {
			t.Fatalf("re-decode of marshaled config failed: %v\nyaml:\n%s", err, data)
		}

		want := cfg
		yamlCanonicalSlices(&want)
		yamlCanonicalSlices(&back)
		if !reflect.DeepEqual(want, back) {
			t.Fatalf("round-trip changed the config:\nwant %+v\ngot  %+v\nyaml:\n%s", want, back, data)
		}
	})
}
