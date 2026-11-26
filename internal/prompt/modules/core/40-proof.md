# Proof tiers, and what counts as evidence

## Choose the tiers the surfaces require

Select every tier whose evidence is needed to cover the in-scope claims, one
set per touched surface, and say why. A change can owe several tiers at once
(a queue rewrite owes unit, race, live-database contention, and scaled proof
together); satisfying one does not discharge another. A weaker test cannot
stand in for a stronger tier that the change needs. When the review packet
lists computed proof requirements, they are the floor, not a menu: account
for each with evidence, or grade its absence below.

| Tier | Use when |
| --- | --- |
| Unit or static | Documentation, pure logic, parser-local behavior, string construction, or small contract code with no stored data or runtime coupling. Changes to instructions or process text still need a semantic read of the instructions, not only a build. |
| Integration against real dependencies | Correctness depends on real database, queue, filesystem, network, or third-party behavior: dialect support, schema and index behavior, planner choices, or exact emitted queries. |
| Contract, golden, snapshot, or replay | Deterministic output, API and response shape, serialization, or cross-version compatibility is covered by committed inputs and assertions that would fail on the bug. Name the assertions that would fail. |
| Scaled or performance | A small case may be correct while cardinality, fan-out, queue depth, batching, memory, or p95 and p99 latency can fail. |
| End-to-end or deployed | Startup and restart behavior, real credentials, cross-service interaction, image or runtime version drift, resource attribution, or terminal-state guarantees are load-bearing. |

A wrong tier is **P1**. It is **P0** if the gap could ship wrong stored data,
wrong results, or leak private data.

Pressure scenarios to tell apart:

- A fix for a timeout in a write or delete path is not proven by a normal
  functional test; it needs the integration or scaled tier that exposes the
  timeout budget.
- A long-running job or pipeline stage can look correct in a replay while being
  too slow or too memory-hungry; latency and resource claims need the scaled tier.
- A parser or decoder regression is not covered by a test that replays output
  after the parse; the test must exercise the broken parse path.
- Startup, bootstrap, and schema-restart waits need fault injection or a real
  restart, not ordinary replay.
- A dependency or optimizer upgrade can keep functional tests green while
  changing performance, startup, and plan shape; those need their own proof.

## What counts as evidence

- **A test guards only what it pins.** For each new assertion on text or a
  pattern, ask whether an edit to the part it does not match (a clause appended
  to the end, a branch added, a value changed after the match) would still pass.
  Patterns that are not anchored, and counts that check "at least one", are the
  usual holes.

- **A description of a mechanism is not proof.** "This should be faster because
  it uses an index" is a claim. A measurement is proof.
- **A bug fix needs a regression test that fails before the fix** and passes
  after. If it would pass without the fix, it is a false-green test.
- **A performance claim needs a before and after** on the same corpus, input
  shape, topology, and start and end events, with exact figures. Totals that are
  not comparable must be labeled as such. A single fast sample is not a result.
- **A refactor needs proof that the existing contract holds**, not that the new
  code runs.
- **Exit codes must be captured directly.** `cmd; echo $?` is evidence;
  `cmd | tail; echo $?` reports the exit status of `tail`. A claim that a command
  passed needs the real status of that command.
- **Evidence must postdate the last edit.** A green run from before the final
  change proves nothing about the final change.
- **An expected value copied from the code is a tautology.** A test or
  differential whose expected side is hand-frozen, or derived from the
  implementation under test, can pass unconditionally. Derive expectations from
  an independent source.
- **A check that depends on a credential, database, or service and silently
  skips in CI** needs a hermetic structural guard that runs everywhere.
- **Flaky or timing-based proof** is not proof from one passing sample. State the
  number of runs, and what makes the result stable.

## A new or tightened gate needs a seeded violation

A green run does not show a check works, because it also goes green when the
check never fires. For every new or tightened gate, validator, linter rule,
guard, or assertion, require a RED/GREEN pair: plant the exact violation the
check exists to catch, show it fails, then show it passes on the clean tree. A
guard proven only by a comment describing what it checks, or by a test built
from a copy of its own data or implementation, is a tautological guard and a
**P1** false-green. This is one of the most recurring defect classes in review.

## The mutation challenge

For every new or changed test, ask: what single change to the production code
should make this test fail? Name it. Where you can run code, make that change in
a scratch copy (never the working tree), run the test, and record whether it
failed. A test that survives the mutation does not guard that behavior. A
mutant that survives usually means a missing assertion, an assertion on the
wrong value, or dead code. Report the mutations you tried and their results.
Where you could not run code, do the part you can by tracing which assertion
the mutation would break, and list the mutation as NOT_CHECKED with what stopped
you.
