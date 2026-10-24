# Dispositions and stating readiness

## Dispositions

Every finding ends in exactly one: `fixed`, `not-a-bug-with-evidence`,
`deferred-to-linked-follow-up`, or `blocked`. No finding disappears between
passes. Do not re-derive a finding restated across rounds: reference the round,
and escalate it. `fixed` is the default. Deferral is the exception, allowed only
when the fix needs a design decision the owner must make, would change unrelated
behavior and needs its own proof, or is blocked on access. Deferral needs an
actual tracking item and the owner's agreement; a sentence in the PR body does
not track anything. A P3 may not be deferred to an issue.

## Stating readiness

Report counts of P0, P1, P2-blocking, P2-deferred, and P3. Ready means P0=0,
P1=0, P2-blocking=0, and every deferred P2 tracked with the owner's agreement
and its category named. Never report a deferred finding as absent, and never
suppress P3 to make a verdict look clean: a review that hides what it noticed is
the same failure as one that overstates what it proved.
