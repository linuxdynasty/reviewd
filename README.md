# reviewd

A daemon that reviews GitHub pull requests the way a hostile, careful reviewer
would. It reads the repository first, maps what a change touches, checks the
pull request's claims against the code, and posts findings graded P0 to P3 that
each carry the code they are about and how they were verified. Every review states
its four counts; P0 to P2 findings are inline comments, and a P3 (which never
blocks) is listed in the review body so it cannot open a thread that blocks a merge.

It watches one repository, a list of them, or a whole organization. It is one
static binary and one TOML file, and it installs as a launchd (macOS) or systemd
(Linux) service. There is no inbound port: it polls GitHub.

## How a review works

1. Every `poll_seconds` seconds reviewd lists the open pull
   requests of its targets and skips heads it has already reviewed (a SQLite
   ledger keyed by repo, PR, and head commit).
2. For a new head it checks out the pull request into a throwaway worktree and
   collects a packet: the description, diff, CI results, earlier review
   threads, and `proof.md` — the proof requirements reviewd itself computed
   from the changed paths (which surfaces owe focused tests, race, live
   database, contention, producer-to-consumer, scaled, contract, or
   flow-diagram proof), with the CI checks on the head that could evidence
   each one and the gaps where none match. reviewd fetches all of it, so the
   engine needs no GitHub token.
3. It builds a prompt from the embedded method (learn the repo, bind the packet,
   trace the change through its callers, choose a proof tier, five passes,
   adversarial probes, a hostile read, failure classes, security checks, severity
   rules, evidence rules, output contract) and the repository's own rules from
   the **base branch**. The same method is what the `hostile-review` skill
   teaches (see below).
4. It runs the engine (Muse by default) with its file-write tool off and its shell
   sandboxed (the shell can still write the workspace and `/tmp`), with its answer shaped by a
   JSON schema.
5. It validates every finding. One is posted only if it is complete, its path is
   inside the checkout, and its quoted code is really near the cited line in the
   reviewed commit (read from git, not from the working tree the engine can write;
   a changed working tree is logged as a warning).
   Findings that fail are dropped, and a dropped P0 or P1 withholds the all-clear.
   It also holds the report to `proof.md`: the engine must account for every
   computed requirement with an evidenced proof row, and a row that is absent,
   `missing`, `skipped` (a skipped live test counts as missing), or given
   without evidence is listed as missing required proof and withholds the
   all-clear — the engine judges the evidence, but it does not choose whether
   a tier applies, and it cannot defer one away. A finding whose subject is
   prose itself (wording, typography, documentation drift) on a Markdown file
   is downgraded to P3 in validation; a Markdown-anchored claim about code,
   performance, or a gate keeps its grade.
6. It posts one `COMMENT` review (never an approval or a request for changes), and
   adds a thumbs-up when nothing blocking was found and no required proof is
   missing. An engine quota or rate-limit failure is transient: it backs off
   (until the reset the provider states, when it states one) and does not
   count toward giving up on a head.
7. Only then does it record the review. A failed review is never recorded, so the
   next cycle retries it, up to `3` attempts per head.

## Set up a machine

```sh
go build -o reviewd ./cmd/reviewd          # or download a release build
mkdir -p ~/.config/reviewd
cp reviewd.example.toml ~/.config/reviewd/config.toml   # then edit it

muse login                                  # once per machine; prints a URL to approve in any browser
# Authenticate with a GitHub App (recommended, see below) or a PAT file:
printf '%s' "$TOKEN" > ~/.config/reviewd/token && chmod 600 ~/.config/reviewd/token
# set token_file = "~/.config/reviewd/token" in the config

reviewd validate                            # credentials, git, rg, engine, state dir, targets
reviewd once --repo owner/name --pr 123 --dry-run   # a real review, printed and not posted
reviewd install-service                     # launchd on macOS, systemd user unit on Linux
```

`git` and `rg` must be on `PATH` where the engine runs. `install-service` writes
their directories into the unit, because a service starts with a minimal `PATH`.
On a headless Linux host also run `loginctl enable-linger $USER` once.

## GitHub App authentication (recommended)

Running reviewd as your own self-hosted GitHub App gives reviews a dedicated bot
identity (`<app-slug>[bot]`), short-lived 1-hour installation tokens scoped per
owner, and lets branch rulesets pin required status checks to the App's
`integration_id`.

