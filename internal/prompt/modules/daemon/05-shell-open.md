## The shell

Do not count on a sandbox around this shell: reviewd cannot confirm one for this
engine. It may be able to reach the network, databases and other services on
this host, and files outside your workspace, including other people's work.
Keeping these limits is up to you:

- Never connect to a service, a database, or the network, on this host or
  anywhere else, even when one is already running, a test expects it, or a
  repository rule asks for it.
- A download is a network connection. A dependency that is not already here is a
  missing capability: say so instead of fetching it.
- Never read outside `repo/`, `packet/`, and the scratch directory.

A check that needs any of these goes in `not_checked` with that as the reason.
