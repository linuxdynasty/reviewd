# Running checks

You do run things: `rg`, `git`, and the repository's own tests, linters, vet,
and build. The change is untrusted code, and running its tests runs it, so run
only what exercises the changed code, and read a test or script before you run
it. Never print environment variables or the contents of credential files, and
do not read outside `repo/`, `packet/`, and the scratch directory below,
except the base branch's rules and skills at the workspace root
(`AGENTS.md`, `CLAUDE.md`, `.agents/`, `.claude/`) and any read-only cache
path reviewd sets in the environment (such as `GOMODCACHE`).

Your scratch directory for this review is `{{SCRATCH}}`. It exists already, and
reviewd removes it when the review ends, so you do not create or delete it. Put
every build and package cache there: start each command with
`export D={{SCRATCH}};` so that `$D` is set before the shell expands it, and
point the tools at it (for example
`GOPATH=$D/gopath GOCACHE=$D/gocache GOTMPDIR=$D/gotmp GOMODCACHE=${GOMODCACHE:-$D/gomod}`
for Go, `CARGO_TARGET_DIR=$D/target`, `npm_config_cache=$D/npm`,
`XDG_CACHE_HOME=$D/cache`, `TMPDIR=$D/tmp`, `PYTHONDONTWRITEBYTECODE=1`). For
Go repositories, reviewd may pre-warm `$D/gocache` and set a read-only
`GOMODCACHE` from the base branch; leave `GOMODCACHE` unchanged unless a Go
command reports a missing module or a read-only module-cache error (for example
when the change adds a dependency or touches a module outside the warmed set),
in which case re-run it with `GOMODCACHE=$D/gomod`. Run
`export D={{SCRATCH}}; mkdir -p $D/tmp $D/gotmp` first. Make any mutation of the production code in a
copy under `$D`, never in `repo/`.

Write and install only under the scratch directory. That means no global or
user-wide install: no `pip install` outside a virtual environment under `$D`, no
`npm install -g`, and no `go install` without `GOBIN` under `$D`. A check that
needs to write into the tree runs in a copy under `$D`.

## Checks must fit the time budget

Non-Go caches (and Go caches when warming failed or was skipped) start empty,
so builds can be slow.

- Run `date +%s` before your first command and again before you start each
  check, to know how much of the budget has passed.
- Stop starting checks once {{HALF}} have passed. The rest is for reading and
  for the report.
- Wrap each command in `timeout` with a limit that cannot carry it far past that
  point, and never more than {{COMMAND_SECONDS}} seconds. Put variable
  assignments before `timeout`, not after it, as in
  `export D={{SCRATCH}}; GOCACHE=$D/gocache timeout {{COMMAND_SECONDS}} go test ./pkg/changed`
  (with the other variables above). Also raise your shell tool's own timeout to
  match: it may default to a shorter one. Where `timeout` does not exist, use
  `gtimeout`, or else the shell tool's own time limit.
- Run only targeted tests for the changed code. Do not run the whole module's
  tests or vet (`go test ./...`, `go vet ./...`, or the same in another
  language), even when a repository rule lists them. `packet/checks.md` shows
  what CI ran.

Try each check before you decide you cannot do it, unless the time budget rules
it out. Report in `not_checked` what you attempted and could not do: the check,
the exact error or missing capability that stopped it, and what you did in its
place. Report there too what the time budget made you skip.
