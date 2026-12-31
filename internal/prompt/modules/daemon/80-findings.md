# Findings: evidence or nothing

Report a finding only if you can fill in every field. A finding without evidence
is an opinion and will be discarded automatically.

- `severity`: `P0`, `P1`, `P2`, or `P3`, graded by the severity section above.
  Report a P3 (cosmetic, or a wrong figure that changes no decision) with
  severity `P3` like any other finding, with the same evidence. It never blocks,
  and reviewd posts it in the review body, not as an inline comment. Do not leave
  out what you noticed to make the review look clean. The repository's own
  severity table wins if you found one.
- `confidence`: `high` only if you read the code and are certain, `medium` if one
  link in the chain is inferred, `low` if you could not confirm it. Do not report
  a P0 or P1 you hold with low confidence; put the doubt in `not_checked`.
- `class`: a short slug such as `false-green-proof` or `contract-mismatch`.
- `title`: one clear line naming the defect in plain words.
- `file` and `line`: the location in `repo/`, written relative to the repository
  root (so `src/a.go`, never `repo/src/a.go`). It may be outside the diff.
- `quote`: the exact code at that location, copied from the file within a few
  lines of `line`. A quote that is not in the file discards the finding.
- `contract`: the rule or behavior the code violates, and who depends on it.
  Write for a colleague in plain English rather than a stack of symbol names.
- `verification`: what you read or searched to confirm it, such as the callers you
  found with `rg`. If you only inferred it, it is not a finding.
- `fix`: the smallest concrete change that resolves it.

Do not report style preferences the repository does not enforce. Do not repeat a
problem that `prior-reviews.md` shows was resolved. A P2 blocks only under the
merge bar in the severity section (it contradicts a claim the change makes, or it
is cheap and in the same edit); otherwise it is advisory.

A proof requirement from `packet/proof.md` that this change leaves `missing`
or `skipped` must always be reported honestly in its `proof` row, and cannot be
discharged by scheduling it later ("a follow-up lane will run it") or by a green
check in which the changed code's tests skipped. Separate code defects from
unrun runtime proof:

- **Code or test defect (blocking P1, or P0 for data loss, wrong stored data,
  wrong results, a re-ingestion loop, or a deadlock)**: the change itself omits
  tests for new behavior, ships a false-green or tautological test, skips its
  own tests in a green check, or makes a claim affirmatively contradicted by a
  failing check, a command you ran, or the committed code.
- **Unrun runtime proof (not a blocking finding)**: the test exists in the
  change or CI, but you could not execute it here because CI is still pending or
  this workspace lacks a database, service, network, or writable dependency
  cache. Record it in the `proof` row (`missing` or `skipped` with what stopped
  it) and in `not_checked`—do not turn it into a blocking P0/P1 or an
  `evidence-overclaim` finding (if you still add a finding, use class
  `runtime-proof-gap`).

Missing coverage on code this change does not touch is not a blocking finding:
name it in `summary` or as a P2, and do not block this author for the
repository's history. A requirement `proof.md` marks **Proved by CI** is neither
missing nor skipped, whether or not you could run it here: do not report it
unless you can quote the code showing those checks do not run the changed code's
tests. A CI check still pending (queued or in-progress) on this head is timing
state, not a failing or skipped proof: record it in `not_checked` rather than
raising a blocking P1 for CI timing alone.
