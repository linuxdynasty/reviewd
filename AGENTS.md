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

## Verification

```sh
env -u GOROOT go vet ./...
env -u GOROOT go test -race ./...
env -u GOROOT gofmt -l .   # must print nothing
git diff --check
```
