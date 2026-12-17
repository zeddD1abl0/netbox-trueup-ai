# Project skills

These are the project's own skills: domain procedures and review checklists that any agent or person can follow. They live here, at a harness-neutral path, and are versioned with the code. `.claude/skills` is a symlink to this directory, so Claude Code discovers them; another harness reads the same `SKILL.md` files.

| Skill | Use for |
| --- | --- |
| [`add-netbox-object`](add-netbox-object/SKILL.md) | Teaching TrueUp a new NetBox object type or child collection: spec, schema snapshot, tests, format, compare, parity and docs |
| [`netbox-parity`](netbox-parity/SKILL.md) | Finding out how NetBox itself treats a model or field, from its source at the target release, before writing a spec or comparison rule |
| [`db-change`](db-change/SKILL.md) | Changing the database: a migration and queries for both SQLite and PostgreSQL, regenerating sqlc, and testing both engines |
| [`write-adr`](write-adr/SKILL.md) | Writing a numbered architecture decision record from the template and adding it to the index |
| [`code-review`](code-review/SKILL.md) | Reviewing a change for correctness bugs in the paths that run, before opening a pull request |
| [`security-review`](security-review/SKILL.md) | Reviewing a change for security problems: injection, secrets, authentication, network, file and database access, and untrusted input |
| [`silent-failure-review`](silent-failure-review/SKILL.md) | Finding places where errors are swallowed, ignored or turned into success |

Each skill is a directory with a `SKILL.md` file: YAML frontmatter with a `name` and a `description`, then the procedure. Keep the description specific enough that an agent can tell when to load it. Harness-specific shortcuts, such as Claude Code's `/code-review`, map to these skills in the adapter document, [docs/adapters/claude-code.md](../adapters/claude-code.md#shortcuts-and-the-project-checklists).
