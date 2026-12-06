// Package oracle is an independent reference model of Rampart's audit and
// apply decisions. Given the outcome events of reading (and, for apply,
// writing) each repository, it computes the exit code, the result counts,
// and the writes the tool is allowed to emit.
//
// It is deliberately structured differently from the production decision
// layer in internal/cli: a flat decision table over per-repo event kinds,
// written from the README exit contract and mirroring the TLA+ AuditApply
// spec (spec/tla), so that agreement between the two implementations is
// evidence about the refinement gap rather than a tautology. The
// differential model tests in internal/cli drive generated event sequences
// through the real commands and compare against this oracle. See
// docs/formal-verification.md.
//
// This package is test-only by convention: nothing in the shipped binary
// imports it.
package oracle

// Kind is the mutually exclusive outcome of reading one repo's protection
// state — the four-category taxonomy of the exit contract.
type Kind int

const (
	// Compliant: the repo was read and matches the desired policy.
	Compliant Kind = iota
	// Drift: the repo was read and at least one rule fails. Failing names
	// the failing rules; Baselined names the subset grandfathered by an
	// active baseline.
	Drift
	// ReadError: the repo could not be read. Fail-closed: always a failure.
	ReadError
	// Skipped: the repo was explicitly excluded from the run. Never fails,
	// never written.
	Skipped
)

// Event is one repo's read outcome in an audit or apply run.
type Event struct {
	Repo      string
	Kind      Kind
	Failing   []string // failing rule names, Drift only
	Baselined []string // subset of Failing covered by the baseline
}

func contains(names []string, want string) bool {
	for _, n := range names {
		if n == want {
			return true
		}
	}
	return false
}

// AuditMode is the flag surface that changes the audit exit decision.
type AuditMode struct {
	// FailOn scopes the exit decision to these rules; nil means every
	// failing rule counts.
	FailOn map[string]bool
	// HasBaseline: a --baseline file is active; its entries are
	// grandfathered.
	HasBaseline bool
	// WritingBaseline: --write-baseline is active. Only read errors can
	// fail, because drift is being recorded, not judged.
	WritingBaseline bool
}

// Counts is the four-category taxonomy shared by every output format. The
// categories are mutually exclusive and sum to Total.
type Counts struct {
	Compliant    int
	NonCompliant int
	Unreadable   int
	Skipped      int
	Total        int
}

// Classify maps events onto the result taxonomy.
func Classify(events []Event) Counts {
	var c Counts
	c.Total = len(events)
	for _, e := range events {
		switch e.Kind {
		case Compliant:
			c.Compliant++
		case Drift:
			c.NonCompliant++
		case ReadError:
			c.Unreadable++
		case Skipped:
			c.Skipped++
		}
	}
	return c
}

// Failing decides the audit exit status: true means exit 1. A run fails iff
// any repo was unreadable, or any failing rule is (a) in the fail-on gate,
// when one is set, and (b) not grandfathered by the baseline, when one is
// active. With --write-baseline only read errors fail. Skipped repos never
// contribute.
func (m AuditMode) Failing(events []Event) bool {
	if m.WritingBaseline {
		return m.readErrors(events) > 0
	}
	for _, e := range events {
		switch e.Kind {
		case Skipped:
			continue
		case ReadError:
			return true
		case Drift:
			for _, rule := range e.Failing {
				if m.FailOn != nil && !m.FailOn[rule] {
					continue
				}
				if m.HasBaseline && contains(e.Baselined, rule) {
					continue
				}
				return true
			}
		}
	}
	return false
}

func (m AuditMode) readErrors(events []Event) int {
	n := 0
	for _, e := range events {
		if e.Kind == ReadError {
			n++
		}
	}
	return n
}

// ExitCode maps the failing decision onto the process exit status.
func (m AuditMode) ExitCode(events []Event) int {
	if m.Failing(events) {
		return 1
	}
	return 0
}

// WriteResult is the outcome of one emitted ruleset write.
type WriteResult int

const (
	WriteSucceeded WriteResult = iota
	WriteFailed
)

// VerifyResult is the outcome of the post-write re-audit of a repo whose
// write succeeded.
type VerifyResult int

const (
	// VerifyConfirmed: the re-audit reads the repo as compliant.
	VerifyConfirmed VerifyResult = iota
	// VerifyResidualDrift: the re-audit still finds failing rules.
	VerifyResidualDrift
	// VerifyReadError: the re-audit could not read the repo.
	VerifyReadError
)

// ApplyEvent is one repo's full event trace in an apply run: the read
// outcome plus, for drift repos in apply mode, the write and verification
// outcomes. Write and Verify are ignored for non-drift repos and in dry-run.
type ApplyEvent struct {
	Event
	Write  WriteResult
	Verify VerifyResult
}

// ApplyMode is the apply flag surface that changes decisions.
type ApplyMode struct {
	DryRun bool
}

// ApplyDecision is everything apply decides: the process exit status, the
// result counts, the sequence of emitted ruleset writes, and (for dry-run)
// the number of repos that would be updated.
type ApplyDecision struct {
	ExitCode   int
	Updated    int
	Failed     int
	Skipped    int
	Writes     []string // repos written, in call order
	WouldWrite int      // repos eligible for update (dry-run count)
}

// Apply decides an apply run. Read errors are counted as failures without
// attempting a write; only drift repos are written; a failed write counts as
// a failure and suppresses verification; a successful write is verified by a
// re-read, and anything other than a confirmed-compliant re-read counts as a
// failure. Dry-run emits no writes and exits non-zero only on read errors,
// which are still reported even though nothing is applied.
func Apply(events []ApplyEvent, mode ApplyMode) ApplyDecision {
	d := ApplyDecision{}
	readErrors := 0
	for _, e := range events {
		if e.Kind == Skipped {
			d.Skipped++
			continue
		}
		if e.Kind == ReadError {
			readErrors++
			d.Failed++
			continue
		}
		if e.Kind != Drift {
			continue
		}
		d.WouldWrite++
		if mode.DryRun {
			continue
		}
		d.Writes = append(d.Writes, e.Repo)
		if e.Write == WriteFailed {
			d.Failed++
			continue
		}
		switch e.Verify {
		case VerifyConfirmed:
			d.Updated++
		case VerifyResidualDrift, VerifyReadError:
			d.Failed++
		}
	}
	switch {
	case mode.DryRun:
		if readErrors > 0 {
			d.ExitCode = 1
		}
	default:
		if d.Failed > 0 {
			d.ExitCode = 1
		}
	}
	return d
}
