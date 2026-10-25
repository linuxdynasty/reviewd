# Dispositions and stating readiness

## Dispositions

Every finding ends in exactly one: `fixed`, `not-a-bug-with-evidence`,
`deferred-to-linked-follow-up`, or `blocked`. No finding disappears between
passes. Do not re-derive a finding restated across rounds: reference the round,
and escalate it. `fixed` is the default. Deferral is the exception, allowed only
when the fix needs a design decision the owner must make, would change unrelated
behavior and needs its own proof, or is blocked on access. Deferral needs an
actual tracking item and the owner's agreement; a sentence in the PR body does
not track anything. A P3 may not be deferred to an issue. An advisory P2 (one that fails both merge-bar tests) is a deferred P2 here:
it needs the tracking item and the owner's agreement like any other. A deferred
P2 names its severity category
beside the finding, so the owner can check the grade against the text, and a
fix-induced P2 may be deferred the same way. A blocking finding that survives
two rounds is raised to the owner once; it is not argued again.

**The owner may re-grade a finding when they agree to a deferral, and the
re-grade stands.** Without that the owner is agreeing to a deferral and not to a
severity, and the call between P1 and P2 is the one that decides whether the
change can go. A finding the owner re-grades upward is fixed; do not argue the
grade again.

**Recording a P3 safely.** A P3 never blocks and never gets an issue. The
reviewer does not post anything: it ends the verdict with the P3 list written to
be posted as one pull request comment, and the author or coordinator posts it. It
is one comment and not an inline review thread, because an open thread can block
the merge. If a P3 is already an inline thread, tell the author to resolve it with
a note such as "P3, no action". Do not suggest editing the pull request
description only to fix a P3, because an edit to the description can invalidate a
verdict that was already reviewed against it.

## Stating readiness

Report counts of P0, P1, P2-blocking, P2-deferred, and P3. Ready means P0=0,
P1=0, P2-blocking=0, and every deferred P2 tracked with the owner's agreement
and its category named. Never report a deferred finding as absent, and never
suppress P3 to make a verdict look clean: a review that hides what it noticed is
the same failure as one that overstates what it proved.
