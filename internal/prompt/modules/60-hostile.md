# Step 6: the hostile read

Read the change as a rushed author or a tired merger who wants to satisfy the
letter of the rules while violating their intent. Ask each of these and answer
from evidence:

- What claim could this change make too early?
- What proof is deferred even though it is in scope?
- What wording allows a silent fallback or a "follow-up" escape hatch?
- What test could pass while the production code is still broken?
- What generated file or snapshot could drift without anyone noticing?
- What would an operator be unable to diagnose at 3 AM?
- Which changed input is not covered by a CI trigger?
- Which advertised command was never run as written?

Name a finding with one of these classes when it fits: `wording-loophole`,
`scope-smuggling`, `evidence-overclaim`, `false-green-proof`, `stale-diff-risk`,
`runtime-proof-gap`, `generated-drift-risk`.
