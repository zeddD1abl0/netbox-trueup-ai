# Handoff artifacts

This directory holds the durable state, decisions and gotchas that a new session or a different model needs to continue the work. It is part of the canonical, harness-neutral layer described in [docs/agent-workflow.md](../agent-workflow.md) and [ADR 0044](../adr/0044-keep-agent-instructions-harness-neutral.md).

| Path | What it holds |
| --- | --- |
| [`template.md`](template.md) | The handoff template: state, decisions, what is done, what is next, gates, gotchas and open questions |
| [`next-step.md`](next-step.md) | The handoff for the next step of work |
| [`decisions/`](decisions/) | Durable decisions, working rules and maintainer answers, one note per step or topic |
| [`gotchas.md`](gotchas.md) | Non-obvious tool, environment and harness behaviour learned while working on the project |
| [`state/`](state/) | Step and milestone state: what was done, what is in review, what is next |

## How to use it

- **At the end of a step**, update [`next-step.md`](next-step.md) from [`template.md`](template.md). Write outcomes, not harness tool names: "edit files", "run a background command", "read the transcript". Put harness-specific mappings in the adapter document, such as [docs/adapters/claude-code.md](../adapters/claude-code.md).
- **When the maintainer settles a design**, record the answers in `decisions/`, with the date and who decided. Link the ADR it produced.
- **When you learn a trap**, add it to [`gotchas.md`](gotchas.md), with the step and date.
- **As the step progresses**, keep its state in `state/stepNN/` (`state.md`, `decisions.md`, `declined.md`). Keep mutation scripts and logs in `.cache/`, which is scratch.
- **Keep the prompt to the delta.** Durable rules belong in [`AGENTS.md`](../../AGENTS.md) and [`docs/skills/`](../skills/); the handoff points to them rather than repeating them.

`.cache/` is scratch: reference source, logs, mutation copies and integration trees. `.claude/memory/` is a cache and a pointer; the durable copy lives here.
