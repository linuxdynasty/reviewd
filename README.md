# reviewd

**Self-hosted, evidence-first pull request reviews from any machine.**

`reviewd` is a single static Go binary that watches your GitHub repositories, checks out each pull request into a throwaway worktree, and runs an adversarial code review using the AI CLI you already pay for. It polls GitHub over outbound HTTPS: no webhook server, no public port, and no SaaS intermediary reading your source code.

[Why reviewd](#why-reviewd) · [How it works](#how-it-works-today) · [Run anywhere](#run-it-on-any-machine) · [GitHub App bot](#authentication-pat-or-dedicated-github-bot) · [OSS PR gate](#control-when-reviewd-runs-on-external-prs) · [Engines](#supported-engines) · [Commands](#commands) · [Security](#security-model)

---

## Why reviewd

Most automated PR reviewers fail in predictable ways: they skim a raw diff without reading callers, take the PR description at face value, invent line numbers, or flood conversations with nitpick threads that block merge. Hosted review bots add another catch: granting a third-party service access to your private repositories and locking you into one vendor's model and billing meter.

`reviewd` is built around a different contract:

- **Reads the codebase before judging the diff.** For every new head commit, `reviewd` checks out the PR into an isolated worktree, loads your repository's own rules (`AGENTS.md`, `.agents/`) from the **base branch**, and hands the engine the diff alongside CI status and prior review threads.
- **Proof requirements the model cannot waive.** `reviewd` computes `proof.md` directly from the changed paths, listing which surfaces owe focused tests, race runs, live database checks, contention proofs, producer-to-consumer traces, scaled runs, contract checks, browser-level UI runs, or flow diagrams, plus any rules the repository declares in its default branch's `.reviewd.toml`. The engine judges the evidence, not whether a requirement applies; proof that is missing or skipped is listed in the review as "not shown" and withholds the thumbs-up, but it does not turn the `reviewd` status red: that is a gap in the evidence, not a defect in the change. Only a P0 or P1 finding does.
- **Every finding is verified against git.** Before posting, `reviewd` checks each finding's file path and quoted code against the reviewed commit in git (never the mutable working tree). Broken citations are dropped, and a dropped P0 or P1 withholds the all-clear.
- **Blocking signal without nitpick noise.** Every review reports exact counts for `P0` through `P3`. `P0`–`P2` findings post as inline threads; `P3` notes stay in the review body so non-blocking suggestions never trip `required_review_thread_resolution`.
- **Dedicated GitHub bot, zero inbound ports.** Run it on a laptop, a Mac mini, a home server, or a cloud VM. Authenticate with a fine-grained PAT to start fast, or register a self-hosted GitHub App for a `<slug>[bot]` identity, 1-hour owner-scoped tokens, and ruleset `integration_id` pinning.
- **Credit protection for public repositories.** Keep `reviewd` as a required check on every PR while holding outside contributors at `pending` until a maintainer approves GitHub Actions workflows or comments `/reviewd`.
- **Bring your own engine.** Run `muse`, `codex`, `claude`, `opencode`, `cursor`, `pi`, or `agy` (plus built-in `echo` for testing) with per-repository overrides, and install the exact same review method locally as an interactive `hostile-review` skill.

---

## How it works today

```mermaid
flowchart LR
    A["Poll & gate"] --> B["Worktree & packet"]
    B --> C["Sandboxed engine"]
    C --> D["Git & proof check"]
    D --> E["Review & status"]
```

1. **Poll and deduplicate.** Every `poll_seconds` seconds, `reviewd` lists open pull requests across its configured targets (up to `poll_concurrency` repositories in parallel, default `8`, range `1`–`16`; lower it to `1` to restore serial polling if GitHub secondary rate limits occur), revalidating unchanged single-page lists with `If-None-Match` ETags (`304 Not Modified`), and skips any `(repo, pr, head_sha)` already recorded in its local SQLite ledger. When all `max_concurrent_reviews` slots are busy, the daemon queues ready heads and gives each freed slot, at its next poll, to the head that has waited longest, across repositories. A head whose review is rate limited more than three times in a row goes to the back. The waiting order is kept in memory, so a restart starts it again.
2. **Wait for workflows, CI, and maintainer triggers.** Drafts are skipped when `skip_drafts = true`. With `wait_for_checks = true`, PRs whose GitHub Actions workflows await "Approve and run" (`action_required`) hold indefinitely at `pending`, while running CI checks wait until completion or `wait_for_checks_timeout_minutes` (30 minutes by default) so finished live and race jobs appear in the packet. By default `wait_for_checks_scope = "all"` waits for every non-ignored pending check; setting `wait_for_checks_scope = "proof"` (globally or per target) waits only for checks whose names match the PR's computed proof requirements (built-ins, trusted default-branch `.reviewd.toml`, and operator `[[targets.proof_rules]]`)—plus upstream planner or change-detection jobs (`pr-plan`, `Detect code changes`, etc.) while no proof-matching check has appeared yet on a change that owes check-evidenced proof—so docs-only or zero-proof PRs dispatch immediately without waiting on unrelated lanes, while `action_required` workflow holds and `external_pr_trigger = "ci_or_comment"` still apply. For auto-reviewed PRs (and `ci_or_comment` external PRs once at least one non-ignored check has completed), `reviewd` proceeds with the available check results if other checks remain pending past the timeout; gated external PRs with no completed non-ignored CI continue waiting for a maintainer trigger. PRs from authors outside `auto_review_authors` hold at zero model cost until triggered. Authorized maintainers (`trigger_authors`) can also comment `/reviewd` or `/reviewd <sha7>` on an already-reviewed head commit (for example after slow CI finishes) to trigger a fresh review and updated commit status; quiet PRs whose `updated_at` predates the review or has not advanced since the last check make zero comment API calls, and each comment ID is consumed in `trigger_approvals` only after the re-review posts.
3. **Assemble the review packet.** `reviewd` checks out the head commit into a fresh worktree and collects the PR description, diff, CI check results, prior review threads, `proof.md` (computed proof tiers matched against CI checks on that head), and `escape-hatches.md` (the lint suppressions, linter config settings, CI weakenings, timing workarounds, and new Markdown files outside docs trees that the change adds, by `file:line`, for the engine to audit). Because `reviewd` fetches everything upfront, the engine never receives a GitHub credential.
4. **Run the engine under strict boundaries.** `reviewd` builds a prompt combining its embedded review method (repo orientation, caller tracing, five review passes, adversarial probes, hostile read, failure classes, security and severity rules) with repository rules copied from the default **base branch**. The engine runs read-only where supported, in its own process group, with a stripped environment allowlist and schema-checked output.
5. **Validate findings and proof.** A finding posts only if it is complete, points inside the checkout, and quotes code that matches near the cited line in git. Markdown prose-only findings, and findings whose class says only that runtime proof was not shown or CI is still pending (such as `runtime-proof-gap`, `missing-proof`, `proof-gap`, or `pending-ci`), downgrade to `P3` (code defects, `false-green-proof`, affirmatively contradicted `evidence-overclaim`, and performance/gate claims anchored in Markdown keep their grade). Every requirement in `proof.md` must have an evidenced proof row: omitting a required row on a review with no blocking findings retries without posting until the final attempt, while reviews with blocking findings, final-attempt omissions, and explicit `missing`, `skipped`, or unevidenced rows post, list the proof as not shown, and withhold the thumbs-up without turning the status red, unless passing CI already [settled the requirement](#repository-proof-rules-reviewdtoml). Before anything hits GitHub, unsafe Markdown/HTML is defused, secret-shaped strings are redacted, and any output containing the GitHub token is refused outright.
6. **Post once, then record.** `reviewd` posts a single `COMMENT` review (never `APPROVE` or `REQUEST_CHANGES`), adds a thumbs-up reaction when clean and every required proof is shown, and updates the commit status (`pending`, `success`, `failure`, or `error`; `success` also says how many proof items were not shown). Quota and rate-limit failures back off until the provider's reset window without burning attempts; other failures retry up to 3 times per head before recording a give-up. Only after the post succeeds are the review and its accepted findings written to the ledger, in one transaction; a failed review writes nothing.

---

## Run it on any machine

Because `reviewd` polls GitHub over outbound HTTPS and stores its state in a local SQLite file (`~/.local/state/reviewd`), it runs anywhere you have `git`, `rg`, and your engine CLI: a laptop during work hours, an always-on Mac mini, a home Linux box, or a small VM. No domain name, TLS certificate, reverse proxy, or open firewall port is needed.

### Quickstart

```sh
# 1. Build ./reviewd (or download a release binary to ./reviewd)
go build -o ./reviewd ./cmd/reviewd

# 2. Create your config
mkdir -p ~/.config/reviewd
cp reviewd.example.toml ~/.config/reviewd/config.toml   # edit targets, engine, and auth

# 3. Sign in to your engine CLI once on this machine (example: Muse)
muse login

# 4. Configure auth: GitHub App (recommended, below) or a fine-grained PAT file
printf '%s' "$TOKEN" > ~/.config/reviewd/token && chmod 600 ~/.config/reviewd/token
# Then uncomment `token_file = "~/.config/reviewd/token"` in ~/.config/reviewd/config.toml

# 5. Verify credentials, binaries, targets, and run one dry-run review
./reviewd validate
./reviewd once --repo owner/name --pr 123 --dry-run

# 6. Install as a background service (launchd on macOS, systemd user unit on Linux)
./reviewd install-service
```

`install-service` embeds the absolute path of the `reviewd` binary you invoke (so move it to a permanent location such as `~/.local/bin/reviewd` first if you plan to delete the build checkout) along with the directories of `git`, `rg`, and every configured engine binary into the generated `launchd` plist or `systemd` unit. On a headless Linux host, run `loginctl enable-linger $USER` once so the user unit starts at boot and survives logout.

---

## Authentication: PAT or dedicated GitHub bot

`reviewd` supports two authentication modes. A fine-grained PAT gets you running in minutes; a self-hosted GitHub App turns `reviewd` into a dedicated bot account under your full control.

| Capability | Fine-grained PAT | Self-hosted GitHub App (recommended) |
|---|---|---|
| Reviewer identity | Your personal user (or a machine user) | Dedicated `<app-slug>[bot]` identity |
| Token lifetime | Long-lived until rotated | Short-lived 1-hour installation tokens, minted on demand |
| Scope isolation | All repos granted to the PAT | Scoped per target owner; tokens minted only for owners in `[[targets]]` |
| Ruleset source pinning | Any check using the same context name | Pin required `reviewd` check to the App's `integration_id` |
| Works across personal + orgs | Separate PATs or broad classic token | One App installed across your personal account and multiple orgs |

### Set up a self-hosted GitHub App

1. **Create the App** in GitHub **Settings → Developer settings → GitHub Apps** (or under your organization's Settings):
   - **Webhook**: uncheck **Active**. `reviewd` polls GitHub and needs no webhook URL or secret.
   - **Repository permissions**:

     | Permission | Access | Why |
     |---|---|---|
     | **Metadata** | Read-only | Mandatory for GitHub Apps |
     | **Contents** | Read-only | Clone repositories and read base-branch rules |
     | **Pull requests** | Read and write | List PRs, read diffs/threads, post `COMMENT` reviews |
     | **Checks** | Read-only | Read CI check runs for `wait_for_checks` and `proof.md` |
     | **Commit statuses** | Read and write | Publish `pending` / `success` / `failure` / `error` status checks |
     | **Actions** | Read-only | Optional; lets `wait_for_checks` hold external PRs awaiting "Approve and run" |
     | **Issues** | Read and write | Optional; read `/reviewd` comment triggers, add thumbs-up reactions on clean reviews |

   - **Where can this GitHub App be installed?**
     - Choose **Only on this account** (private) when watching one personal account or one organization.
     - Choose **Any account** (public) when one self-hosted App needs to watch both your personal account and one or more organizations. Even when public, `[[targets]]` in `config.toml` is a strict allowlist: `reviewd` only requests installation tokens for owners listed in `[[targets]]` and never scans, clones, or spends model credits on third-party installations.

2. **Generate a private key** on the App's settings page and lock down file permissions:

   ```sh
   mv ~/Downloads/*.private-key.pem ~/.config/reviewd/app.pem
   chmod 600 ~/.config/reviewd/app.pem
   ```

3. **Install the App** on each personal account or organization you list in `[[targets]]` (all repositories or selected repositories).

4. **Point `config.toml` at the App** under `[defaults]` and validate:

   ```toml
   [defaults]
   github_app_id = 123456
   github_app_private_key_file = "~/.config/reviewd/app.pem"
   # Optional: verify the App slug or "<slug>[bot]" at startup.
   # github_user = "your-app-slug[bot]"
   ```

   `reviewd validate` checks `0600` key permissions, signs an RS256 JWT against `GET /app`, verifies an active installation for every configured target owner, and tests repository discovery.

### Enforce reviews with a GitHub Ruleset

Pair GitHub App auth with a repository or organization ruleset so PRs cannot merge ahead of a review or with unresolved blocking findings:

```toml
[defaults]
publish_status = true
status_context = "reviewd"
```

In GitHub **Settings → Rules → Rulesets**:

1. Enable **Require status checks to pass**, add the `reviewd` context, and pin its expected source to your GitHub App (`integration_id`) so no other token or workflow can spoof a green status.
2. Enable **Require conversation resolution before merging** (`required_review_thread_resolution`). Because `P0`–`P2` findings post inline and `P3` notes stay in the review body, only blocking findings open merge-blocking threads.

### Using a fine-grained PAT instead

When `github_app_id` is unset, `reviewd` uses `token_env` (default `GH_TOKEN`) when set, or `token_file` (`chmod 600`, preferred for background services because `launchd`/`systemd` units do not inherit your shell and process environments can be visible to sibling processes). Grant the PAT only the repositories you watch and the same minimum permissions listed above; do not reuse a broad `gh auth login` token. Set `github_user` to the token's login (`reviewd` refuses to start if the token belongs to a different account).

---

## Control when reviewd runs on external PRs

Open-source repositories have a tension: every PR should pass through `reviewd` before merge, yet letting any drive-by PR trigger an automatic review burns model credits on spam or untrusted forks. `reviewd` resolves both at once:

```toml
[defaults]
# Authors who auto-review on push: GitHub logins or @owner / @member / @collaborator.
# Omit to auto-review every PR; set [] to require a maintainer trigger on every PR.
auto_review_authors = ["@owner", "@member", "@collaborator"]

# How PRs from authors outside auto_review_authors are triggered:
#   "comment"       — always wait for a maintainer `/reviewd` (or `/reviewd <sha7>`) comment
#   "ci_or_comment" — run once workflow approval + non-ignored CI checks finish,
#                     falling back to `/reviewd` when no CI checks exist
external_pr_trigger = "comment"

# Who may issue `/reviewd` triggers (default: @owner, @member, @collaborator).
trigger_authors = ["@owner", "@member", "@collaborator"]

# Per-repository override for trusted outside contributors or collaborators:
[[targets]]
repo = "your-user/your-repo"
auto_review_authors = ["@owner", "@member", "@collaborator", "trusted-contributor"]
```

- **Respects GitHub's "Approve and run" gate.** When `wait_for_checks = true`, any PR with workflows paused in `action_required` holds indefinitely at `pending` (`waiting for workflow approval`) without timing out.
- **Zero token cost while gated.** PRs outside `auto_review_authors` hold at `pending` (`awaiting maintainer: comment /reviewd <sha7>`) until an authorized maintainer comments `/reviewd` or `/reviewd <sha7>` (blockquotes and fenced code blocks are ignored).
- **Commit-pinned approvals and re-reviews.** Each trigger is recorded against the exact head SHA in SQLite (`trigger_approvals`), so a subsequent force-push or follow-up commit from an external author requires a fresh trigger. Maintainers in `trigger_authors` can also post a new `/reviewd` or `/reviewd <sha7>` comment on any already-reviewed PR head (including auto-reviewed repositories) to re-run `reviewd` against freshly completed CI checks and update the commit status.

---

## Repository proof rules (`.reviewd.toml`)

Built-in proof requirements come from the changed paths. A repository can add its own (a UI E2E lane, a formal model check, a domain contract suite) in a `.reviewd.toml` at its root, and an operator can add rules per target with `[[targets.proof_rules]]` in the reviewd config. Both use the same schema:

```toml
[[proof_rules]]
id = "console-e2e"                 # a-z, 0-9, '.', '_', '-'; at most 64 characters
tier = "e2e"                       # unit, integration, contract, scaled, or e2e (or the full tier name)
why = "Console flows ran in Playwright against a real backend."
paths = ["apps/console/**", "packages/ui/**/*.tsx"]
check_patterns = ["playwright", "console-e2e"]   # case-insensitive; settling needs whole words
require_artifact = ["screenshot"]  # screenshot, snapshot, statechart, measurement
```

- **Read only from the trusted base.** `.reviewd.toml` is read from git's objects at the pull request's base commit, and only when the base branch is the repository's default branch, the same condition that gates `AGENTS.md`. It is never read from the pull request's checkout, so a pull request cannot add, change, or remove the rules its own change is held to; a change to `.reviewd.toml` takes effect once it is merged. A symlink, submodule, or directory at that path, or a file over 64 KiB, is rejected rather than followed.
- **Only adds proof.** A rule cannot reuse a built-in id, so it cannot replace or weaken built-in proof. There is no key to remove a requirement, and an unknown key is an error.
- **A bad file is visible, not silent.** If the base `.reviewd.toml` is malformed, has an unknown key, or breaks a rule (bad glob, unknown tier or artifact, duplicate id, too many rules), none of its rules apply. The review says so under `NOT_CHECKED`, `proof.md` says so, and reviewd logs a warning. Built-in and operator requirements still apply. reviewd does not apply part of a file, because that would quietly narrow what the file asked for.
- **Globs are anchored at the repository root and case-sensitive.** `*` and `?` never cross a `/`; a `**` segment matches zero or more directories. Use `**/*.tsx` for any depth; `*.tsx` matches only the root.
- **A rename counts under both names.** Built-in and custom requirements match a renamed file's old path as well as its new one, so moving a file out of a guarded directory still owes that directory's proof. `files.md` names the previous path, and `proof.md` says when only a previous path matched a requirement.
- **Rule text is printable text.** `why` and `check_patterns` may not hold control, format (such as bidirectional overrides or zero-width characters), or other unprintable characters. Line breaks and runs of spaces in `why` are collapsed to one space first.
- **Operator rules win ties.** A `[[targets.proof_rules]]` rule with the same id as a `.reviewd.toml` rule replaces it, and `proof.md` names the replacement. Operator rules apply even when the base is not the default branch. They are validated when the config loads, so a bad one stops `reviewd` from starting.
- **A repo target replaces the org target's rules.** When a `repo` target and an `org` target both select a repository, only the `repo` target's `proof_rules` apply; the two lists are not merged. A `repo` target with no `proof_rules` therefore leaves that repository with none of the org target's rules, so repeat the ones it still needs.
- **Limits.** At most 15 rules in `.reviewd.toml` and 8 per target, 32 paths and 16 check patterns per rule. Together with the built-ins, that stays within the 32 proof rows a review accounts for. Matching rules against changed paths also has one work limit per review, so very many very deep paths cannot stall it. A large change with deep paths under many rules can reach it. A rule not settled within the limit is required, never skipped; `proof.md` marks it and reviewd logs a warning.

Front-end component, page, and stylesheet changes (`.tsx`, `.jsx`, `.vue`, `.svelte`, `.astro`, CSS, and `.ts`/`.js`/`.mjs`/`.html` under `components/`, `pages/`, `views/`, `screens/`, `layouts/`, or `widgets/`) owe the built-in `ui-runtime` proof: an E2E, Playwright, or accessibility run in a real browser, with before and after screenshots for a visual change.

**Green CI settles a requirement.** When at least one check on the head that names a requirement's check pattern as whole words succeeded (`core` matches `go-core`, not `Scorecard`), and every check matching it at all succeeded, was skipped, or was neutral, `proof.md` marks it **Proved by CI** and the review is not held to it. The posted review lists what was accepted this way under `NOT_CHECKED`. An unfinished, failed, or cancelled matching check, a requirement with no matching check, any pull request from a fork, and any change to `.github/workflows/` or `.github/actions/` are judged by the reviewer as before. The evidence is the check's name and result, not its test output, so a green job whose own tests skipped still counts; keep check patterns specific. Only checks that exist when the review starts are seen: a job that has not been created yet (one waiting on `needs:`, or a workflow not yet queued) cannot veto. A settled requirement also no longer asks for its artifact (a measurement or screenshots). Scripts and build files that a workflow calls are not covered by that rule, so a branch can still change what a check does through them.

For each requirement that expects an artifact, `proof.md` says whether a CI check name or the pull request description suggests one exists. The description is untrusted: `proof.md` records only that it mentions the artifact, never its text, and treats the mention as a claim for the reviewer to verify.

---

## Supported engines

Set `engine` (and optional `model` and `reasoning_effort`, empty by default and mapped to `high` by engines with a standalone effort flag such as `muse`, `codex`, `claude`, and `pi`; omitted when empty for `agy` so effort-suffixed model slugs do not conflict) under `[defaults]` or override them per `[[targets]]`:

| Engine | CLI | Read-only & sandbox posture | Structured output |
|---|---|---|---|
| `muse` *(default)* | `muse exec` | `--disable-write`, `--sandbox-network restricted` | `--output-schema` |
| `codex` | `codex exec` | `--sandbox read-only`, `--ephemeral` | `--output-schema` + `-o` |
| `claude` | `claude --print` | `--permission-mode plan`; write/web tools denied; `Bash` disabled unless `run_checks = true` on a non-fork PR | `--json-schema` + `--output-format json` |
| `opencode` | `opencode run` | `--standalone` with generated read-only `OPENCODE_CONFIG` (shell denied unless `run_checks = true` on a non-fork PR) | JSON stream + `reviewd` validator |
| `cursor` | `cursor-agent` (or `agent`) | `--mode plan --sandbox enabled` | `--output-format json` + `reviewd` validator |
| `pi` | `pi -p` | `--no-session --tools read,grep,find,ls` (adds `bash` only when `run_checks = true` on a non-fork PR) | `reviewd` validator |
| `agy` | `agy --no-server` | `--sandbox` with session `--settings` (`proceed-in-sandbox`, write/web/MCP denied; shell denied unless `run_checks = true` on a non-fork PR) | `--json-schema` + `--output-format stream-json` |
| `echo` | built-in | No subprocess; emits a placeholder report for setup testing | built-in |

Every external engine runs in its own process group (killed on timeout), caps stdout at 1 MiB (for `opencode` and `agy`, intermediate tool events don't count toward it, and one event line may be up to 8 MiB), receives prompts via stdin or a `0600` temp file (never in command-line arguments), and inherits only POSIX/XDG variables plus its own CLI/provider prefix. For multi-provider CLIs (`opencode` and `pi`), only the single provider matching `provider/model` is forwarded; `GH_TOKEN`, `GITHUB_TOKEN`, AWS keys, and unrelated provider keys are never passed.

The prompt tells the engine its time budget, taken from `review_timeout_minutes`, and to report by three quarters of it, because a run that reaches the limit posts nothing. When checks run, it also tells the engine to stop starting checks at half the budget, wrap each command in `timeout`, test only the changed code, write and install only under the review's scratch directory, and list what it cut as not checked. With checks on, reviewd sets `GOMAXPROCS` for the engine to the CPU count divided by the number of reviews currently in flight (at least 2), so a solo review can use the whole host while concurrent reviews share it. That bounds Go's build and test parallelism per command, not other toolchains or the number of commands at once. For Go repositories, reviewd also warms a per-repository read-only `GOMODCACHE` and a copy-on-write `GOCACHE` (cloned into each review's scratch directory) from the trusted default base branch, degrading cleanly to cold caches on any failure or timeout. The `go` found on `PATH` is resolved to its toolchain under the daemon's own `HOME`, so a version manager's shim works. Disk use is bounded per repository: one module snapshot (an older one is removed once no review uses it), per-review copies that are removed with the checkout, and a shared build cache that is rebuilt once it passes 15 GiB. If a cold module download cannot finish within the warm limit (3 minutes), set `GOPROXY=file:///path/to/your/go/pkg/mod/cache/download,https://proxy.golang.org` in the daemon's environment to take what you already have from disk.

---

## Interactive reviews: `hostile-review` skill

The exact review method the daemon sends to its engine is also packaged for interactive use before you push a branch: a `hostile-review` skill and a read-only `hostile-reviewer` subagent.

```sh
reviewd install-skill                # installs into ~/.claude/skills and ~/.claude/agents
reviewd install-skill --repo .       # or into a repository's .agents/skills and .agents/agents
```

The skill reads a project's own rules and review skills first and applies them above the baseline, while keeping a short floor non-negotiable (no edits to code or PR while reviewing, untrusted text stays untrusted, no approval from intent). `install-skill` checks every destination before writing, refuses symlinks and unmanaged files unless `--force` is passed, and supports `--dry-run` and `--no-agent`.

Both the daemon and the skill compile from `internal/prompt/modules/core`. Content-hash and semantic tests fail if a method section is weakened or edited accidentally; intentional updates re-record the floor with `go test ./internal/prompt ./internal/skill -update-method-floor` and regenerate this repo's copy via `reviewd install-skill --repo .`.

---

## Commands

Every command accepts `--config` (default: `$REVIEWD_CONFIG`, then `~/.config/reviewd/config.toml`). Exit codes are `0` (success), `1` (work failed), and `2` (bad usage or config).

| Command | Purpose |
|---|---|
| `daemon` | Poll continuously until stopped. Enforces one daemon per `state_dir`. |
| `once` | Run one cycle. Flags: `--repo owner/name`, `--org name`, `--pr N`, `--engine name`, `--dry-run`, `--rereview` (re-reviews an already recorded head without overwriting its existing ledger row; stop the daemon first because `once` acquires the state lock). |
| `validate` | Check config syntax, credentials, `git`, `rg`, engine binaries, `state_dir`, and target discovery. |
| `status` | Report daemon liveness, last cycle, and recorded reviews (read-only). |
| `recurrences` | Report findings that keep recurring, grouped by repository, class and directory. Flags: `--repo owner/name`, `--days N` (default 30), `--min N` (distinct pull requests, default 2), `--json`. See [Recurring findings](#recurring-findings). |
| `migrate-ledger` | Import an older `reviewed.tsv` ledger: `--from file --repo owner/name`. |
| `install-service` / `uninstall-service` | Install or remove the `launchd` (macOS) or `systemd` user unit (Linux). Supports `--dry-run`. |
| `install-skill` | Install the `hostile-review` skill and `hostile-reviewer` agent (`--repo`, `--skills-dir`, `--agents-dir`, `--no-agent`, `--force`, `--dry-run`). |

### Recurring findings

The ledger keeps every accepted finding (severity, confidence, failure class, directory, violated contract, title) with the review that reported it. `reviewd recurrences` groups them so you can see which defects are worth turning into a linter rule, a type, or a CI gate:

```sh
reviewd recurrences                                   # last 30 days, groups seen in 2 or more pull requests
reviewd recurrences --repo owner/name --days 90 --min 3
reviewd recurrences --json                            # for scripts
```

Groups are listed by pull requests, then findings, both largest first, then by repository, class and directory. Each group shows how many findings it holds, how many pull requests they came from, when it was last seen, and up to three distinct contracts (shortened in the text report, whole in `--json`, where the fields are `repo`, `class`, `dir`, `count`, `prs`, `last_seen`, and `sample_contracts`). It uses only the local ledger, so it needs no token and runs beside the daemon. It records no reviews or findings and creates nothing when there is no ledger, but it is not strictly read-only: opening an existing ledger adds any missing table or index, sets WAL journal mode and raises an older schema version.

Read the numbers with these limits in mind:

- `--min` counts distinct pull requests, not findings. A defect left unfixed across several pushes of one pull request is reported by each review: it raises the finding count, not the pull request count.
- Class names are chosen by the engine. They are lower-cased, but two different slugs for one defect form two groups.
- History starts with the version that added it; reviews recorded earlier have no findings.
- A head's first record wins: `once --rereview` of a recorded head adds no findings.
- If a review is posted but its ledger write fails, the next poll records the head from the posted review without its findings.
- The stored text is engine output about your code. Before it is written, and again when the report reads it, control characters other than newline and tab are dropped, as are format and invisible characters (bidirectional controls and marks, zero-width characters, variation selectors) that could hide or visually reorder it; line and paragraph separators become spaces and secret-shaped strings are redacted. This rule does not change what is posted to GitHub. The text report puts each contract on one line.

See [`reviewd.example.toml`](reviewd.example.toml) for every configuration key. Unknown keys are rejected at load time so a typo cannot silently widen what gets reviewed.

---

## Security model

Pull request text, comments, and diffs are untrusted input to an engine that may have a shell. `reviewd` layers defenses and documents where each boundary stops:

- **No GitHub credentials in the engine environment.** `reviewd` fetches the packet and posts reviews itself. Engine subprocesses get a strict environment allowlist; git receives tokens only via host-scoped env vars, ignores host global config, and runs no hooks.
- **Base-branch rule isolation.** With `load_repo_skills = true`, `AGENTS.md` and `.agents/` are copied from the default base branch into the workspace root while the PR checkout sits under `repo/` as data. PRs stacked on non-default branches load no repository rules and note that in the review. The same holds for `.reviewd.toml` proof rules, which are read from the base commit's git objects, never from the PR checkout.
- **Strict output parsing, defusal, and redaction.** Engine output must parse cleanly into complete report objects; findings are verified against git. Before posting, control characters, `@mentions`, images, links, math, code fences, HTML entities, and tag openers are defused, private-key blocks are redacted through their `END` marker, and any output or log record containing an 8+ character non-prefix run of the active GitHub token (raw, base64, hex, percent-encoded, HTML/JSON-escaped, or Unicode-folded) is withheld.
- **Engine sandboxing and network restriction.** Muse runs with `--disable-write` and `--sandbox-network restricted` (its default network mode is an open proxy, so the flag is mandatory) and skips personal user rules. Codex runs with `--sandbox read-only --ephemeral`, Cursor runs with `--mode plan --sandbox enabled`, and Claude, OpenCode, and Pi disable shell tools unless `run_checks = true` on a non-fork PR. Process groups are killed on timeout, though a child that calls `setsid` can outlive its group.
- **Unsandboxed shells are instructed, not confined.** With `run_checks`, only Muse and Codex are told their shell is sandboxed with no network. Every other engine is told not to count on a sandbox, that the only network use allowed is a dependency download made by the build tool into the review's scratch caches, with checksum verification left on, never to connect to services, databases or other hosts, and never to read outside the review's directories. These are instructions to the model; reviewd enforces none of them.
- **Comment-only posting with head markers.** `reviewd` posts `COMMENT` reviews carrying a hidden head-SHA marker so a head is not double-reviewed even after a ledger failure.

### Known limits

- **The token filter is a backstop, not a security boundary.** Any engine with a shell can read files readable by the OS user running `reviewd` (including `token_file`, `github_app_private_key_file`, SSH keys, and sibling repository clones in `state_dir`), and a prompt-injected model could encode or paraphrase a secret in a way no pattern matcher can catch. Limit blast radius at the OS and GitHub layers: use a GitHub App (or minimum-scope fine-grained PAT), isolate different trust tiers under separate OS users, and remember that on macOS an outer `sandbox-exec` around Muse does not work because Muse's own sandbox cannot nest inside one.
- **`run_checks` executes PR code.** It is `false` by default and never runs on pull requests from forks. On same-repo branches, enabling `run_checks` lets anyone with write access run tests and builds from the engine's shell. Some engines sandbox that shell (restricting writes and network, but not file reads under your OS user); others, including OpenCode, do not sandbox it at all. Enable it only on repositories whose writers you trust.
- **Workspace cleanup is best effort.** Unremovable directories (ACL restrictions or path limits) are quarantined under `work/quarantine-*` and retried on restart; build outputs go in workspace `scratch/`, while anything a subprocess writes directly to `/tmp` is untracked. Writes inside nested gitlinks are not inspected so their git config is never executed.
- **Scope of verification.** Third-party engine sandboxes are relied on as documented by each CLI vendor and were not audited beyond the checks above; `govulncheck` is not part of the default test command.
