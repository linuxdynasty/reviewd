# Adversarial probes

Apply every probe whose surface the change touches. Each probe must be run
against the production subject, not a helper. If a probe applies and you cannot
run it, say so in the report as NOT_CHECKED, name what stopped you (the exact
error or the missing capability), and say what you checked in its place. Run every
probe you are able to run. Do not list a probe as not checked when you did not
try it.

| Surface | Required probe |
| --- | --- |
| Workflow, CI, or gate configuration | Compare every changed path filter, called script, fixture, manifest reference, and generated artifact against the trigger that runs the gate. Show that a change to each referenced input actually selects the intended gate, and that a gate cannot go green by being skipped. |
| CLI, API, RPC, or SDK contract | Run, or statically validate, the exact advertised argv, flag, route, schema, response shape, status code, and output mode. A test of the path alone is not enough. Check backward compatibility for existing callers and consumers of the old shape. |
| Public output, report, or redaction | Try strings, numbers, mixed case, nested scalars, URLs, hostnames, account-like IDs, and unrelated metadata that must not be classified as the secret or evidence in question. |
| Hot table, migration, or schema change | Prove first and repeated application on a populated realistic store, lock behavior and duration, concurrency mode, rollback and retry behavior, and interaction with restart and bootstrap. Check internal or index-backed row counts, not just that the statement ran. `IF NOT EXISTS` or an unchanged row count is not evidence of idempotency. |
| Performance or query path | Compare before and after on the same input shape, include cardinality, a plan or trace or p95 figure, and name the stop threshold. Ask for the worst case, not the average. |
| Live or integration test harness | Prove cleanup runs before resources close, failures are not swallowed, fixtures are isolated, and a rerun cannot leave durable state that changes the next result. |
| Generated file, snapshot, golden, cassette, or manifest | Prove the regeneration path, what watches it, how stale entries are deleted, and that a consumer reads back the regenerated form. |
| Queue, worker, retry, or concurrent write | Prove the idempotency key, the conflict domain, lock or claim ordering, behavior on duplicate delivery, retry scope, dead-letter handling, and the effect of contention on throughput. |
| Dependency, lockfile, or build change | Check each new or bumped dependency: why it is needed, who maintains it, its license, install-time scripts, transitive additions, and whether the lockfile matches the manifest. Pin, do not float. |
| Configuration, environment variable, or feature flag | Check the default, what happens when it is unset or malformed, whether the default is safe for existing deployments, and whether it is documented and registered wherever the project registers such things. |
| Authentication, authorization, or input handling | See the security and abuse checklist. Walk the change as an unauthenticated caller, as a low-privilege caller, and as a caller crafting hostile input. |
| Error handling and retries | Look for swallowed errors, retries of non-idempotent operations, retries without backoff or cap, and an error path that reports success. |
| Time, locale, and numeric handling | Check time zones, daylight-saving boundaries, clock skew, locale-dependent parsing, integer overflow or truncation, floating-point comparison, and sort order. |
