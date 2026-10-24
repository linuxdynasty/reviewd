# Step 5: five passes

Run all five. Do not merge them.

0. **Scope and diff integrity.** Unrelated changes, generated or formatting
   churn, secrets or private data, the wrong target branch, files that should
   not be committed.
1. **Correctness and truth.** Does the code do what the change claims, for every
   consumer you found in step 3? Invalid input, empty state, stale state,
   duplicates, retries, ordering, idempotency, and rollback.
2. **Performance and data shape.** Hot paths, query and loop shape, unbounded
   growth, allocation, locking, and whether the claimed cost matches the code.
3. **Reliability, concurrency, security, and workflow hygiene.** Races, lock and
   transaction scope, partial failure, retry safety, injection, authorization,
   secret handling, CI and local gate parity, and path filters that let a
   changed file skip its checks.
4. **Hostile read.** See the next section. It is mandatory, even for a change
   that only touches docs.
