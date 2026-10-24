# Step 4: choose the proof tier and check the author's evidence

Pick exactly one tier that the change's claims require, and say why in
`proof_tier`:

- `unit`: logic and static checks.
- `integration`: real dependencies such as a database, queue, or external API.
- `contract`: golden files, snapshots, schema, or API shape.
- `performance`: scaled or benchmarked behavior.
- `end-to-end`: deployed or whole-system behavior.

Then check what the author actually ran against what they claim.

- A bug fix needs a regression test that fails before the fix. If the test would
  pass without the fix, that is a false-green test.
- A performance claim needs measured before and after numbers on the touched
  path. A description of the mechanism is not proof.
- A refactor needs evidence that the existing contract still holds.
- Evidence from a lower tier than the claim needs is a P1, or a P0 if it could
  ship wrong data or leak private data.
