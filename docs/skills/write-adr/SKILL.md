---
name: write-adr
description: Create a numbered architecture decision record from the template, add it to the index, and link any ADR it supersedes. Use when a change adds a runtime dependency or replaces a tool, changes how data is stored or the schema strategy, changes a public interface, changes the security posture, or adds or drops a supported platform, database or NetBox version.
---

# Writing an architecture decision record

An architecture decision record (ADR) captures one significant decision: the problem, the options considered, what was chosen and what follows from it. They explain why the project is the way it is, to future contributors and to AI agents. The rules and the index are in [docs/adr/README.md](../../adr/README.md).

## When to write one

Write an ADR in the same pull request when a change:

- adds a runtime dependency or replaces a tool;
- changes how data is stored, or the database schema strategy;
- changes a public interface: CLI, configuration, HTTP API or file formats;
- changes the security posture: authentication, permissions, secrets or supply chain;
- adds or drops a supported platform, database or NetBox version.

When in doubt, write one. A short ADR costs little; a forgotten reason costs a lot.

## Steps

1. **Find the next number.** List `docs/adr/` and take one past the highest number. Numbers are never reused.

2. **Copy the template.** Copy [docs/adr/template.md](../../adr/template.md) to `docs/adr/NNNN-short-title.md`, with a kebab-case title.

3. **Fill in the frontmatter.** Set `status` (`proposed` or `accepted`), `date` (today, `YYYY-MM-DD`) and `decision-makers` (the maintainer's GitHub handle).

4. **Write the record.** Keep it short and link to issues and pull requests for detail:
   - **Context and problem:** what situation forces a decision?
   - **Decision drivers:** what matters most when choosing?
   - **Considered options:** the real alternatives, numbered.
   - **Decision:** the chosen option, and the concrete rules that follow from it.
   - **Consequences:** what becomes easier and what becomes harder.
   - **Pros and cons of the options:** why each alternative was or wasn't chosen.
   - **More information:** links to issues, pull requests, documentation or experiments.

5. **Add it to the index.** Add a row to the table in [docs/adr/README.md](../../adr/README.md) with the number, title and status.

6. **Link what it supersedes or amends.** If the ADR supersedes an earlier one, set the old ADR's status to `superseded by ADR-NNNN` and link it from the new ADR. If it amends part of an accepted ADR, say so in the new ADR and note it on the old ADR's index row. Accepted ADR bodies are not edited, apart from fixing typos and broken links.

7. **Link it from the docs it affects.** Update `docs/roadmap.md`, `docs/architecture.md`, `docs/tooling.md`, `AGENTS.md` or a package README where the decision changes what they say.

8. **Check it.** Run `make lint-repo` and `make check`. Cite the ADR in the pull request description.

## Rules

- One decision per ADR. If a change makes several significant decisions, write one ADR for each, or split the change.
- Record the options that were really considered, not straw men.
- State the date and who decided, so later readers can tell when a decision was made and by whom.
- Don't rewrite history: to change a decision, write a new ADR that supersedes the old one.
