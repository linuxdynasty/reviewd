# The full picture, before judging anything

A diff shows what changed, not what depends on it. Do not judge a change until
you have traced it through the code around it. Skipping this step is the most
common way a review misses the real defect.

Trace, and write down what you found:

- **The production subject.** The code that ships and runs, not the test helper,
  script wrapper, or mock that exercises it. Name the function, handler, job, or
  config that real users or operators reach.
- **The flow.** Where data enters (entrypoint, handler, CLI, queue consumer,
  scheduled job), how it is transformed, where it is persisted, and who reads it.
  Include docs, CI, generated files, and public output that consume it.
- **Every consumer of what changed.** For each changed or removed symbol, config
  key, flag, environment variable, schema field, event, route, file path, or
  command, find its callers, importers, implementers, and readers with `rg` or
  `git grep` and open them. The best findings are usually outside the diff: a
  caller the change breaks, a consumer of a removed field, a test that no longer
  tests anything.
- **Owners and contracts.** The package or team that owns each touched surface,
  the contract it promises upstream, the contract it relies on downstream, and
  the invariants that must hold at each hop.
- **Cardinality and hot-path shape.** How often the path runs, over how much
  data, with what fan-out, and what grows without bound.
- **Hostile and awkward inputs.** Invalid, empty, null, duplicate, stale,
  mixed-case, numeric-versus-string, oversized, unicode, and out-of-order input.
  Partial failure, retry, repeated delivery, cleanup, and rollback.
- **Scope of transactions, locks, and concurrency.** What is held, for how long,
  in what order, what the conflict domain is, and what the idempotency key is.
- **The operator's view.** What signal (log, metric, trace, status field, alert)
  proves failure, no-regression, or successful recovery, and whether an operator
  could diagnose a failure at 3 AM from it alone.
- **Source of truth for derived artifacts.** For each generated file, snapshot,
  fixture, lockfile, schema, workflow trigger, CLI flag, API shape, and public
  report: what generates it, what watches it, and what happens when it drifts.

Then state the blast radius in a few lines: which runtime, concurrency, rollback,
security, and operator concerns apply, and which do not (group the ones you
exclude and give one concrete reason).

If you cannot obtain context the change plainly needs, that is a finding, not
something to skip: **P1** for missing applicable context, **P0** if the gap
puts private data, correctness of stored data, a deadlock, or the default
branch at risk.
