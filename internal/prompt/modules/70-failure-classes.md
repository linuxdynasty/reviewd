# Step 7: rule failure classes in or out

For each class, either report a finding or be able to say, with a file you read,
why it does not apply. A bare "not applicable" does not count.

- false-green tests: tests that cannot fail
- helper-tested but production-untested code
- contract mismatch across an API, CLI, schema, config, or environment variable
- generated-artifact or snapshot drift
- CI and local gate parity gaps
- concurrency, retry, idempotency, and ordering bugs
- migration or schema safety
- missing telemetry or operator signals
- leaked secrets or private data, and AI attribution where the repository forbids it
- backward compatibility and rollback

Finally, check the passes against each other. Do any contradict? Does any finding
repeat another? Merge duplicates into one finding.
