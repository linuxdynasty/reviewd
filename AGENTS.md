# reviewd agent rules

`reviewd` is a daemon that polls GitHub for open pull requests and has a
reviewer engine (Muse by default) review each new head commit as a hostile,
evidence-first reviewer. It ships as one static Go binary and installs as a
native service (launchd on macOS, systemd on Linux) driven by a TOML config.

## Rules

- Write the failing test first. A bug fix needs a regression test that fails
  before the fix. New behavior needs tests of its contract.
- Follow Effective Go and the official Go Style Guide. Document every exported
  identifier with a real doc comment.
- Keep files under 500 lines. Split before you approach the limit.
- Use `rg`, never `grep`. Use `rg --files` or globbing, never `find`.
- Never push to `main`. Work on a branch.
- Never put a token, key, or login in the config file, a log line, a test
  fixture, or a commit. Config holds env var names, not secrets.
- No AI attribution in commits, PRs, or docs.
- Run Go with `env -u GOROOT` if your shell exports a stale `GOROOT`.

## Hard design constraints

- **One binary.** Prompt modules and service templates are embedded with
  `go:embed`. Call GitHub through its REST API; do not shell out to `gh`. The
  ledger uses pure-Go SQLite (no cgo). `git` and the engine CLI stay external.
- **A failed review is never recorded.** The ledger row is written only after
  the engine run and the post both succeed, so the next poll retries.
- **The engine holds no GitHub write token.** `reviewd` fetches the review
  packet, validates the engine's JSON findings, then posts. A finding with no
  `file:line`, quoted code, or verification note is rejected, not posted.
- **Unknown config keys are an error.** A typo must not silently widen scope.
- **Repository rules come from the base commit.** `AGENTS.md`, `.agents/` and the
  like are copied from the base into the workspace root; the pull request's
  checkout sits in `repo/` and is data. Never point the engine's trusted
  workspace at a directory the pull request wrote.
- **Engine output is untrusted.** Parse it strictly, validate every finding
  against the checkout, and defuse mentions, images, and HTML before posting.
- **The engine's environment is an allowlist.** Do not pass it `GH_TOKEN` or any
  other credential.
- **Reviews post as `COMMENT` only.** reviewd never approves or requests changes.
- **Tests that start long processes need timeouts.** Run `go test` with
  `-timeout`, and prefer a fake engine script over the real one.

## Verification

Mutation-check new behavior: break the code in a scratch copy and confirm a test
fails. A mutant that survives is a missing test or dead code.

```sh
env -u GOROOT go vet ./...
env -u GOROOT go test -race -timeout 120s ./...
env -u GOROOT gofmt -l .   # must print nothing
env -u GOROOT golangci-lint run   # the version pinned in .github/workflows/ci.yml
scripts/check-line-cap.sh         # fails a file of 500 lines or more
scripts/check-line-cap_test.sh    # when the line cap script changes
scripts/check-depguard_test.sh    # when .golangci.yml changes
git diff --check
```

CI also fuzzes the code that handles untrusted input, one target at a time. Run
these when you change report or diff parsing, redaction, or the leak guard:

```sh
env -u GOROOT go test -race -timeout 120s -run '^$' -fuzz '^FuzzParseAll$' -fuzztime=10s ./internal/findings
env -u GOROOT go test -race -timeout 120s -run '^$' -fuzz '^FuzzParseDiff$' -fuzztime=10s ./internal/findings
env -u GOROOT go test -race -timeout 120s -run '^$' -fuzz '^FuzzDefuse$' -fuzztime=10s ./internal/poster
env -u GOROOT go test -race -timeout 120s -run '^$' -fuzz '^FuzzLeaksText$' -fuzztime=10s ./internal/poster
```

A failing input is saved under the package's `testdata/fuzz/`. Add it with the
fix as an `f.Add` seed or a test, and build anything token-shaped from pieces at
run time.
