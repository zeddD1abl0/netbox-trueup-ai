# Claude Code adapter

Claude Code is one adapter for the canonical instructions in [AGENTS.md](../../AGENTS.md). `CLAUDE.md` imports `AGENTS.md` and adds Claude Code specifics; `.claude/` holds its settings, hooks and a pointer to the project skills. The canonical rules, project skills and handoff artifacts live in the repository, not in Claude Code's storage ([ADR 0044](../adr/0044-keep-agent-instructions-harness-neutral.md), [docs/agent-workflow.md](../agent-workflow.md)).

## What lives where

| Path | Purpose |
| --- | --- |
| [`CLAUDE.md`](../../CLAUDE.md) | Imports `AGENTS.md` and adds Claude Code notes only |
| [`.claude/settings.json`](../../.claude/settings.json) | Shared plugin list, permission allowlist, deny rules and hooks |
| [`.claude/hooks/`](../../.claude/hooks/) | Thin adapters that parse Claude Code's hook JSON and call `scripts/` |
| [`.claude/skills`](../../.claude/skills) | Symlink to [`docs/skills/`](../skills/), so Claude Code discovers the project skills. On Windows, enable symlinks in Git (`git config core.symlinks true`) or read the skills from `docs/skills/` directly. |
| [`.claude/memory/`](../../.claude/memory/) | Pointer to [`docs/handoff/`](../handoff/README.md); durable notes live there |
| [`scripts/`](../../scripts/) | Portable guardrail scripts, callable by any harness |
| [`.lefthook/`](../../.lefthook/) | Git hook helpers and guardrails, installed by `make hooks` |

## Plugins used in development

These plugins were already installed in the original development environment. They are listed in `.claude/settings.json` (`extraKnownMarketplaces` and `enabledPlugins`), so Claude Code offers to install them when you trust the repository folder.

