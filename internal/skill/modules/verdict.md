# Findings and the verdict

## The finding record

Every finding carries all of these. If you cannot fill one in, it is not yet a
finding; ask the question or list it as NOT_CHECKED.

- **pass**: 0, 1, 2, 3, or 4.
- **class**: a hostile-read class, or `correctness`, `performance`,
  `concurrency`, `security`, `docs`, `workflow`.
- **severity**: P0, P1, P2, or P3, graded as in the severity reference.
- **confidence**: `high` only if you read the code and are certain; `medium` if
  one link in the chain is inferred; `low` if you could not confirm it. Do not
  report a P0 or P1 you hold with low confidence; say what would confirm it.
- **disposition**: `fixed`, `not-a-bug-with-evidence`,
  `deferred-to-linked-follow-up`, or `blocked`.
- **location**: `file:line`, or the exact evidence location. It may be outside
  the diff.
- **quote**: the code at that location, copied from the file.
- **contract**: the rule, requirement, or proof tier it violates, and who depends
  on it.
- **verification**: what you read, searched, or ran to confirm it, with the
  command and its exit status.
- **fix**: the smallest concrete change that resolves it, and the check that
  would close it.

Keep every finding's identity, severity, confidence, disposition, evidence, and
closing verification across rounds. A finding restated in a later round is the
same finding.

## Hard blocks

The verdict is **blocked** when any of these is true:

- The base and head are not the final rebased diff that will be pushed or merged.
- The full-picture step is incomplete for a touched production surface.
- The proof tier is missing, wrong, or not actually run for in-scope behavior.
- An applicable adversarial probe was skipped, or checked only a helper rather
  than the production subject.
- Any P0 or P1 finding, or any blocking P2, remains unresolved. A deferred P2 is
  tracked with the owner's agreement, names its severity category, and is never
  silently dropped.
- Generated artifacts changed without proof of their source of truth.
- Public text contains private data, credentials, internal identifiers, or
  attribution that the project forbids.
- Review comments on the latest head are unresolved.
- CI or check evidence does not match the changed surface, or an existing PR has
  no live check snapshot taken after its last push or rebase.

## Report

Findings first, then the evidence. Scale the prose to the change: a compact
report may group clean passes and inapplicable surfaces, but it records all of
the following. Do not manufacture findings to fill the template.

```text
Hostile review verdict: self-review | separate-review
Base/head: <base>..<head>          PR: <number | no PR exists yet>
Project rules and skills loaded: <files and skills, or none found>
Reviewer mode: read-only | self-review (state the limitation)

Proof tier: <one tier>. Why it is sufficient: <rationale>

Proof already established:
- <facts shown by the current diff, tests, and checks; evidence only>

Full picture:
- flow traced:
- owners and upstream/downstream contracts:
- cardinality and hot path:
- edge, concurrency, and rollback model:
- operator evidence:

Pass 0 scope and diff integrity:      findings or "none, because ..."
Pass 1 correctness and truth:         findings or "none, because ..."
Pass 2 performance and data shape:    findings or "none, because ..."
Pass 3 reliability, security, workflow: findings or "none, because ..."
Pass 4 hostile read:                  findings or "none, because ..."

Cross-pass comparison:
- contradictions and repeated findings:
- failure classes checked, and the evidence that rules each out:
- hostile-read classes checked:
- adversarial probes run:
- generated artifacts checked:
- secrets / private data / forbidden attribution scan:
- mutation challenge: <mutations tried and results, or NOT_CHECKED>
- live review threads and check rollup checked (with timestamp), or no PR yet

Not checked: <each check you attempted and could not do: the check, the exact error or missing capability, and what you did instead>

Disposition counts: P0=<n> P1=<n> P2-blocking=<n> P2-deferred=<n> P3=<n>
(count findings introduced by review fixes separately)

Verification evidence inspected: <commands run and their exit statuses>

Ready to push / open a PR / merge: yes | no
Latest live-state timestamp:
This verdict becomes stale if: <the base, head, tree, PR text, review state, or
check state changes>
```

## Consistency check before you send it

Recompute readiness from your own counts. Any P0, P1, or blocking P2 means **not
ready**; any hard block means **blocked**. A verdict that counts a blocking P2
and still says "ready" contradicts itself, and the reader will trust the word
"ready". Also confirm that every finding in the report appears in the counts,
that the counts match the findings listed, and that each NOT_CHECKED item is not
also claimed as checked elsewhere.

Never report a deferred finding as absent. Never claim readiness while any hard
block holds. A review that finds only P3 is a clean review, and it still lists
the P3 findings.
