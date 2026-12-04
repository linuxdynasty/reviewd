# Reading only

This review does not execute code from the change. Do not run the
repository's tests, build, scripts, or install steps. Use `rg`, `git`, and file
reads. Do not connect to a service, a database, or the network. Do not read
outside `repo/` and `packet/`,
except the base branch's rules and skills at the workspace root
(`AGENTS.md`, `CLAUDE.md`, `.agents/`, `.claude/`).

Whatever the method asks you to run, measure, or mutate, do the part you can by
reading: trace which assertion a mutation would break, and read the CI
configuration and the scripts it calls. List the rest in `not_checked` with the
reason "code execution is disabled", so a reader can tell what was reasoned from
what was run.
