package oracle

import (
	"reflect"
	"testing"
)

// The reference decision tables below are transcribed from the README exit
// contract (audit, apply) and the TLA+ AuditApply invariants. Each row is a
// hand-written expected outcome, so a bug in the oracle itself shows up as a
// table failure rather than silently cancelling a bug in production code.

func TestAuditDecisionTable(t *testing.T) {
	drift := func(repo string, failing, baselined []string) Event {
		return Event{Repo: repo, Kind: Drift, Failing: failing, Baselined: baselined}
	}
	readErr := func(repo string) Event { return Event{Repo: repo, Kind: ReadError} }
	skipped := func(repo string) Event { return Event{Repo: repo, Kind: Skipped} }
	compliant := func(repo string) Event { return Event{Repo: repo, Kind: Compliant} }

	gate := func(rules ...string) map[string]bool {
		m := map[string]bool{}
		for _, r := range rules {
			m[r] = true
		}
		return m
	}

	// want is the exit code; each row documents the contract clause it pins.
	tests := []struct {
		name    string
		events  []Event
		mode    AuditMode
		want    int
		wantFai bool
	}{
		{
			name:   "clean run exits 0",
			events: []Event{compliant("a"), compliant("b")},
			want:   0,
		},
		{
			name:   "drift exits 1",
			events: []Event{compliant("a"), drift("b", []string{"enforce_admins"}, nil)},
			want:   1, wantFai: true,
		},
		{
			name:   "read error exits 1 (fail-closed)",
			events: []Event{compliant("a"), readErr("b")},
			want:   1, wantFai: true,
		},
		{
			name:   "skip-only run exits 0",
			events: []Event{skipped("a")},
			want:   0,
		},
		{
			name:   "drift fully baselined exits 0",
			events: []Event{drift("a", []string{"enforce_admins", "allow_deletions"}, []string{"enforce_admins", "allow_deletions"})},
			mode:   AuditMode{HasBaseline: true},
			want:   0,
		},
		{
			name:   "baseline: new drift exits 1",
			events: []Event{drift("a", []string{"enforce_admins", "allow_deletions"}, []string{"enforce_admins"})},
			mode:   AuditMode{HasBaseline: true},
			want:   1, wantFai: true,
		},
		{
			name:   "baseline: read error still exits 1 even if repo is baselined",
			events: []Event{readErr("a")},
			mode:   AuditMode{HasBaseline: true},
			want:   1, wantFai: true,
		},
		{
			name:   "write-baseline: drift exits 0",
			events: []Event{drift("a", []string{"enforce_admins"}, nil)},
			mode:   AuditMode{WritingBaseline: true},
			want:   0,
		},
		{
			name:   "write-baseline: read error exits 1",
			events: []Event{drift("a", []string{"enforce_admins"}, nil), readErr("b")},
			mode:   AuditMode{WritingBaseline: true},
			want:   1, wantFai: true,
		},
		{
			name:   "fail-on: ungated drift exits 0",
			events: []Event{drift("a", []string{"enforce_admins"}, nil)},
			mode:   AuditMode{FailOn: gate("required_approvals")},
			want:   0,
		},
		{
			name:   "fail-on: gated drift exits 1",
			events: []Event{drift("a", []string{"enforce_admins", "required_approvals"}, nil)},
			mode:   AuditMode{FailOn: gate("required_approvals")},
			want:   1, wantFai: true,
		},
		{
			name:   "fail-on: read error exits 1 regardless of gate",
			events: []Event{drift("a", []string{"enforce_admins"}, nil), readErr("b")},
			mode:   AuditMode{FailOn: gate("required_approvals")},
			want:   1, wantFai: true,
		},
		{
			name:   "fail-on + baseline: gated but baselined exits 0",
			events: []Event{drift("a", []string{"required_approvals"}, []string{"required_approvals"})},
			mode:   AuditMode{FailOn: gate("required_approvals"), HasBaseline: true},
			want:   0,
		},
		{
			name:   "fail-on + baseline: gated and new exits 1",
			events: []Event{drift("a", []string{"allow_force_pushes"}, nil)},
			mode:   AuditMode{FailOn: gate("required_approvals", "allow_force_pushes"), HasBaseline: true},
			want:   1, wantFai: true,
		},
		{
			name:   "fail-on + write-baseline: write-baseline wins, drift exits 0",
			events: []Event{drift("a", []string{"required_approvals"}, nil)},
			mode:   AuditMode{FailOn: gate("required_approvals"), WritingBaseline: true},
			want:   0,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.mode.ExitCode(tt.events); got != tt.want {
				t.Errorf("ExitCode = %d, want %d", got, tt.want)
			}
			if got := tt.mode.Failing(tt.events); got != tt.wantFai {
				t.Errorf("Failing = %v, want %v", got, tt.wantFai)
			}
		})
	}
}

