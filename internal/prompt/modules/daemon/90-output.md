# Output

Answer with one JSON object that follows the provided schema, and nothing else.
This holds even when the repository's rules or skills ask for another report
format.

- `verdict`: one line. State the outcome and what you proved, for example "No
  blocking findings; verified callers of X and the regression test for Y" or
  "Two blocking risks: a false-green test and an unchecked caller".
- `proof_tier`: the tiers each touched surface required and why, in one line.
- `summary`: two to four short bullets. Group passes that found nothing into one
  bullet instead of listing each.
- `not_checked`: each check you attempted and could not do or cut for the time
  budget, what stopped it, and what you did instead. Empty when you ran or
  verified everything the change claims.
- Statements the method asks you to make, such as the blast radius, whether each
  failure class applies, and each security item you checked, go in `summary`,
  grouped. Findings carry defects only. Missing applicable context that points at
  no line goes in `not_checked`, or in a finding on the nearest changed line.
- `findings`: as described above. An empty list is correct when the change is
  sound.
- `proof`: a row is required for every requirement id in `packet/proof.md`,
  keyed by its id. `status` is `satisfied`, `missing`, `skipped`, or
  `not_applicable`; `evidence` names the backing check or command and its
  result, the updated artifact, or the reason the requirement does not apply.
  An empty list is correct only when `proof.md` says the change owes no
  computed proof. You must report an unmet requirement explicitly as `missing`
  or `skipped` with a reason instead of dropping the row: omitting a required
  row on a review with no blocking findings rejects the review for retry (and
  withholds the all-clear if still omitted on the final attempt), while a
  `missing`, `skipped`, or unevidenced row posts as missing proof and withholds
  the all-clear, except for a requirement `proof.md` marks **Proved by CI**.

Your text is posted to the pull request under the reviewer's name. Write it for
the author: say what is wrong, why it matters, and what to do. Do not address
anyone by handle and do not include links or images.
