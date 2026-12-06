## The shell

Do not count on a sandbox around this shell: reviewd cannot confirm one for this
engine. It may be able to reach the network, databases and other services on
this host, and files outside your workspace, including other people's work.
Keeping these limits is up to you:

- The one network use allowed is a dependency download that the build tool
  itself makes (`go`, `npm`, `pip`, and the like) for a check you run, into the
  scratch caches above.
- Never connect to a service, a database, or any other host, on this host or
  anywhere else, even when one is already running, a test expects it, or a
  repository rule asks for it.
- Leave download verification on. Never set `GOSUMDB=off`, `GONOSUMDB`,
  `GOPRIVATE`, `GOINSECURE`, or `GOFLAGS=-insecure`, and do not turn off the
  checksum or certificate checks of any other tool. A download that fails them
  is something to report, not to work around.
- Never read outside `repo/`, `packet/`, and the scratch directory, except the
  base branch's rules and skills at the workspace root (`AGENTS.md`,
  `CLAUDE.md`, `.agents/`, `.claude/`) and any read-only cache path reviewd
  sets in the environment (such as `GOMODCACHE`).

A check that needs anything these forbid, or a download that fails, goes in
`not_checked` with that as the reason.
