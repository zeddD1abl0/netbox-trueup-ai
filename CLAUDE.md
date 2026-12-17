# CLAUDE.md

@AGENTS.md

## Claude Code specifics

The rules above apply in full. This section only adds Claude Code tooling; why each tool was chosen is in [docs/adapters/claude-code.md](docs/adapters/claude-code.md).

- **Plugins** are listed in `.claude/settings.json`. Accept the install prompt when you first trust the folder.
- **Project skills** live in `docs/skills/`; `.claude/skills` is a symlink to them. Durable decisions, gotchas and handoff state live in `docs/handoff/`.
- **NetBox work:** load the relevant `netbox-labs` skills before designing NetBox-facing code: `netbox-api-integration` for the REST client, `netbox-data-modeling` for dependency order and natural keys, `netbox-administration` for permissions and tokens. Follow the project's `netbox-parity` and `add-netbox-object` skills for how to apply them here.
- **Go work:** the `golang-*` skills listed in docs/tooling.md section 1.3 apply if you have them installed. `gopls-lsp` gives you definitions, references and diagnostics.
- **Database work:** follow the `db-change` project skill for any change under `internal/store`. A hook blocks edits to generated files.
- **Library documentation:** use `context7` for third-party APIs instead of relying on memory.
- **Before opening a PR:** run the project review checklists in `docs/skills/code-review`, `docs/skills/security-review` and `docs/skills/silent-failure-review`. Claude Code's `/code-review`, `/security-review` and `pr-review-toolkit` silent-failure-hunter map to the same checklists; see [docs/adapters/claude-code.md](docs/adapters/claude-code.md#shortcuts-and-the-project-checklists).
- **Web UI changes:** check them in a real browser with the `playwright` plugin, and take design guidance from `frontend-design`.
- **Handoff:** read [docs/handoff/next-step.md](docs/handoff/next-step.md) and [docs/handoff/gotchas.md](docs/handoff/gotchas.md) before starting a step.
