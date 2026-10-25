# Surface-specific checks

Read the parts that match the change. Missing applicable proof is a finding.

## Correctness of data and results

- Trace raw input to stored data to every reader, and check they agree. A fix at
  one layer that another layer contradicts is not a fix.
- For classification, matching, ranking, or inference code: positive, negative,
  and ambiguous cases, and what happens on ambiguity (silent guess, or an
  explicit unknown).
- For claims that a capability, feature, or guarantee exists: attack the
  false-green shapes. Blank or whitespace-only references, unknown identifiers,
  stale maturity labels, stale line or count anchors, proof entries that no
  longer match the catalog rows they back, and a docs-only check that passes
  while the live path fails.
- Lockstep surfaces: when an API, schema, CLI, or SDK changes, the spec,
  handlers, tests, docs, examples, and client code all change together.

## Performance and storage shape

- Hot-path queries and writes: indexes and constraints for every branch of
  every alternative the query can take (an unindexed alternative can flip the
  whole plan to a scan), unbounded scans, late limits, broad OR, a function
  around an indexed column, optional joins that multiply rows, missing ordering,
  payload size, plan-cache churn from query text that varies.
- Queue and batch pressure: batch size, worker counts, write budgets, and
  backlog behavior.
- Required measurement markers where the project asks for them (performance
  evidence, no-regression evidence, observability evidence).
- A rewrite of a claim, lock, lease, or queue path needs a **concurrency proof**
  (contention, re-check after lock, lease safety), not only a proof that it
  returns the same rows. A row-set differential drops the lock and cannot catch
  a stolen lease.
- A timing proof must run the **built artifact against the real worst-case
  backlog**, not a small-N plan: a small plan can hide a missing materialization
  or a quadratic residual.
- A differential whose expected query is frozen by hand drifts; derive it from
  the shipped constant and add a hermetic guard that the two share a prefix.
- A proof that needs a database or credential and skips in CI needs a hermetic
  in-CI structural guard.

## Schema, migrations, and startup

- Schema changes run first on startup, are idempotent, and are not reissued
  against a populated store in a way that blocks a restart behind a long read.
- A migration number or version may collide with another open change; check
  other open branches.
- Applied migrations are never edited; later changes go in a new one.
- Backfills: size, batching, lock behavior, and what the old code does while the
  backfill runs.

## Telemetry

- A runtime change has operator-facing signals: counters or logs for the new
  decision points, an error path that is visible, and a way to tell success from
  silent no-op. If the change adds none, it states why.
