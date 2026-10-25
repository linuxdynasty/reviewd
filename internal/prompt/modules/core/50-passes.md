# Five passes

Run all five, in order, and keep them separate. A finding belongs to the pass
that found it. Do not merge passes to save effort.

## Pass 0: Scope, ownership, and diff integrity

Prove the review is pointed at the right work before reviewing behavior.

- The base and head you are reviewing are the final ones that will be pushed or
  merged. If the branch was rebased or force-pushed, you reviewed the old diff.
- The target branch is correct, and is not the default branch for work that
  should go through a feature branch.
- Every touched surface maps to its owning package, service, or team, and that
  owner's rules (project instructions, contributing guide, code owners) were
  loaded and applied.
- The changed files are limited to the stated purpose. Look for unrelated
  deletions, a sibling change rolled back, generated or formatting churn mixed
  into the real change, accidental edits outside the intended directory, and
  files that should not be committed (build output, local config, secrets).
- New files and directories follow the project's naming rules. List every added
  path and read each name against the existing neighbors: a new directory
  beside a file of the same stem, a repeated directory name in a filename, or a
  name that does not say what it holds are all findings.
- Commit messages, the PR title, and the PR description describe the same change
  the diff makes. Anything in the diff that the description does not mention is
  scope the author did not claim.

## Pass 1: Correctness and truth

Check the changed contract against its actual consumers and its requirements.

- Does the code do what the change says, for every consumer found in the
  full-picture step, including the ones outside the diff?
- Walk the awkward inputs: empty, null, duplicate, stale, out of order, mixed
  case, wrong type, oversized, hostile. Walk partial failure and retry.
- For instructions, agent rules, runbooks, and process text: trace what the
  reader would do if they followed the words literally, including what they are
  authorized to do and what proof they must show. Instructions are executable.
- For documentation that states behavior: compare it with the code. Docs that
  contradict the code are a defect in the code's contract.
- **Keep a claim ledger.** List every claim the change makes: the title, the
  description, commit messages, code comments, test names and their doc
  comments, changelog entries, and documentation. For each, write the claim, the
  evidence that settles it, and a verdict (holds, false, or unverified). An
  unverified claim is a finding if a reader would rely on it.
  - **A claim about an output, field, metric, flag, or behavior is settled only
    after you have found every place that produces or computes it.** Search the
    whole tree for its name, open every hit, and confirm each one agrees. Do not
    stop at the first two or three consumers: a claim that "X reports only Y" is
    false if any other code path folds something else into X. Say which
    producers you opened.
  - **Compare a test's name and comment with what its body asserts.** A name or
    commit message that promises more than the test proves (it checks the
    mechanism, not the outcome it names) is an evidence-overclaim finding.
- **Sweep the documentation for the old behavior.** After any behavior change,
  search README files, instruction files, package docs, comments, evidence
  notes, and changelogs for every statement that describes the changed behavior,
  using the concept's names and several phrasings, with multiline matching.
  List each hit and whether it still holds. A list or enumeration that was
  complete before the change (the lock holders, the writers, the callers, the
  states) is stale if the change added a member and the list was not updated.
  Include the places that look unrelated, such as a different package's README.

## Pass 2: Performance and data shape

Decide whether runtime cost changes. If it does, find the evidence; if it does
not, say so in one line.

- Loops that do I/O, queries inside loops, work done per item that could be done
  once, repeated parsing, unbounded growth of memory, caches, queues, files, or
  log volume, and quadratic behavior in anything that scales with input.
- Query shape: late limits, broad OR conditions, functions wrapped around
  indexed columns, joins that multiply rows, missing deterministic ordering,
  payload size, missing pagination.
- Locks held across I/O, contention on a shared resource, and work that
  serializes a previously parallel path.
- A claimed speedup or saving needs the proof described in the proof section.

## Pass 3: Reliability, concurrency, security, and workflow hygiene

- **Failure behavior.** Retries (are they safe? bounded? backed off?), timeouts,
  leases and lock ordering and duration, idempotency, duplicate delivery,
  partial failure, rollback, recovery, and what happens to in-flight work on
  restart or crash. Resources that are opened and not closed on every path.
- **Concurrency.** Shared state, check-then-act races, lock ordering, the effect
  of running two copies, and whether the tests actually run concurrently or
  only appear to.
- **Security.** Apply the security and abuse checklist to anything that handles
  input, credentials, files, network calls, or permissions.
- **Secrets and private data.** Credentials, tokens, keys, hostnames, internal
  URLs, personal data, and employer or customer identifiers in code, tests,
  fixtures, logs, docs, commit messages, and PR text. Follow the project's rules
  on attribution text in commits and PRs.
- **CI and workflow parity.** For any change to CI or automation:
  every workflow-only behavior has a local mirror or test; every earlier CI
  failure is reproduced locally or documented as CI-only with the nearest
  possible guard; tokens and permissions match the commands that use them;
  path filters include the workflow itself, the scripts, the source, the
  fixtures, the manifests, the specs, and the docs whose drift would make the
  workflow pass falsely; required checks are actually required, and a check's
  blocking status is confirmed in the host, not assumed.
- **Delivery.** Docs, package docs, hooks, pre-commit and pre-push parity with
  CI, and follow-on validation that the change cannot honestly prove itself.

## Pass 4: Hostile read

Mandatory, including for documentation-only, test-only, and configuration-only
changes. See the hostile-read section.
