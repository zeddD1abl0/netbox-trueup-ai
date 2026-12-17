# Agent workflow and model-neutral development

**Status:** reviewed 2026-12-17. The canonical-versus-adapter split is recorded in [ADR 0044](adr/0044-keep-agent-instructions-harness-neutral.md); the changes below are being made in follow-up pull requests.

This document records how AI agents work on NetBox TrueUp AI, what is already
model-neutral, what is tied to one agent harness, and what to change so that a
different model or harness can do the work without losing the project's rules.
It is also the brief for a bounded architecture review of that workflow.

## Purpose

The project is AI-first ([ADR 0005](adr/0005-ai-first-development.md)). Most of
its code is written by AI coding agents, directed by a human maintainer who
reviews every change. The product, its rules and its decision records should
not depend on which model or harness wrote a change. The workflow around them
should make that true in practice.

## What is already model-neutral

- [`AGENTS.md`](../AGENTS.md) is the canonical, tool-neutral guide for agents.
  [ADR 0005](adr/0005-ai-first-development.md) already says so.
- [`CLAUDE.md`](../CLAUDE.md) imports `AGENTS.md` and adds only Claude Code
  specifics.
- The code, ADRs, [`architecture.md`](architecture.md), [`roadmap.md`](roadmap.md),
  tests and CI do not care which model wrote them.
- The step process is model-neutral: put design decisions to the maintainer
  before code, record them, write an ADR for significant decisions, test against
  a disposable NetBox, run mutations where they pay, and review before opening a
  pull request.

## What is tied to one harness today

| Where | What is coupled |
| --- | --- |
| [`tooling.md`](tooling.md) §1.1 | Names Claude Code as "the primary AI agent" and pins "Model: Claude Opus (current: Opus 5.5)… Sonnet is fine for routine edits". |
| [`README.md`](../README.md) | Says the code is written by AI coding agents "(currently Claude Code)". |
| [`CONTRIBUTING.md`](../CONTRIBUTING.md) | Points contributors at Claude Code, `CLAUDE.md` and `.claude/`. |
| [ADR 0005](adr/0005-ai-first-development.md) | Names Claude Code and the `claude-md-management` plugin. |
| [`tooling.md`](tooling.md) §1.2, §1.5, §1.7 | Plugin catalogue, "Checked-in Claude configuration", Claude-specific rejected tools. |
| `.claude/skills/` | Valuable domain knowledge (`netbox-parity`, `db-change`, `add-netbox-object`) lives in a Claude-specific path. |
| `.claude/hooks/` | Claude Code hook protocol: JSON on stdin, `CLAUDE_PROJECT_DIR`, exit 2. |
| `.claude/memory/` and user-scope memory notes | The handoff prompt depends on notes (`m2-plan-decisions`, `agent-environment-gotchas`, `step21/23/24-…`) that are not in the repository. |
| `.cache/next-session-prompt-stepNN.md` | Written in Claude Code idioms: "the Write tool", "a background agent's output file", "scratchpad", "my memory note", "Load the `netbox-labs` skills", "`/code-review high`", "the silent-failure hunter", "`pr-review-toolkit`". |
| Review gates | Depend on Claude Code built-ins and plugins: `/code-review`, `/security-review`, `claude-security`, `pr-review-toolkit`. |
| [`.gitignore`](../.gitignore) | `.cache/` is ignored, so step state, decisions, mutation scripts and handoff prompts are not versioned. |

## What to change

### 1. Make the canonical layer explicit and the adapters thin

- Keep [`AGENTS.md`](../AGENTS.md) canonical. Add a short "Agent adapters"
  section: `CLAUDE.md` and `.claude/` are one adapter; another harness gets its
  own adapter file or directory that points back to `AGENTS.md` and the project
  skills.
- Rewrite [`tooling.md`](tooling.md) §1.1 to talk about roles, not model names:
  a design/review model (strong reasoning), an implementation model (fast and
  cheap), and a mechanical model (docs, formatting, test runs). Keep a "models
  tested" table with dates and notes, clearly informational rather than
  prescriptive.
- Update [`README.md`](../README.md), [`CONTRIBUTING.md`](../CONTRIBUTING.md) and
  [ADR 0005](adr/0005-ai-first-development.md) from "currently Claude Code" to
  "for example Claude Code; see `docs/tooling.md` for adapters". Amend ADR 0005
  or add a short ADR recording that canonical instructions are harness-neutral,
  per-harness configuration is an adapter, and review gates are defined in the
  repository rather than by a vendor's slash commands.
- Split `tooling.md` into "agent-neutral" (skills content, review checklists,
  model roles) and "Claude Code adapter" (plugins, hooks, settings).

### 2. Move knowledge out of harness-specific storage

- Move the content of `.claude/skills/` to a neutral path, such as
  `docs/skills/` or `skills/`, and keep `.claude/skills` as a symlink or a thin
  pointer. The `SKILL.md` format is already close to a cross-tool convention;
  the path is the harness-specific part.
- Move durable memory notes into the repository, such as `docs/decisions/` or
  `.agents/memory/`, and treat `.claude/memory/` as a cache. At minimum, copy
  the notes the next step prompt references (`m2-plan-decisions`,
  `agent-environment-gotchas`, `step21/23/24-…`) into the repository so a new
  model can read them.
