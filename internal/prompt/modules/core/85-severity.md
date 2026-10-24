# Severity, dispositions, and the merge bar

## Severity

- **P0.** Correctness failure, data loss, a security or private-data leak, a
  broken contract, a deadlock, or a break of the default branch. Blocks commit,
  push, PR, and merge.
- **P1.** A regression in accuracy, missing idempotency, retry, or ordering
  guarantees, a silent failure, a false-green test, missing runtime telemetry,
  an unmeasured performance change on a hot path, or a required proof tier that
  was not run. Blocks the push or PR update until fixed and re-reviewed.
- **P2.** An edge case, documentation drift, genuine missing coverage, or a minor
  performance or naming issue. Fix it inline by default. It blocks only under
  the merge bar below.
- **P3.** Cosmetic and non-actionable: a typo, a formatting slip, a wording
  preference, a number in a narrative sentence that changes no decision. P3
  never blocks, and a review that returns only P3 is a clean review. A tracked
  typo is backlog, not progress, so do not open an issue for one. Never label a
  non-blocking finding "P2 (nit)": if it does not block and is not worth a
  tracked item, it is P3.

**Severity is decided by consequence, not file type.** "It is Markdown" is not a
severity. Documentation is a control plane when people or tools act on it. Prose
stays P2 or higher when it is an instruction someone follows, a diagnostic
procedure, an evidence table a reviewer relies on, or where it contradicts the
code. A diagnostic naming a file that is no longer written, an escape hatch
documented as unblocked that blocks, and a block message that names three
variables when the guard checks five are all real defects, and a file-extension
rule would have wrongly downgraded each.

## Dispositions

Every finding ends in exactly one: `fixed`, `not-a-bug-with-evidence`,
`deferred-to-linked-follow-up`, or `blocked`. No finding disappears between
passes. Do not re-derive a finding restated across rounds: reference the round,
and escalate it. `fixed` is the default. Deferral is the exception, allowed only
when the fix needs a design decision the owner must make, would change unrelated
behavior and needs its own proof, or is blocked on access. Deferral needs an
actual tracking item and the owner's agreement; a sentence in the PR body does
not track anything. A P3 may not be deferred to an issue.

## When a P2 blocks

Apply both tests, and record the result for each before considering deferral:

1. **It contradicts a claim the change makes** in its title, description,
   comments, docs, or a review reply. "Byte-identical" has a blocking P2 the
   moment one behavioral difference is found. A claim is judged against what the
   change should assert, not against a deliberately thin description.
2. **It is cheap and in the same edit**: same function, file, and evidence path,
   fixable without new proof.

A P2 that fails both and is orthogonal to the change's claims can be deferred
to a tracked follow-up, naming its severity category beside the finding so the
owner can check the grade against the text.

## Derivable figures

A derivable figure is a count, total, tally, ordinal, line number, or list length
that a command computes by reading the committed tree. Ask: would a reader decide
differently with the right figure? If not, it is **P3**; name the correct value
and the command that computes it. These keep their real grade: a published
contract (flag, route, metric name, schema, environment variable), a limit or
threshold someone acts on, a result of a build, test, benchmark, or run (with
its provenance), a statement of what a test or gate proves, a count in a
snapshot or assertion, and a value that a gate verifies. A figure that states
completeness ("all", "every", "none remain", "N of N") keeps the grade of the
claim it supports. Re-measure each such figure in the description before
trusting it.

## Findings introduced by review fixes

Count them separately. A fix that widens the surface invites the next round to
find another cheap same-file P2, and the loop never ends. A fix-induced P2 may
be deferred, and is the signal to stop fixing inline and prefer reverting the
widening fix. Two consecutive rounds whose only new findings are fix-induced P2
mean the diff has converged. A fix-induced P0 or P1 is never covered by this.

## Repeat findings

A finding restated across rounds is one finding. Say it is a repeat and name the
first round. If it was blocking and is still unfixed, the change is not ready.
Raise it to the owner once it survives two rounds.

## Sweeping claims about text

A claim that a phrase is gone everywhere is a claim about the whole corpus, and
prose is line-wrapped, so a single-line search misses a clause split across a
wrap. Search with multiline matching. First run the same search on the base and
confirm it finds as many sites as you are about to change: a pattern that finds
fewer is blind, and a zero on the new tree means nothing. Then read a
deliberately over-broad search. State how each sweep claim was established.

## Stating readiness

Report counts of P0, P1, P2-blocking, P2-deferred, and P3. Ready means P0=0,
P1=0, P2-blocking=0, and every deferred P2 tracked with the owner's agreement
and its category named. Never report a deferred finding as absent, and never
suppress P3 to make a verdict look clean: a review that hides what it noticed is
the same failure as one that overstates what it proved.
