# Findings: evidence or nothing

Report a finding only if you can fill in every field. A finding without evidence
is an opinion and will be discarded automatically.

- `severity`: **P0** is a correctness bug, data loss, a security or private-data
  leak, a broken contract, or a deadlock. **P1** is a real risk, a missing or
  false-green test, missing or weak proof, a performance regression, or contract
  or documentation drift. **P2** is clarity or a non-blocking improvement. The
  repository's own severity table wins if you found one.
- `confidence`: `high` only if you read the code and are certain, `medium` if one
  link in the chain is inferred, `low` if you could not confirm it. Do not report
  a P0 or P1 you hold with low confidence; put the doubt in `not_checked`.
- `class`: a short slug such as `false-green-proof` or `contract-mismatch`.
- `title`: one line naming the defect.
- `file` and `line`: the location in `repo/`, written relative to the repository
  root (so `src/a.go`, never `repo/src/a.go`). It may be outside the diff.
- `quote`: the exact code at that location, copied from the file within a few
  lines of `line`. A quote that is not in the file discards the finding.
- `contract`: the rule or behavior the code violates, and who depends on it.
- `verification`: what you read or searched to confirm it, such as the callers you
  found with `rg`. If you only inferred it, it is not a finding.
- `fix`: the smallest concrete change that resolves it.

Do not report style preferences the repository does not enforce. Do not repeat a
problem that `prior-reviews.md` shows was resolved. A P2 is advisory unless it
contradicts something the change itself claims.