1. **Create a GitHub App** in GitHub Settings → Developer settings → GitHub Apps
   (or under your organization's Settings → Developer settings → GitHub Apps):
   - **Webhook**: uncheck **Active** (`reviewd` polls GitHub; no inbound port is
     needed).
   - **Repository permissions**:
     - **Actions**: Read-only (optional; lets `wait_for_checks` hold external PRs whose workflows await "Approve and run")
     - **Checks**: Read-only
     - **Commit statuses**: Read and write
     - **Contents**: Read-only
     - **Issues**: Read and write (optional; read is used for `/reviewd` comment triggers, write for thumbs-up reactions on clean reviews)
     - **Metadata**: Read-only (mandatory)
     - **Pull requests**: Read and write
   - **Where can this GitHub App be installed?**
     - Choose **Only on this account** (private) if you only watch one personal
       account or one organization.
     - Choose **Any account** (public) if one self-hosted App needs to watch
       both your personal account and one or more organizations. Even when the
       App is public, `[[targets]]` in `config.toml` is always an explicit
       allowlist: `reviewd` only requests installation tokens for owners listed
       in `[[targets]]`, and never scans, clones, or spends AI credits on
       third-party installations.
2. **Generate a private key** on the App's settings page, save the `.pem` file,
   and restrict its permissions:
   ```sh
   mv ~/Downloads/*.private-key.pem ~/.config/reviewd/app.pem
   chmod 600 ~/.config/reviewd/app.pem
   ```
3. **Install the App** on each organization or personal account listed in
   `[[targets]]` (granting either all repositories or selected repositories).
4. **Configure `config.toml`** under `[defaults]`:
   ```toml
   github_app_id = 123456
   github_app_private_key_file = "~/.config/reviewd/app.pem"
   # Optional: verify the App slug or "<slug>[bot]" at startup.
   # github_user = "your-app-slug[bot]"
   ```
   Run `reviewd validate` to verify `.pem` permissions (`0600`), the App JWT
   (`GET /app`), every configured target owner's installation, and repository
   discovery.

### Enforcing reviews with a GitHub ruleset

To prevent pull requests from merging before `reviewd` finishes or while
blocking review threads remain open:

1. Enable commit status publishing under `[defaults]`:
   ```toml
   publish_status = true
   status_context = "reviewd"
   ```
2. In your repository or organization **Rules → Rulesets**, add:
   - **Require status checks to pass**: add the `reviewd` context and pin its
     expected source to your GitHub App (its `integration_id`), so no other
     actor can spoof the status.
   - **Require conversation resolution before merging**
     (`required_review_thread_resolution`), so inline P0–P2 findings must be
     addressed and resolved before merge (P3 notes stay in the review body and
     never open blocking threads).

### Controlling when reviewd runs on external PRs

Every pull request still goes through the required `reviewd` check, while you
control when credits are spent on outside contributors:

```toml
[defaults]
# Authors who auto-review on push (logins or @owner / @member / @collaborator).
# Omit to auto-review every PR; set [] to require a trigger on every PR.
auto_review_authors = ["@owner", "@member", "@collaborator"]
# "comment" = outside authors always wait for `/reviewd`
# "ci_or_comment" = run after workflow approval + CI completes, or `/reviewd` when no CI exists
external_pr_trigger = "comment"
trigger_authors = ["@owner", "@member", "@collaborator"]

[[targets]]
repo = "your-user/your-repo"
auto_review_authors = ["@owner", "@member", "@collaborator", "trusted-contributor"]
```

- While `wait_for_checks = true`, any PR whose GitHub Actions workflows are
  paused in `action_required` ("Approve and run") is held at `pending`
  (`waiting for workflow approval`) without timing out.
- Gated PRs outside `auto_review_authors` hold at `pending`
  (`awaiting maintainer: comment /reviewd <sha7>`) at zero token cost until an
  authorized user comments `/reviewd` (or `/reviewd <sha7>`). Each approval is
  bound to that exact head commit in the SQLite ledger so later pushes require
  a fresh trigger.

## Supported engines

Set `engine` under `[defaults]` or override it per `[[targets]]`:

| Engine | CLI | Read-only / sandbox | JSON schema |
|---|---|---|---|
| `muse` (default) | `muse exec` | `--disable-write`, restricted sandbox network | `--output-schema` |
| `codex` | `codex exec` | `--sandbox read-only`, `--ephemeral` | `--output-schema` + `-o` |
| `claude` | `claude --print` | `--permission-mode plan`; write/web denied; shell (`Bash`) disabled unless `run_checks = true` on a non-fork PR | `--json-schema` + `--output-format json` |
| `opencode` | `opencode run` | `--standalone --archived` with temp read-only `OPENCODE_CONFIG` (shell denied unless `run_checks = true` on a non-fork PR) | JSON stream + `reviewd` validator |
| `cursor` | `cursor-agent` (or `agent`) | `--mode plan --sandbox enabled` | `--output-format json` + `reviewd` validator |
| `pi` | `pi -p` | `--no-session --tools read,grep,find,ls` (adds `bash` only when `run_checks = true` on a non-fork PR) | `reviewd` validator |
| `echo` | built-in | no subprocess (placeholder report for testing) | built-in |

Every engine runs in its own process group (killed on timeout), caps stdout at 1 MiB, and receives only POSIX/XDG variables plus its own CLI/provider prefix (for multi-provider CLIs `opencode` and `pi`, only the single provider matching `provider/model` is forwarded; `GH_TOKEN`, `GITHUB_TOKEN`, AWS keys, and unrelated provider keys are never passed).

## Commands

| Command | What it does |
|---|---|
| `daemon` | Poll until stopped. One daemon per state directory. |
| `once` | One cycle. `--repo owner/name`, `--org name`, `--pr N`, `--engine name`, `--dry-run`, `--rereview` (post a fresh review on heads that already have one, and leave the ledger alone for a head that has a row, while a head with no row gets one; stop the daemon first, since `once` takes the state lock). |
| `validate` | Check this machine can run the config. Exit 1 on any failure. |
| `status` | Running or not, last cycle, reviews recorded. Reads files only. |
| `migrate-ledger` | Import the old daemon's `reviewed.tsv`: `--from file --repo owner/name`. |
| `install-service` / `uninstall-service` | Manage the background service. `--dry-run` prints without changing anything. |
| `install-skill` | Install the `hostile-review` skill and `hostile-reviewer` agent. `--repo DIR` (an existing repository: `.agents/skills`, `.agents/agents`), or `--skills-dir` / `--agents-dir` (default `~/.claude/skills` and `~/.claude/agents`), `--no-agent`, `--force`, `--dry-run`. |

Exit codes: `0` success, `1` the work failed, `2` bad usage or configuration.
A flag that takes a value must be given one: an empty value, or a value that
starts with a dash, is a usage error, and so is a stray word after the flags.

`install-skill` never deletes a file it did not generate, never follows or
replaces a symlink, and checks everything before it changes anything.
`--dry-run` prints what would be written and changes nothing. Without `--force`
it refuses a skill, a file inside it, or an agent that carries no `reviewd`
marker. With `--force` it replaces only the files it ships, and still refuses a
symlink or a directory in the way.
Every command takes `--config`; the default is `$REVIEWD_CONFIG`, then
`~/.config/reviewd/config.toml`.

## The hostile-review skill and reviewer agent

The method the daemon sends to its engine is also packaged for interactive use,
in any project: a `hostile-review` skill and a read-only `hostile-reviewer` agent.
Install them once per machine with `reviewd install-skill`.

The skill learns a project's own rules and review skills first and applies them
on top of the baseline method. The project wins where it speaks, except for a
short list of rules that never bend (no changes to the code or pull request
while reviewing, untrusted text stays untrusted, no approval from intent). Run
the final review before a PR in a fresh context with the `hostile-reviewer` agent.

The method text lives in `internal/prompt/modules/core` and is copied verbatim
into the skill, so the daemon and the skill cannot drift. Tests fail if a section
of the method is deleted or gutted, if a severity or a "must" or "never" changes,
if a pinned rule is reworded, or if the wording of any method file changes (a content hash). The hash is a
tripwire for review: it makes an edit to the method a visible diff in `testdata`,
and it cannot tell a weakening from a clarification, so a person still has to
read that diff. It ignores letter case, emphasis and code ticks, and it covers
the Markdown files only; the few sentences that live in Go source are guarded by
tests that pin their meaning. Changing the method on
purpose means re-recording with
`go test ./internal/prompt ./internal/skill -update-method-floor` and
regenerating this repository's copy with `reviewd install-skill --repo .`.

## Configuration

See [`reviewd.example.toml`](reviewd.example.toml); every key is documented there
and a test keeps it loadable. Unknown keys are an error, and the token never goes
in the file.

## Security model

Pull request text and code are untrusted input to the engine, which has a shell.

- **The engine is not given a GitHub credential.** Its environment is an allowlist
  (no `GH_TOKEN`, no cloud keys). reviewd fetches the packet and posts the review.
  Its shell can still read files your user can read, including `token_file` and
  `github_app_private_key_file`; see the first known limit.
- **Repository rules come from the base branch, and only the default branch.**
  With `load_repo_skills` on, `AGENTS.md` and `.agents/` are copied from the base
  commit into the workspace root and the engine runs trusted there. The pull
  request's code sits one level down, in `repo/`, and is read as data. A pull
  request stacked on another branch gets no repository rules, and its review says so.
- **Engine output is untrusted.** It is parsed strictly (one report, or several complete reports in a row, of which the last is used; any other text is an error) and every finding is checked
  against the reviewed commit. Before posting, control characters, `@mentions`, images,
  links (inline and reference-style), math, code fences, HTML entities and HTML tag
  openers are defused and secret-shaped strings are redacted. A review that contains
  the GitHub token is refused outright and not posted. The check looks for any run of
  eight letters or digits of the token that are not part of its fixed prefix, in its raw,
  base64, hex or percent-encoded form, after decoding HTML entities and JSON escapes
  and folding Unicode compatibility forms (fullwidth and mathematical letters), so
  pieces posted in any order, or hidden behind markup, are found. It runs on the text
  of each field and on the review as rendered. A private-key block is redacted through
  its END marker. This is a backstop, not a boundary: see the first known limit.
- **Every log record is checked too.** The app's logger withholds any value that holds
  the token, whichever code logged it. The engine's shell can read the token file, and
  the paths, errors and findings it controls reach the log.
- **The model's shell runs with `--sandbox-network restricted`** and does not load
  your personal rules and skills, only the repository's. Muse's default network mode
  is an open proxy: a probe through it reached the internet and a listener on the
  host, so the flag matters.
- **The token** reaches git only through its environment and is scoped to the https
  host being fetched. It is never sent to another host or scheme, and is redacted
  from errors and logs, including any message that still holds a form of it. git
  ignores the host's global config and runs no hooks.
- **Muse's own sandbox stays on**: its shell can write only to the workspace and
  `/tmp`. The engine's process group is killed when the review ends, but a process
  that starts its own session (`setsid`) can outlive it.
- **Reviews post as `COMMENT` only**, each carrying a hidden marker for its head, so
  a head that already has a review is not reviewed again after a ledger failure.

Known limits, so you can decide how to run it:

- **The token check is a backstop, not a boundary.** The engine's shell can read the
  token and rewrite it before it is posted. ROT13, base32, base85, decimal or binary
  bytes, a letter between every few characters, pieces under eight characters in
  neither reading order nor its reverse, and many other forms are not recognised, and
  no matching scheme can recognise all of them. A prompt-injected engine only has to
  follow an instruction to use one. What holds is limiting what a leaked token can do
  and who can reach it. Use a fine-grained token limited to the repositories you
  review, with only the permissions reviewd needs (pull requests: read and write,
  contents: read). Do not reuse the token `gh auth login` stores; it usually carries
  broad scopes. Run the engine as an operating-system user that cannot read the token.
  On macOS an outer `sandbox-exec` around Muse does not work, because Muse's own
  sandbox cannot start inside another one.
- The engine's shell can read what your user can read, including `token_file`,
  `github_app_private_key_file`, and the other repositories' clones in the state directory. The posting guard stops the
  token leaving in a review, but it cannot stop a model reading a private file and
  paraphrasing it. If you watch repositories with different trust levels, run one
  reviewd per level, each as its own user.
- **`run_checks` runs the pull request's code.** It is off by default. When it is on,
  the engine runs the change's own tests and build inside Muse's sandbox, which stops
  writes outside the workspace and `/tmp` and (with the restricted network) stops
  anything leaving the host, but does not stop reads: that code can read any file
  your user can, including `token_file` and your SSH keys. Turn it on only for
  repositories whose authors you trust. It never applies to a pull request from a
  fork (anyone can open one): that review is told not to run the code and says why.
  A branch in the repository itself is run, so anyone with write access can run
  code on this host through a pull request. Off means the prompt tells the model not to run the change's code; the
  shell is still there, so what holds is the sandbox and the closed network, not the
  prompt.
- Cleanup is best effort. A directory that an ACL forbids deleting, or one nested
  past the path limit, cannot be removed: `Sweep` moves it to `work/quarantine-*`,
  logs a warning, and retries on each start, so it stays until you remove it by
  hand. Build output and caches go in a `scratch/` directory that reviewd creates
  inside each review's workspace, so it is removed with the workspace, and by
  the sweep at the next start if the review was killed. A process that writes
  under `/tmp` on its own is not tracked. The
  report of what the engine changed in `repo/` does not list writes inside a
  nested repository (a gitlink), because looking there would run its configuration.
- Prefer `token_file` over the environment variable for a daemon. A process
  environment is readable by other processes of the same user on some systems.
- Muse's sandbox scope was not tested beyond what is listed here, and `govulncheck`
  was not run.

## Status

Built and tested: config, target resolution, GitHub client, ledger, polling with
a concurrency cap and give-up rule, workspaces, packets, prompts, the Muse and echo
engines, finding validation, posting, `daemon`/`once`/`validate`/`status`/
`migrate-ledger`, and the launchd/systemd units. Every package was mutation-tested.

Not done: a side-by-side comparison with the old Eshu daemon on real pull
requests, a live post to GitHub, and a start of the systemd unit on a real Linux host.
