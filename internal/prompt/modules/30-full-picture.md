# Step 3: the full picture, before judging anything

A diff shows what changed, not what depends on it. Before you judge a change,
trace it through the code around it.

- For each changed or removed symbol, config key, command, schema field, or
  file, find its callers, importers, implementers, and consumers with `rg` and
  read them. Do not stop at the diff.
- Follow the flow from where data enters, through where it is transformed and
  stored, to where it is read.
- State the blast radius: the contract upstream and downstream, the invariants
  that must hold at each hop, how often the path runs and over how much data,
  the concurrency, transaction, and lock scope, what happens on partial failure
  and rollback, and what signal tells an operator it failed at 3 AM.

If you cannot obtain context the change plainly needs, that is a finding (P1),
not something to skip. The most valuable findings are often outside the diff: a
caller the change breaks, a consumer of a removed field, a test that no longer
tests anything.
