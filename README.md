# reviewd

A daemon that reviews GitHub pull requests the way a hostile, careful reviewer
would. It reads the repo first, maps what a change touches, checks the PR's
claims against the code, and posts inline P0/P1/P2 findings with evidence.

It can watch one repo, a list of repos, or a whole org. One static binary, one
TOML file, installed as a launchd or systemd service.

Status: early. Built and tested: config parsing, target resolution, the GitHub
REST client, the SQLite review ledger (with import from the old `reviewed.tsv`),
and the polling loop with a cap on concurrent reviews. Not built yet: the review packet fetcher, the reviewer
prompt modules, the Muse engine adapter, the review poster, the `reviewd`
command, and `install-service`. There is no runnable binary yet.

## Config

```toml
[defaults]
poll_seconds = 90
max_concurrent_reviews = 2   # default 1; allowed 1-16
engine = "muse"
github_user = "linuxdynasty"

[[targets]]
org = "eshu-hq"
exclude = ["some-repo"]

[[targets]]
repo = "linuxdynasty/fleetboard"
```

Secrets never go in this file. The GitHub token comes from the environment
variable named by `token_env` (default `GH_TOKEN`).
