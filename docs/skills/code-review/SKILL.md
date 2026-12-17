---
name: code-review
description: Review a change for correctness bugs in the paths that run, before opening a pull request. Use for any change, and repeat until a round finds no correctness bug in paths that run. Harness shortcuts such as Claude Code's /code-review map to this checklist.
---

# Code review

Review the change as a maintainer would: look for correctness bugs in the code paths that actually run, not style preferences. Repeat the review after each round of fixes, until a round finds no correctness bug in paths that run. Record every declined item with its reason, so later rounds don't re-litigate it.

## Before you start

- Read the change: `git diff origin/main...HEAD` (or `git diff --cached` for staged work). If the branch is not pushed, diff against the merge base with `main`.
- Read the changed files whole, and the callers and tests around them. A diff alone hides context.
- Run the objective gates first, so the review is about logic, not build errors:

  ```sh
  make check
  make generate-check
  ```

- If Docker is available and the change touches NetBox, the store or the CLI, run the integration tests on both profiles:

  ```sh
  make test-integration
  make test-integration NETBOX_PROFILE=branching
  ```

## Checklist

### Correctness

- Does every path that runs handle its errors, or return them? Is any error swallowed, ignored or turned into success?
- Are errors wrapped with context and `%w`? Is an error either handled or returned, not both?
- Do functions that do I/O take a `context.Context` first? Is cancellation respected?
- Are there nil dereferences, slice aliasing, integer overflow or map mutation races?
- Are transactions atomic? Are locks held for the right scope, and do two processes at once still behave?
- Are inputs validated before use: untrusted YAML, NetBox responses, paths, sizes, counts and limits?
- Does the change match NetBox's behaviour where it must? Is the NetBox source cited in the spec and the PR?
- Are generated files untouched? `make generate-check` must pass.
- Are CLI conventions followed: results on stdout, everything else on stderr, `--output json`, and the exit codes in [ADR 0018](../../adr/0018-cli-conventions.md)?
- Is the change scoped to one logical change, with no unrelated edits?

### Tests

- Do tests cover the new behaviour and its failure paths, not only the happy path?
- Would the tests fail if the fix were broken? Break the fix in a scratch copy and check, or add a mutation to the step's mutation script.
- Are tests table-driven, parallel where safe, and using `go-cmp` for value comparisons?
- Do integration tests run against the disposable NetBox only, never a shared or production one?
- Are fuzz invariants reachable, and do they fail when the code they guard is broken?

### Documentation

- Are the README of any changed package, `docs/usage.md`, `docs/architecture.md`, `docs/configuration.md` and `docs/roadmap.md` updated where they change?
- Is there an ADR for a significant decision? See [docs/adr/README.md](../../adr/README.md) and the `write-adr` skill.
- Is `docs/tooling.md` updated for any new or changed tool or dependency?
- Is `AGENTS.md` still accurate and scannable?

## Output

List each finding with its file and line, what is wrong, the consequence, and the fix. Separate correctness bugs from nits. Fix correctness bugs and re-run the gates. Decline a finding only with a reason, and keep the declined list in the PR and the step's state. Stop when a round finds no correctness bug in paths that run.

## Commands

```sh
git diff origin/main...HEAD
make check
make generate-check
make test
make test-integration
make test-integration NETBOX_PROFILE=branching
golangci-lint run --max-issues-per-linter 0 --max-same-issues 0
```
