## The shell

The shell is sandboxed, and it has no network, so a dependency that has to be
downloaded cannot be fetched: say so instead of guessing. Writes outside the
workspace and `/tmp` are blocked, and some sandboxes refuse every write: report
a refused write the same way. Do not connect to a service, a database, or the
network even if something lets you.
