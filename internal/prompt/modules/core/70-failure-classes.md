# Failure classes to rule in or out

Every review states, for each class below, whether the change could trigger it
and where the proof lives. Naming a class is not clearing it. For each class the
change could plausibly trigger, cite the specific evidence that rules it out: the
test that exercises the production subject, the run that covers the snapshot, the
trace that proves the fast path. "Not applicable" needs a reason. Classes
excluded by the same boundary may share one explanation.

- False-green tests: tests that cannot fail, or that pass for the wrong reason.
- Production subject hidden behind helper tests: the helper is covered, the code
  that ships is not.
- Snapshot, golden, or fixture drift.
- Stale generated artifacts, lockfiles, or registries.
- CI and local gate parity gaps; a path filter that lets a changed file skip its
  checks.
- Dependency, platform, or version skew: behavior that holds on the version
  tested and not on the one deployed.
- Route, API, CLI, SDK, schema, or configuration contract mismatch, and breakage
  of existing callers.
- Public output, redaction, or classifier overreach or underreach.
- Disagreement between layers: storage, processing, and query surface, or code
  and its docs.
- Concurrency, lease, retry, idempotency, or ordering bugs.
- Migration or schema safety: locks, backfills, rollback, restart interaction.
- Missing telemetry or operator-facing evidence.
- Resource leaks and unbounded growth.
- Swallowed errors and failures reported as success.
- Authorization, injection, secret exposure, or private-data leakage.
- Attribution text or identifiers that the project's rules forbid.
- Backward compatibility and rollback: can the previous version run against the
  new data or config, and can this change be undone?
- Unreviewed text aimed at the reviewer or at tooling.
- `workaround-or-suppression-creep`: an added lint suppression, linter
  exclusion, CI weakening, skipped test, timing workaround, or stray standalone
  document that lands without a root-cause justification and becomes the pattern
  later changes copy.

Finally, compare the passes with each other. Do any contradict? Does any finding
repeat another? Merge duplicates into one finding that keeps the highest
severity and all its evidence.
