# Rebases and stale reviews

A verdict is about one exact base and head. Anything that changes them can make
the verdict wrong without anyone noticing, so decide how much to re-review
from evidence, not from a feeling that the change is small.

## What invalidates a verdict

A changed base, head, tree, worktree, submodule, or any edit to the pull request
title or description (the claims), the review packet, or the verdict itself. A
review of the old head says nothing about the new one. Amending, rebasing,
squashing, and force-pushing all change the head.

## After a rebase

If the project defines its own rule for reviewing a rebase, follow that. Without
one, take the first row that matches:

| # | Case | Action |
| --- | --- | --- |
| 1 | No clean prior verdict for the old head (none, blocked, or for a different SHA or branch) | Full review. |
| 2 | An open finding, with or without conflicts | Full review. |
| 3 | The rebase added a commit, and every other commit is unchanged or a conflict resolution you read | Review the added commit against the whole diff, plus every conflict resolution. |
| 4 | Conflicts, no open finding, and every other commit is `=` in the range-diff | Re-review each conflict resolution against the new base. |
| 5 | No open finding, but a commit changed, was dropped, reordered, or reworded beyond its conflict resolutions, or the cumulative patch id changed (with or without conflicts) | Full review. |
| 6 | No conflicts, no open finding, every commit identical, cumulative patch id equal | No new review; record why, and run the project's checks on the new head first. |

**A clean prior verdict** is a verdict for the old head with P0=0, P1=0, and no
blocking P2. Name the file or comment that holds it.

**An open finding** is an unresolved review thread, a finding in a review body
or issue comment with no disposition, or a required check that completed red. A
cancelled or timed-out job did not complete red; it is not an open finding and
not a pass.

**The identical-commits test** has two parts, and both must hold:

1. `git range-diff <old-base>..<old-head> <new-base>..<new-head>` prints every
   commit as `=` and the counts match. It compares each commit's message and
   diff, so a squash, a reworded message, or an added closing keyword shows as
   `!`. A base edit within a few lines of a hunk changes its context and also
   shows as `!`.
2. `git diff <base>..HEAD | git patch-id --stable` is equal before and after.
   This is a second test on the cumulative diff. It is blind to whitespace and
   to messages, so it never replaces the first.

**A reversion scan** guards against a rebase that silently drops or reverts a
line the new base added: read every file both sides touched (the intersection
of the two sorted file lists), and confirm no hunk reverts a line the new base
added. The scan is textual. A semantic collision with no shared hunk shows only
in building and testing the merged tree, so run the project's build and tests on
the rebased head.

A scoped review claims only the scope it read (the resolution hunks or the added
commit) and names what it did not review. It never claims the old commits. It
must read every range-diff entry that is not `=` (`!`, `>`, `<`), including
dropped commits and message changes; review how each resolution interacts with
the new base commits; re-read the title and description claims; and rerun the
proof the rebase can affect. Record the old and new base and head SHAs, the
range-diff, the patch id before and after, where each source of open findings
was checked, the reversion scan result, and the proof commands with exit codes.
A row 6 waiver records the same fields.

## Before you push

- Re-read the pull request title and description against the final diff.
- Rerun the proof the rebase can affect and capture exit codes directly.
- Make no edit between the last verification and the push. An edit after the
  review voids it.
- A gate can be red on the new base itself. Reproduce it on the bare base before
  you attribute it to the change.

## After you push

CI is the blocking authority once pushed. A large check set registers in waves,
so one read with zero pending is not enough: read the full set twice, a stable
interval apart, with the same query, and state it. Reconcile the review-thread
API with what the host displays before declaring threads clear.
