----------------------------- MODULE AuditApply -----------------------------
(***************************************************************************)
(* Model of Rampart's audit/apply decision layer and its exit-code         *)
(* contract (internal/cli/audit.go, internal/cli/apply.go).                *)
(*                                                                         *)
(* The model is a design-level abstraction of one rampart run:             *)
(*                                                                         *)
(*   1. Each repository is read exactly once and lands in exactly one of   *)
(*      the four taxonomy states from summarizeAudit():                    *)
(*           "Compliant"   - readable and matches the config               *)
(*           "Violation"   - readable but non-compliant (drift)            *)
(*           "Unreadable"  - a read error (API error, rate limit,          *)
(*                           timeout, malformed response)                  *)
(*           "Skipped"     - explicitly excluded                           *)
(*      The read is nondeterministic, so TLC explores every assignment.    *)
(*                                                                         *)
(*   2. Once every repo is read, the audit exit decision of auditFailing() *)
(*      is taken: exit 0 if and only if no repo is Violation or            *)
(*      Unreadable. Skipped repos never affect the exit code.              *)
(*                                                                         *)
(*   3. The apply phase then writes (github.SetRuleset /                   *)
(*      SetBranchProtection, modeled as one write API call) only to        *)
(*      eligible repos, i.e. readable non-compliant repos that are not     *)
(*      skipped - the classification of classifyApplyResults(). A write    *)
(*      either fails, or is followed by a verification re-read that either *)
(*      reports success (verified compliant) or fails. This mirrors        *)
(*      verifyApply().                                                     *)
(*                                                                         *)
(* Invariants (each is traced to a contract line in                        *)
(* docs/formal-verification.md):                                           *)
(*                                                                         *)
(*   ExitCodeContract        - audit exit code 0 iff unreadable = 0 and    *)
(*                             violations = 0.                             *)
(*   NoWriteToIneligible     - a write API call only ever targets an       *)
(*                             eligible repo, so no write ever occurs      *)
(*                             after a fail-closed (unreadable/skipped)    *)
(*                             read outcome.                               *)
(*   NoErrorReportedAsSuccess - an unreadable or skipped repo is never     *)
(*                             written and never reported as applied/      *)
(*                             verified; success only follows a write plus *)
(*                             a passing verification.                     *)
(*                                                                         *)
(* Refinement gap: TLC verifies this model, not the Go code. See           *)
(* docs/formal-verification.md for the caveat and how it is narrowed.      *)
(***************************************************************************)
EXTENDS Integers, FiniteSets

CONSTANT Repos

ASSUME Repos # {}
ASSUME IsFiniteSet(Repos)

RepoStates == {"Pending", "Compliant", "Violation", "Unreadable", "Skipped"}
ReadableStates == {"Compliant", "Violation", "Unreadable"}

VARIABLES outcome, auditExit, written, success, failedApply

vars == <<outcome, auditExit, written, success, failedApply>>

Init ==
    /\ outcome     = [r \in Repos |-> "Pending"]
    /\ auditExit   = "Pending"
    /\ written     = [r \in Repos |-> FALSE]
    /\ success     = [r \in Repos |-> FALSE]
    /\ failedApply = [r \in Repos |-> FALSE]

AllRead == \A r \in Repos: outcome[r] \notin {"Pending"}

Violations == {r \in Repos : outcome[r] = "Violation"}
Unreadables == {r \in Repos : outcome[r] = "Unreadable"}

(* classifyApplyResults: eligible for a write == non-compliant, not
   skipped, and readable. *)
Eligible(r) == outcome[r] = "Violation"

(* Step 1: auditOne reads a repo; the result is one of the taxonomy
   states and never changes afterwards. *)
Read(r) ==
    /\ outcome[r] = "Pending"
    /\ \E s \in ReadableStates \cup {"Skipped"}:
           outcome' = [outcome EXCEPT ![r] = s]
    /\ UNCHANGED <<auditExit, written, success, failedApply>>

(* Step 2: auditFailing decides the process exit code once every repo has
   been read. Non-compliant or unreadable repos fail the run; skipped
   repos never do. *)
DecideAuditExit ==
    /\ auditExit = "Pending"
    /\ AllRead
    /\ auditExit' = IF Violations = {} /\ Unreadables = {} THEN "Pass" ELSE "Fail"
    /\ UNCHANGED <<outcome, written, success, failedApply>>

(* Step 3a: one write API call (SetRuleset / SetBranchProtection). Only
   eligible repos can ever be written - this is the fail-closed gate. *)
ApplyWrite(r) ==
    /\ auditExit \in {"Pass", "Fail"}
    /\ Eligible(r)
    /\ ~written[r]
    /\ written' = [written EXCEPT ![r] = TRUE]
    /\ UNCHANGED <<outcome, auditExit, success, failedApply>>

(* Step 3b: the write API call itself failed. *)
WriteFailed(r) ==
    /\ written[r]
    /\ ~success[r]
    /\ ~failedApply[r]
    /\ failedApply' = [failedApply EXCEPT ![r] = TRUE]
    /\ UNCHANGED <<outcome, auditExit, written, success>>

(* Step 3c: verifyApply re-reads the repo after a successful write and
   reports success only when the re-read is compliant; a failed or
   erroring re-read counts as a failure. *)
VerifyRead(r) ==
    /\ written[r]
    /\ ~success[r]
    /\ ~failedApply[r]
    /\ UNCHANGED <<outcome, auditExit, written>>
    /\ ( \/ ( success' = [success EXCEPT ![r] = TRUE]
              /\ UNCHANGED failedApply )
         \/ ( failedApply' = [failedApply EXCEPT ![r] = TRUE]
              /\ UNCHANGED success ) )

Next ==
    \/ \E r \in Repos: Read(r)
    \/ DecideAuditExit
    \/ \E r \in Repos: ApplyWrite(r)
    \/ \E r \in Repos: WriteFailed(r)
    \/ \E r \in Repos: VerifyRead(r)

Spec == Init /\ [][Next]_vars

(***************************************************************************)
(* Invariants. Each one is traced to a contract line in                    *)
(* docs/formal-verification.md (table: property -> contract source).       *)
(***************************************************************************)

(* auditFailing(): the run exits 0 if and only if no repo is
   non-compliant and no repo is unreadable. Skipped repos never flip the
   exit code on their own. *)
ExitCodeContract ==
    auditExit \in {"Pass", "Fail"} =>
        (auditExit = "Pass" <=> (Violations = {} /\ Unreadables = {}))

(* classifyApplyResults(): a write API call only ever targets a repo that
   was read as non-compliant, i.e. readable and not skipped. Because the
   read outcome is fixed before any write, no write can ever occur after
   a fail-closed (unreadable/skipped) decision. *)
NoWriteToIneligible ==
    \A r \in Repos: written[r] => Eligible(r)

(* verifyApply()/auditFailing(): an unreadable or skipped repo is never
   written, never reported as applied, and success is only ever reported
   for a repo whose post-write verification re-read passed. A read error
   or timeout can therefore never surface as success. *)
NoErrorReportedAsSuccess ==
    \A r \in Repos:
        outcome[r] \in {"Unreadable", "Skipped"} => ~written[r] /\ ~success[r]

SuccessOnlyAfterVerifiedWrite ==
    \A r \in Repos: success[r] => (written[r] /\ ~failedApply[r])

=============================================================================
