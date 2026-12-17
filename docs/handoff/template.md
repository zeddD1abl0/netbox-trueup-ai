# Handoff: STEP_OR_TASK

**Status:** DATE, branch, base commit, PR number and state
**Next step:** ROADMAP_STEP_OR_TASK

## State

- Repository state: branch, base commit, open PR, CI status.
- Environment: disposable NetBox running? Docker available? Tokens and caches?
- What is in progress, what is blocked, and what must be checked first.

## Decisions already made

- Link the durable notes in [`decisions/`](decisions/) and the ADRs they produced.
- List the decisions that constrain the next step, with the date and who decided.
- List declined items and their reasons, so later review rounds don't re-litigate them.

## What is done

- Bullet list of completed work, with commits, tests and gates.
- What was measured, fuzzed or mutated, and the results.

## What is next

- The next task, as a checklist of outcomes.
- The design decisions to put to the maintainer before code, each with a recommendation.
- The definition of done, mapped to commands.

## Gates

- `make check`
- `make generate-check`
- `make test-integration` with `NETBOX_PROFILE=stock` and `NETBOX_PROFILE=branching`
- The review checklists: [`code-review`](../skills/code-review/SKILL.md), [`security-review`](../skills/security-review/SKILL.md) and [`silent-failure-review`](../skills/silent-failure-review/SKILL.md)
- Mutations, fuzzing and measurements where they pay

## Gotchas

- Link [`gotchas.md`](gotchas.md) and list the traps most likely to matter for the next step.
- Note any known flakes and how to rerun them.

## Open questions

- Questions for the maintainer, each with a recommendation and the reason.