- Move handoff prompts and step state out of `.cache/` into a tracked location,
  such as `docs/handoff/step25.md` or `.agents/state/step25/`. `.cache/` should
  be scratch (reference source, logs, mutation copies), not the only copy of
  decisions.

### 3. Make the review gates harness-neutral

- Write the review passes as project skills or checklists: `code-review`,
  `security-review`, `silent-failure-review`, each with the concrete questions
  and the commands to run. Any model can execute them; Claude Code can still
  map `/code-review` to the same checklist.
- Keep the objective gates as the real enforcement: `make check`,
  `make generate-check`, `make test-integration` on both profiles, the mutation
  script, and CI. Those do not care which model ran.
- Replace "run `/code-review high` round after round" with "run the code-review
  checklist; repeat until a round finds no correctness bug in paths that run",
  and note the Claude Code shortcut in the adapter document.

### 4. Make hooks and guardrails portable

- Move guardrails that can live in git hooks or CI there: block commits on
  `main`, block `--no-verify`, and secret scanning (gitleaks already runs
  through lefthook). Those work for humans and any agent.
- Keep `.claude/hooks/format-go.sh` and `.claude/hooks/block-generated.sh` as
  thin Claude adapters. Make the underlying scripts take a path argument so
  another harness can call them, or rely on `make fmt` and
  `make generate-check`.
- Hooks are guardrails, not a security boundary; CI is the enforcement
  ([`tooling.md`](tooling.md) §1.5).

### 5. Make the handoff prompt a template, not a harness transcript

- Create a template with sections: state, decisions already made, what is done,
  what is next, gates, gotchas, open questions. Write tool names as outcomes
  ("edit files", "run a background command", "read the transcript") and put
  harness-specific mappings in the adapter document.
- Keep the "put design decisions to me before code" rule; it is the best
  model-neutral control the project has.
- For a smaller or faster model, shrink the step and make the definition of
  done a checklist that maps to commands. Put durable rules in `AGENTS.md` and
  the skills, and keep the prompt to the delta.
- Make [`AGENTS.md`](../AGENTS.md) more scannable: its Status paragraph is one
  very long block. Move detailed status to [`roadmap.md`](roadmap.md) and keep
  `AGENTS.md` to short bullets and links.

### 6. Model guidance

- Replace the Opus/Sonnet line with a role table: design/review,
  implementation, mechanical. Add a "models tested" table with dates and notes.
- Add a note that a model switch mid-step needs the state and decisions files
  and a fresh `make check` baseline.

## Proposed layering

```mermaid
flowchart TD
  A["AGENTS.md: canonical rules"] --> B["Harness adapters: CLAUDE.md/.claude, others"]
  A --> C["docs/skills: domain + review checklists"]
  A --> D["docs/handoff: state, decisions, next step"]
  B --> E["Agent session"]
  C --> E
  D --> E
  E --> F["Objective gates: make check, generate-check, integration, mutations, CI"]
  F --> G["Human review and merge"]
```

## Architecture review brief

This is the bounded review to run with a design/review model before the
workflow changes are made. It is a review of the existing design, not a
greenfield rewrite.

### Scope

1. **Product architecture.** Read [`architecture.md`](architecture.md), the ADRs
   in [`adr/`](adr/), and the code. Look for contradictions between the
   documents and the code, decisions that are missing an ADR, ADRs that no
   longer match what was built, and risks in the remaining roadmap (step 26
   onward, milestones 3 to 6).
2. **Workflow architecture.** Review the meta-layer described above: the
   canonical-versus-adapter split, the handoff artifacts, the review gates, and
   how a weaker or faster model is kept safe (small steps, machine-checkable
   gates, decision checkpoints).

### Inputs

- [`AGENTS.md`](../AGENTS.md), [`CLAUDE.md`](../CLAUDE.md),
  [`tooling.md`](tooling.md), [`architecture.md`](architecture.md),
  [`roadmap.md`](roadmap.md), and the ADRs.
- The project skills in `.claude/skills/`.
- The current step's state and decisions under `.cache/step25/` and the
  next-session prompt `.cache/next-session-prompt-step25.md`.
- The code and tests on `main` after step 25 merges.

### Questions

1. Which parts of the product architecture are under-specified or inconsistent
   with the code, and which need an ADR before the next milestone?
2. Which decisions in the remaining roadmap depend on assumptions that no
   longer hold?
3. Is the canonical-versus-adapter split the right boundary? What belongs in
   `AGENTS.md`, what belongs in a project skill, and what belongs in a harness
   adapter?
4. Which review gates can be made objective and machine-checkable, and which
   need a written checklist?
5. What is the smallest set of changes that lets a fast, cheap model do
   implementation work safely while a stronger model does design and review?
6. What should be tracked in the repository rather than kept in `.cache/` or a
   harness's memory?

### Constraints

- Do not re-litigate accepted ADRs without a concrete reason: cite the ADR and
  the new fact.
- Keep each pull request to one logical change.
- Do not weaken CI checks, linter rules or security settings.
- Prefer the standard library and existing tools; do not add a dependency
  without a reason.
- The review's output is findings and proposed changes, not a rewrite of the
  architecture.

### Outputs

- A short findings list, each with the file or ADR it concerns and a proposed
  change.
- A proposed order of work for the workflow changes, with the first pull
  request small enough to review in one sitting.
- Any ADR that should be written, with its number and title.
