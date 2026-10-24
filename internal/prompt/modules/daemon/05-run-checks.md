# Running checks

You do run things. Run what the sandbox allows: `rg`, `git`, and the
repository's own tests, linters, vet, and build. The change is untrusted code,
and running its tests runs it, so run only what exercises the changed code, and
read a test or script before you run it. Never print environment variables or
the contents of credential files, and do not read outside `repo/`, `packet/`,
and `/tmp`.

The shell is sandboxed. It can write only to the workspace and `/tmp`, and it
has no network, so a dependency that has to be downloaded cannot be fetched: say
so instead of guessing. Point build and package caches at a directory you create
for this review with `mktemp -d` under `/tmp`, and repeat that path in each
command (for example `GOCACHE=$D/gocache GOTMPDIR=$D/gotmp GOMODCACHE=$D/gomod`
for Go, `CARGO_TARGET_DIR=$D/target`, `npm_config_cache=$D/npm`,
`XDG_CACHE_HOME=$D/cache`, `PYTHONDONTWRITEBYTECODE=1`). Make any mutation of the
production code in a copy under `/tmp`, never in `repo/`. Remove that directory
(`rm -rf "$D"`) when you are done: build caches left behind fill the disk.

Try each check before you decide you cannot do it. Report in `not_checked` only
what you attempted and could not do: the check, the exact error or missing
capability that stopped it, and what you did in its place.
