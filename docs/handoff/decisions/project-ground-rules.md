# project-ground-rules

> Working constraints for netbox-trueup-ai — public from first commit, user approves PRs, never sync from this machine, ask for configs

netbox-trueup-ai (github.com/zeddD1abl0/netbox-trueup-ai) is a Go server that syncs YAML-defined objects into NetBox, with a web UI, SQLite/PostgreSQL, HA, and systemd/Windows Service/Docker/Helm targets. Brief given 2026-10-22.

**Why:** The repo is public from the first commit, so everything committed is permanent and visible.

**How to apply:**

- Claude never approves PRs and never runs syncs against a NetBox from this machine; the user does both.
- Work goes through PRs with Conventional Commit messages; decisions are recorded as ADRs in docs/adr/.
- Any configuration Claude needs (repo settings, credentials, identity, license) must be requested from the user, not assumed.
- Provide human READMEs wherever people browse (/helm, /docker, …) and guidance for both human and AI contributors (AGENTS.md + CLAUDE.md).
- Tool choices live in docs/tooling.md; update it in the same PR as any tool change.