func TestClassifyTable(t *testing.T) {
	events := []Event{
		{Repo: "a", Kind: Compliant},
		{Repo: "b", Kind: Drift, Failing: []string{"enforce_admins"}},
		{Repo: "c", Kind: ReadError},
		{Repo: "d", Kind: Skipped},
	}
	want := Counts{Compliant: 1, NonCompliant: 1, Unreadable: 1, Skipped: 1, Total: 4}
	if got := Classify(events); got != want {
		t.Errorf("Classify = %+v, want %+v", got, want)
	}
	if got := Classify(events); got.Compliant+got.NonCompliant+got.Unreadable+got.Skipped != got.Total {
		t.Errorf("categories do not sum to total: %+v", got)
	}
	if got := Classify(nil); got.Total != 0 {
		t.Errorf("Classify(nil) = %+v, want zero", got)
	}
}

func TestApplyDecisionTable(t *testing.T) {
	drift := func(repo string, write WriteResult, verify VerifyResult) ApplyEvent {
		return ApplyEvent{
			Event:  Event{Repo: repo, Kind: Drift, Failing: []string{"enforce_admins"}},
			Write:  write,
			Verify: verify,
		}
	}
	readErr := func(repo string) ApplyEvent { return ApplyEvent{Event: Event{Repo: repo, Kind: ReadError}} }
	skipped := func(repo string) ApplyEvent { return ApplyEvent{Event: Event{Repo: repo, Kind: Skipped}} }
	compliant := func(repo string) ApplyEvent { return ApplyEvent{Event: Event{Repo: repo, Kind: Compliant}} }

	tests := []struct {
		name   string
		events []ApplyEvent
		dryRun bool
		want   ApplyDecision
	}{
		{
			name:   "clean fleet: nothing to apply, exit 0, no writes",
			events: []ApplyEvent{compliant("a"), skipped("b")},
			want:   ApplyDecision{ExitCode: 0, Skipped: 1},
		},
		{
			name:   "apply drift: write verified, exit 0",
			events: []ApplyEvent{drift("a", WriteSucceeded, VerifyConfirmed)},
			want:   ApplyDecision{ExitCode: 0, Updated: 1, Writes: []string{"a"}, WouldWrite: 1},
		},
		{
			name:   "apply drift: write failure exits 1",
			events: []ApplyEvent{drift("a", WriteFailed, VerifyConfirmed)},
			want:   ApplyDecision{ExitCode: 1, Failed: 1, Writes: []string{"a"}, WouldWrite: 1},
		},
		{
			name:   "apply drift: residual drift after write exits 1",
			events: []ApplyEvent{drift("a", WriteSucceeded, VerifyResidualDrift)},
			want:   ApplyDecision{ExitCode: 1, Failed: 1, Writes: []string{"a"}, WouldWrite: 1},
		},
		{
			name:   "apply drift: verification read error exits 1",
			events: []ApplyEvent{drift("a", WriteSucceeded, VerifyReadError)},
			want:   ApplyDecision{ExitCode: 1, Failed: 1, Writes: []string{"a"}, WouldWrite: 1},
		},
		{
			name:   "read errors fail without a write attempt",
			events: []ApplyEvent{readErr("a"), drift("b", WriteSucceeded, VerifyConfirmed)},
			want: ApplyDecision{
				ExitCode: 1, Updated: 1, Failed: 1,
				Writes: []string{"b"}, WouldWrite: 1,
			},
		},
		{
			name:   "writes stay in plan order across mixed outcomes",
			events: []ApplyEvent{drift("a", WriteFailed, 0), compliant("b"), drift("c", WriteSucceeded, VerifyConfirmed)},
			want: ApplyDecision{
				ExitCode: 1, Updated: 1, Failed: 1,
				Writes: []string{"a", "c"}, WouldWrite: 2,
			},
		},
		{
			name:   "dry-run: no writes, exit 0",
			events: []ApplyEvent{drift("a", WriteFailed, VerifyConfirmed), compliant("b"), skipped("c")},
			dryRun: true,
			want:   ApplyDecision{ExitCode: 0, Skipped: 1, WouldWrite: 1},
		},
		{
			name:   "dry-run: read errors still exit 1 (fail-closed)",
			events: []ApplyEvent{readErr("a")},
			dryRun: true,
			want:   ApplyDecision{ExitCode: 1, Failed: 1},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Apply(tt.events, ApplyMode{DryRun: tt.dryRun})
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Apply = %+v, want %+v", got, tt.want)
			}
		})
	}
}
