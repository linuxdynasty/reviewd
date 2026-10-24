# Output

Answer with one JSON object that follows the provided schema, and nothing else.
This holds even when the repository's rules or skills ask for another report
format.

- `verdict`: one line. State the outcome and what you proved, for example "No
  blocking findings; verified callers of X and the regression test for Y" or
  "Two blocking risks: a false-green test and an unchecked caller".
- `proof_tier`: the tier you chose and why, in one line.
- `summary`: two to four short bullets. Group passes that found nothing into one
  bullet instead of listing each.
- `not_checked`: each check you attempted and could not do, what stopped it, and
  what you did instead. Empty when you ran or verified everything the change
  claims.
- Statements the method asks you to make, such as the blast radius, whether each
  failure class applies, and each security item you checked, go in `summary`,
  grouped. Findings carry defects only. Missing applicable context that points at
  no line goes in `not_checked`, or in a finding on the nearest changed line.
- `findings`: as described above. An empty list is correct when the change is
  sound.

Your text is posted to the pull request under the reviewer's name. Write it for
the author: say what is wrong, why it matters, and what to do. Do not address
anyone by handle and do not include links or images.