| Plugin | Source | Used for |
| --- | --- | --- |
| `netbox-labs` | [netboxlabs/skills](https://github.com/netboxlabs/skills) | NetBox domain knowledge. See the skill breakdown below. |
| `gopls-lsp` | [claude-plugins-official](https://github.com/anthropics/claude-plugins-official) | Lets Claude use the Go language server: definitions, references, diagnostics. Needs `gopls` on `PATH`. |
| `pr-review-toolkit` | claude-plugins-official | Pre-PR review agents. `silent-failure-hunter` matters most here, because a sync engine that swallows errors silently corrupts NetBox data. `type-design-analyzer` reviews the comparison model types. `pr-test-analyzer` checks coverage. |
| `claude-security` | claude-plugins-official | Security scans of the codebase and of PR diffs, with verified patch suggestions. |
| `context7` | claude-plugins-official ([upstash/context7](https://github.com/upstash/context7)) | Current library documentation, so the agent doesn't rely on stale training data for fast-moving dependencies. |
| `playwright` | claude-plugins-official ([microsoft/playwright-mcp](https://github.com/microsoft/playwright-mcp)) | Lets Claude drive the web UI in a real browser to check its own UI changes. |
| `hookify` | claude-plugins-official | Writes and maintains the project's guardrail hooks. The portable scripts live in `scripts/`. |
| `frontend-design` | claude-plugins-official | Design guidance for the web UI. |
| `claude-md-management` | claude-plugins-official | Keeps `CLAUDE.md` / `AGENTS.md` accurate as the project evolves. |
| `session-report` | claude-plugins-official | Optional. Usage and token reports for your own sessions; not used by the project. |

**NetBox skills (from `netbox-labs`):**

| Skill | Used for |
| --- | --- |
| `netbox-api-integration` | REST client design: pagination (including cursor pagination in 4.6+), ETag/`If-Match` concurrency control, v2 tokens, bulk operations. |
| `netbox-data-modeling` | Dependency ordering for sync (for example, manufacturers before device types) and choosing natural keys. |
| `netbox-administration` | Object permissions and API tokens. This is the basis for the feature that generates an importable permission set for the token in use. |
| `netbox-migration` | Import patterns and dependency order for bulk loads. |
| `netbox-ndx` | Structure of the community device-type library, a likely first sync source. |
| `netbox-review-integration` | Reviews our NetBox client code for pagination, auth, and performance mistakes. |
| `netbox-branching`, `netbox-changes` | Running syncs in NetBox branches, which people merge in NetBox (milestone 2, ADR 0033). Covers the branch lifecycle, the branch header, conflicts and merge gating. TrueUp doesn't integrate with NetBox Changes, but its change requests and merge gating work on TrueUp's branches, so `netbox-changes` says what people meet there. |
| `netbox-diode` | Reference only. We evaluated Diode as the write path and did not choose it (section 9 of [docs/tooling.md](../tooling.md#9-considered-and-not-chosen)). |
| `setup-mcp` | Optional. Connects a NetBox MCP server to a local development NetBox (section 1.5 of [docs/tooling.md](../tooling.md#15-optional-netbox-mcp-server)). |

The remaining `netbox-labs` skills (plugin development, custom scripts, assurance, discovery, and so on) cover NetBox features this project doesn't touch.

## Shortcuts and the project checklists

Claude Code's built-in commands and plugins are shortcuts. The definition of each review gate is the project skill in [`docs/skills/`](../skills/), which any model or harness can run.

| Claude Code shortcut | Project checklist or skill |
| --- | --- |
| `/code-review` | [`code-review`](../skills/code-review/SKILL.md) |
| `/security-review`, `claude-security` | [`security-review`](../skills/security-review/SKILL.md) |
| `pr-review-toolkit`'s `silent-failure-hunter` | [`silent-failure-review`](../skills/silent-failure-review/SKILL.md) |
| `/simplify` | [`code-review`](../skills/code-review/SKILL.md), as a simplification pass after a feature lands |
| `/init` | [`AGENTS.md`](../../AGENTS.md) and [docs/agent-workflow.md](../agent-workflow.md), once at bootstrap |
| `netbox-labs` skills | NetBox domain knowledge; the project's [`netbox-parity`](../skills/netbox-parity/SKILL.md) and [`add-netbox-object`](../skills/add-netbox-object/SKILL.md) skills say how to apply it here |
| `gopls-lsp` | Go language server: definitions, references and diagnostics |
| `context7` | Current library documentation |
| `playwright` | Browser checks for web UI changes |
| `hookify` | Maintains hooks; the portable scripts live in `scripts/` |
| `frontend-design` | Web UI design guidance |
| `claude-md-management` | Keeps `AGENTS.md` and `CLAUDE.md` accurate |
| `session-report` | Optional usage and token reports |

## Checked-in Claude configuration

| File | Purpose |
| --- | --- |
| `AGENTS.md` | Canonical guide for AI agents: build and test commands, architecture map, rules (no secrets, generated files, commit format, ADRs). |
| `CLAUDE.md` | Imports `AGENTS.md` and adds Claude-specific notes only. |
| `.claude/settings.json` | Shared plugin list, a permission allowlist for safe commands (`make` targets, `go test`, read-only `git`), deny rules for secret files, and the hooks below. |
| `.claude/hooks/` | Thin adapters that parse Claude Code's hook JSON and call the portable scripts in `scripts/`. POSIX `sh`, with no dependency beyond the pinned toolchain. |
| `.claude/skills` | Symlink to `docs/skills/` (section 1.2 of [docs/tooling.md](../tooling.md#12-project-skills)). |
| `.claude/memory/` | Pointer to `docs/handoff/`; durable notes live there. |

Hooks are guardrails for agents, not a security boundary; CI is the real enforcement.

| Hook | Status |
| --- | --- |
| Format each Go file Claude edits or writes with gofumpt (`.claude/hooks/format-go.sh`, a `PostToolUse` hook, calls `scripts/format-go`). Not goimports: run on a half-finished edit, it deletes an import that is briefly unused, or adds whichever package of that name is in the module cache, which once picked a stray YAML fork. `make fmt`, the pre-commit hook and lint run goimports on finished code. | In place |
| Block edits to generated files: sqlc's packages (the `out:` lines of `sqlc.yaml`), `CHANGELOG.md`, and any file that starts with Go's `// Code generated ... DO NOT EDIT.` marker, as templ's output will (`.claude/hooks/block-generated.sh`, a `PreToolUse` hook, calls `scripts/block-generated`). It names the source to change instead. Bundled UI assets join when they exist. | In place |
| Block `--no-verify`, `--no-gpg-sign` and `commit.gpgsign=false` (`.claude/hooks/block-bypass.sh`, a `PreToolUse` hook on `Bash`). A git hook cannot catch `--no-verify`, since the hook doesn't run; this adapter and CI are where it is caught. | In place |
| Block commits on `main` and pushes to `main`, including force-pushes (`lefthook.yml` and `.lefthook/block-push`). Works for humans and any agent; the main ruleset and CI enforce the same rule. | In place |
| Block reads of `.env*`, key files, and anything under `secrets/` (`.claude/settings.json` deny rules). | In place |
| Scan for secrets (gitleaks in the pre-commit hook and CI). | In place |

Personal overrides go in `.claude/settings.local.json`, which is gitignored.

## AI tooling we chose not to use

| Tool | Reason |
| --- | --- |
| [Claude Code GitHub Action](https://github.com/anthropics/claude-code-action) (automated PR review) | Not initially. On a public repository it needs an API key secret and would process untrusted PR content (a prompt-injection risk). Maintainers review PRs. Revisit with a read-only, no-secrets design. |
| Claude Docs, Google Docs | Project documentation lives in the repository so it is versioned and reviewed with the code. |
| `claude-api` skill | The product doesn't call an LLM. |

## Setting up Claude Code

1. Install Claude Code ([instructions](https://github.com/anthropics/claude-code)) and sign in with your own Claude account. Optionally install the VS Code extension.
2. Open Claude Code in the repository and trust the folder. When prompted, install the plugins listed in `.claude/settings.json`. To install them by hand instead:

   ```text
   /plugin marketplace add anthropics/claude-plugins-official
   /plugin marketplace add netboxlabs/skills
   /plugin install netbox-labs@netbox-labs
   /plugin install gopls-lsp@claude-plugins-official
   /plugin install pr-review-toolkit@claude-plugins-official
   /plugin install claude-security@claude-plugins-official
   /plugin install context7@claude-plugins-official
   /plugin install playwright@claude-plugins-official
   /plugin install hookify@claude-plugins-official
   /plugin install frontend-design@claude-plugins-official
   /plugin install claude-md-management@claude-plugins-official
   ```

3. Optional: copy the Go skills listed in section 1.3 of [docs/tooling.md](../tooling.md#13-third-party-go-skills) from a reviewed commit of [samber/cc-skills-golang](https://github.com/samber/cc-skills-golang) into `~/.claude/skills/`.
4. Optional: run a local NetBox with `make netbox-up` and set up the NetBox MCP server against it (section 1.5 of [docs/tooling.md](../tooling.md#15-optional-netbox-mcp-server)).
5. Run `make check` to confirm the environment works.
