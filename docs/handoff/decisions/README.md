# Durable decisions

These notes record the maintainer's answers and the working rules settled while building the project. They are the durable copy; `.claude/memory/` is a cache and a pointer. Each note is written when the decision is made, with the date and the ADR it produced.

| Note | What it records |
| --- | --- |
| [`project-ground-rules.md`](project-ground-rules.md) | Public repository, maintainer approves PRs, no syncing from this machine, request configuration |
| [`commits-are-standard.md`](commits-are-standard.md) | Committing on a feature branch needs no permission; merging, approving and pushing to `main` do |
| [`why-questions-want-reasoning.md`](why-questions-want-reasoning.md) | Explain trade-offs; don't assume a change is wanted |
| [`session-handoff-prompt.md`](session-handoff-prompt.md) | Write a self-contained handoff prompt at a natural stopping point |
| [`gpg-signing-unlock.md`](gpg-signing-unlock.md) | The GPG passphrase pinentry can time out; ask the maintainer to unlock first |
| [`deployment-model.md`](deployment-model.md) | Self-hosted deployments; threats are adjacent databases and other roles, not tenants |
| [`design-against-open-source-netbox.md`](design-against-open-source-netbox.md) | Design and test against open-source NetBox, but work on NetBox Cloud and Enterprise too |
| [`dependabot-automerge-decisions.md`](dependabot-automerge-decisions.md) | Auto-merge Dependabot's routine updates (ADR 0031) |
| [`m2-plan-decisions.md`](m2-plan-decisions.md) | Milestone 2 plan: steps 16 to 26, branches opt-in, runs, no merge command |
| [`step6-store-decisions.md`](step6-store-decisions.md) | SQLite store: file name, migrate policy, schema, layout, lock |
| [`step7-postgres-decisions.md`](step7-postgres-decisions.md) | PostgreSQL store: TLS, own schema, locks, PostgreSQL 16 |
| [`step8-object-model-decisions.md`](step8-object-model-decisions.md) | Object model: plain JSON, committed snapshot, value types, generated choices |
| [`step9-format-decisions.md`](step9-format-decisions.md) | devicetype-library format: PyYAML rules, limits, jsonschema, derived manufacturers |
| [`step10-compare-decisions.md`](step10-compare-decisions.md) | Comparison engine: matching rules, derived slugs, reading NetBox, result structure |
| [`step11-component-decisions.md`](step11-component-decisions.md) | Component templates: seven specs, integer floats, presence rows, unmanaged children |
| [`step12-ports-decisions.md`](step12-ports-decisions.md) | Ports and mappings: nested `rear_ports`, unmanaged mappings, inventory items dropped |
| [`step13-across-sources-decisions.md`](step13-across-sources-decisions.md) | Milestone 1 split into lookup table, scope and across-sources steps |
| [`step14-scope-decisions.md`](step14-scope-decisions.md) | Compare what NetBox has by default; unique values, selection rules, scope JSON |
| [`step15-across-sources-decisions.md`](step15-across-sources-decisions.md) | Compare definitions across sources as objects; grouping, clashes, outcomes, merged rows |
| [`step16-audit-decisions.md`](step16-audit-decisions.md) | Audit log: what is audited, CLI actor, append-only table, same transaction |
| [`step17-branching-netbox-decisions.md`](step17-branching-netbox-decisions.md) | Test NetBox with netbox-branching; merges out, main protection deferred |
| [`step18-netbox-branches-decisions.md`](step18-netbox-branches-decisions.md) | Find and read NetBox's branches; settings, detection, `--branch` |
| [`step19-import-and-links-decisions.md`](step19-import-and-links-decisions.md) | Import and links: one link per NetBox object, follow the file, one table |
| [`step20-compare-linked-decisions.md`](step20-compare-linked-decisions.md) | Compare linked objects by ID; outcomes, primary manages fields |
| [`step21-netbox-writes-decisions.md`](step21-netbox-writes-decisions.md) | Client writes: one PATCH per object, three outcomes, ETags, `netbox check` |
| [`step22-plan-runs-decisions.md`](step22-plan-runs-decisions.md) | Runs and plans: one open run per target, one ready plan per run, placeholders |
| [`step23-apply-plans-decisions.md`](step23-apply-plans-decisions.md) | Apply plans: one apply per NetBox, staleness, recovery, changelog message |
| [`step24-follow-branches-decisions.md`](step24-follow-branches-decisions.md) | Follow a run's branch, create branches, never delete one |
| [`step25-export-permissions-decisions.md`](step25-export-permissions-decisions.md) | Export the permissions TrueUp's token needs (ADR 0043) |
| [`step26-import-parity-decisions.md`](step26-import-parity-decisions.md) | Create device types as NetBox's own import does: uniqueness matching, allowlist, two NetBoxes |
| [`step28-web-shell-decisions.md`](step28-web-shell-decisions.md) | Web shell: `web.*` settings, templ + esbuild, themes, CSP, sidebar, setup page, rate limits, shutdown |
| [`step29-https-proxies-decisions.md`](step29-https-proxies-decisions.md) | HTTPS, mTLS and trusted proxies: `web.tls.*`, `web.trusted_proxies`, forwarded headers, HSTS, Secure cookies, ADR 0050 |
| [`step30-auth-decisions.md`](step30-auth-decisions.md) | Local accounts, sessions and roles: `auth.*` settings, argon2id, sessions table, built-in roles, `user` commands, audit `web_user`, ADR 0047 |
