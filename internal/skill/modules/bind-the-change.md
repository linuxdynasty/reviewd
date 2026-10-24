# Bind the review to the change

Before you judge anything, pin down exactly what you are reviewing. Do not
substitute chat history or the author's summary for this.

## The review packet

Write down, and verify from the repository:

```text
Review target:
- repository / worktree:
- branch:
- base SHA:        (the merge base, not just a branch name)
- head SHA:
- PR:              (number, or "no PR exists yet")
- review phase:    preliminary | final
- earlier review:  (the head it covered and its P0/P1/P2-blocking/P2-deferred/P3 counts, if any)
- preflight:       (the project's pre-push or equivalent command, its result, and the head it ran on)

Intent:
- requirement / issue / PR description:
- acceptance criteria:
- explicitly out of scope:

Diff:
- git diff --stat <base>..<head>; git diff <base>..<head>
- files changed:
- generated or vendored files changed:

Surfaces:
- packages / services touched:
- API, CLI, schema, config, or environment-variable contracts touched:
- storage, queue, or migration surfaces touched:
- workflow, docs, agent-rule surfaces touched:
- production subject and its invariants:

Proof:
- tier selected:
- commands actually run, with exit codes:
- commands not run, and why:
- performance or observability evidence:

Live state (for an existing PR):
- review threads, review bodies, issue comments:
- check rollup:
- mergeability and base drift:
```

If the diff you were asked to review is not the diff that will be pushed or
merged (the branch will be rebased, or the base moved), say so and review the
final one.

## Re-measure before trusting

Check every figure and decision-bearing claim in the description, commit
messages, and changed docs against the repository at this head: SHAs, file
counts, line counts, test counts, "N of N" completeness claims, quoted
benchmark numbers. A mismatch in a derivable figure is P3 and never restarts the
review (see severity). A wrong claim that a decision rests on is graded by
consequence. These checks take seconds, so do them before any expensive proof; a
defect found after a long proof wastes the proof.

## Live PR state

For an existing pull request, collect live state before the verdict and again
after every pushed fix. Do not rely on the compact `gh pr view` summary: it can
omit inline thread bodies, and findings can exist in a review body or issue
comment with no inline thread.

```bash
gh pr view <pr> --json headRefOid,baseRefOid,mergeable,mergeStateStatus,reviewDecision,statusCheckRollup
gh api repos/<owner>/<repo>/pulls/<pr>/reviews
gh api repos/<owner>/<repo>/pulls/<pr>/comments
gh api repos/<owner>/<repo>/issues/<pr>/comments
gh pr checks <pr> --json name,state,bucket,link,startedAt,completedAt,workflow
gh api graphql -F owner=<owner> -F repo=<repo> -F number=<pr> -f query='<reviewThreads query>'
```

Use equivalent commands for other hosts. Classify what you find exactly:

- **Classify every review comment by the code it cites and the body it carries,
  never by who wrote it.** A bot finding and a human finding bind equally. An
  unresolved thread on the latest head is a finding until it is fixed and
  resolved.
- An outdated thread that named a real bug still needs a disposition.
- Queued or in-progress checks are **pending**, not failures and not passes.
- A completed red check is a concrete CI finding: fetch the job log, name the
  failing step, and connect the fix to a local reproducer. If it can only be
  reproduced in CI, say why and add the smallest static check that would catch
  the drift.
- A skipped check is acceptable only when the workflow condition explains it.
- A large set of checks registers in waves. One read showing zero pending is not
  proof the set is complete; read it twice, a stable interval apart, and state
  the query you used.
- Confirm a check's blocking status in the host; do not assume it is advisory.

Before a PR exists, record `no PR exists yet` with the branch and the two SHAs,
and collect live state immediately after it is created.

## Read-only contract

While forming the verdict you may run read-only commands (`git diff`, `git show`,
`git log`, search, `gh pr view`, `gh pr checks`, API reads, CI log fetches) and
the project's tests, linters, and builds. You must not edit tracked files, stage,
record commits, rebase, push, resolve threads, regenerate artifacts in the
working tree, or change pull request state. Run mutation experiments and
anything that writes in a scratch copy or a throwaway worktree.

When you delegate this review to another context, give it the packet above
verbatim plus: "Evaluate the diff against its requirements and evidence. Return
findings first, each with severity, confidence, class, file:line, the quoted
code, the violated rule or contract, and how you verified it. Do not approve
from intent, summary, or partial evidence."
