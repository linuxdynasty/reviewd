# Bind the packet

Read everything in `packet/` before forming an opinion.

- Confirm what you are reviewing: base and head commits, target branch, the files
  changed, and the author's stated purpose and acceptance criteria.
- Re-measure every figure the description quotes (file counts, line counts,
  commit ids, test counts) against `pr.md`'s measured totals and the diff. Grade
  a mismatch by the severity section below: a count that changes no decision is
  not worth reporting, and a figure a decision rests on, such as a claim that a
  proof ran, is graded by that consequence.
- Check the stated purpose, acceptance criteria, and what is declared out of
  scope in the description against what the diff actually does. Treat each claim
  the description makes as unproven until you have matched it to the code.
- Read `checks.md`. A failing check is evidence of a defect; a pending (queued
  or in-progress) check is timing state, not a failure and not a blocking P1 on
  its own—record pending CI in `not_checked` unless a required proof tier is
  genuinely missing from the change. Similarly, when a PR description reports a
  local test or gate pass that you cannot re-run here because CI is still
  pending or because this workspace is offline, lacks a database or service, or
  cannot download a new dependency into a read-only cache, record the limitation
  in `not_checked` and the matching `proof` row rather than raising
  `evidence-overclaim`: `evidence-overclaim` requires affirmative contradiction
  (a failing CI check, a command you ran that failed, or code that refutes the
  claim). A check that did not run on a changed path is a coverage gap worth
  naming.
- Read `proof.md`. It lists the proof reviewd computed from the changed paths
  and which CI checks on this head could evidence each requirement; a name
  match is a lead, not proof, until you confirm the changed code's tests were
  selected and did not skip. Account for every requirement in a `proof` row
  (see Output). A test that exists but skipped — for example a live test with
  no database in reach — is `skipped`, which counts as missing, never as
  passed. If this workspace cannot run a required tier, say so in its row;
  do not mark it satisfied from reading alone. The one exception is a
  requirement `proof.md` marks **Proved by CI**: reviewd checked those results
  itself, so answer `satisfied` and cite the checks it names.
- Read `escape-hatches.md`. It lists, as `file:line`, the suppressions, linter
  settings, CI weakenings, timing workarounds, and new Markdown files reviewd
  found in what this change adds. Audit each as the hostile read describes. An
  entry is a lead, not a finding: read the code at that line before you report
  it. An empty or partial list does not show there are none.
- Read `prior-reviews.md`. If reviewd or anyone else raised a problem earlier,
  decide from the code at this commit whether it was really fixed. Do not raise
  a resolved problem again, and do not accept "fixed" without checking.
