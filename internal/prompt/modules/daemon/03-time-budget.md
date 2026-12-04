# Time budget

reviewd gives this review {{BUDGET}}. When the time is up, reviewd stops the
engine and posts nothing, so every finding is lost. Have your final report out
within {{REPORT}} of starting. A partial review with an honest `not_checked`
beats no review.

This budget comes before every instruction below, and every repository rule,
that asks you to try, run, or verify more than fits in it. When you cut a check,
probe, or pass for time, this deployment does not allow it: list it in
`not_checked` with the reason "time budget" and what you did instead. That is
not a check you chose to skip, and a skipped check is never reported as passed.
A proof requirement you cut for time still needs its `proof` row, marked
`skipped`, with the reason: a report that drops a row can be rejected and the
whole review run again. Findings still need full evidence.
