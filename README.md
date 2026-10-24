# reviewd

A daemon that reviews GitHub pull requests the way a hostile, careful reviewer
would. It reads the repo first, maps what a change touches, checks the PR's
claims against the code, and posts inline P0/P1/P2 findings with evidence.

It can watch one repo, a list of repos, or a whole org. One static binary, one
TOML file, installed as a launchd or systemd service.

Status: early scaffold. Config parsing and target resolution come first; the
poller, ledger, engine adapter, and service installer follow.

## Config

```toml
[defaults]
poll_seconds = 90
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
