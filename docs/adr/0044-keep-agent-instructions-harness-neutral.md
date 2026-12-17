---
status: accepted
date: 2026-12-17
decision-makers: "@zeddD1abl0"
---

# Keep agent instructions harness-neutral, with thin adapters

## Context and problem

The project is AI-first ([ADR 0005](0005-ai-first-development.md)): most of its code is written by AI coding agents, directed by a human maintainer who reviews every change. The rules, decision records and review gates should not depend on which model or harness wrote a change.

`AGENTS.md` is already the canonical, tool-neutral guide, and `CLAUDE.md` imports it. But much of the workflow around it is tied to Claude Code:

- `docs/tooling.md` names Claude Code as "the primary AI agent" and pins model names (Opus 5.5, Sonnet).
- `README.md`, `CONTRIBUTING.md` and ADR 0005 name Claude Code as the agent.
- Project skills live in `.claude/skills/`, and hooks in `.claude/hooks/` use Claude Code's protocol.
- Review gates depend on Claude Code built-ins and plugins (`/code-review`, `/security-review`, `claude-security`, `pr-review-toolkit`).
- Handoff prompts in `.cache/` use Claude Code idioms, and durable notes live in `.claude/memory/` or outside the repository.

A different model or harness can still contribute, but it has to reconstruct the rules and the review gates from a vendor's configuration.

## Decision drivers

- The same rules and quality bar whatever model or harness runs an agent.
- Human accountability for everything that ships.
- Review gates written down in the repository, which any agent or person can run.
- Objective gates (tests, linters, CI) as the real enforcement, not a harness's features.
- No lock-in to one vendor's agent, while keeping the best available model for design and review.
- A reproducible environment for contributors using their own AI account.

## Considered options

1. Keep Claude Code as the single supported harness and document it as such.
2. Keep a canonical, harness-neutral layer in the repository, with thin per-harness adapters.
3. Remove all harness-specific configuration and rely only on `AGENTS.md`.

## Decision

Chosen option: "Keep a canonical, harness-neutral layer in the repository, with thin per-harness adapters."

- **Canonical layer.** `AGENTS.md` is the canonical guide for every agent. It states the rules, commands, layout and conventions. Harness-specific files are adapters that point back to it.
- **Adapters.** `CLAUDE.md` and `.claude/` are the Claude Code adapter. Another harness gets its own adapter file or directory that points back to `AGENTS.md` and the project skills. Adapters hold only what the harness needs: settings, hooks, plugin lists and shortcuts.
- **Project knowledge in neutral paths.** Project skills, review checklists, the handoff template and durable decisions and gotchas live in the repository at harness-neutral paths. A harness-specific path is a pointer or a thin wrapper, not the only copy.
- **Review gates in the repository.** Code review, security review and silent-failure review are written as project skills or checklists with concrete questions and commands. Any model can run them. Claude Code's `/code-review`, `/security-review` and plugins may map to the same checklists, but they are shortcuts, not the definition.
- **Objective gates are the enforcement.** `make check`, `make generate-check`, `make test-integration` on both NetBox profiles, mutation scripts and CI do not care which model ran. Hooks are guardrails, not a security boundary.
- **Model guidance by role.** `docs/tooling.md` describes roles (design and review, implementation, mechanical) rather than pinning model names. A "models tested" table is informational.
- **Durable state in the repository.** Step state, decisions, declined items and gotchas are tracked in the repository. `.cache/` is scratch: reference source, logs and mutation copies.
- **Handoff prompts as a template.** A handoff prompt records state, decisions, what is done, what is next, gates, gotchas and open questions, in outcomes rather than harness tool names. Harness-specific mappings belong in the adapter document.

This amends ADR 0005's "Public agent instructions" bullet and its consequence about the `claude-md-management` plugin. ADR 0005 remains accepted for AI-first development.

### Consequences

- Good, because a different model or harness can follow the same rules, skills and review gates without reconstructing them from Claude Code configuration.
- Good, because review gates are reviewable files in the repository, and the objective gates stay the enforcement.
- Good, because model guidance describes what a model is for, not which vendor's model to buy.
- Good, because durable decisions and gotchas survive a change of harness or a cleared cache.
- Bad, because each harness needs a small adapter kept in step with `AGENTS.md`.
- Bad, because moving skills, checklists and handoff artifacts out of `.claude/` and `.cache/` takes follow-up pull requests, and links to the old paths must be updated.
- Bad, because a harness's built-in review commands may do more than the project checklists; the checklists must be kept good enough to stand alone.

## Pros and cons of the options

### Claude Code as the single supported harness

- Good, because it needs no new structure and the existing configuration works as it is.
- Bad, because contributors using another model or harness must reconstruct the rules and gates, and the project's knowledge is tied to one vendor's paths and protocols.

### Canonical layer with thin adapters

- Good, because the rules, skills and gates are harness-neutral and versioned with the code.
- Good, because Claude Code keeps its plugins, hooks and shortcuts as an adapter.
- Bad, because there is one more boundary to maintain: what belongs in `AGENTS.md`, what in a project skill, and what in an adapter.

### Only `AGENTS.md`, no harness configuration

- Good, because there is nothing harness-specific to maintain.
- Bad, because harnesses need their own configuration for hooks, permissions and plugins, and contributors would each reinvent it.

## More information

- [docs/agent-workflow.md](../agent-workflow.md): the workflow review, the layering and the follow-up changes.
- [docs/tooling.md](../tooling.md): tools, model roles and the Claude Code adapter.
- [ADR 0005](0005-ai-first-development.md): AI-first development.
