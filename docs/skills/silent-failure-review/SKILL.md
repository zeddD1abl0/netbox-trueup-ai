---
name: silent-failure-review
description: Find places where errors are swallowed, ignored or turned into success, especially in sync, comparison, apply, store and anything that reports a difference. A sync engine that swallows errors silently corrupts NetBox data. Use before opening a pull request, and for any change to error handling. Harness shortcuts such as Claude Code's pr-review-toolkit silent-failure-hunter map to this checklist.
---

# Silent-failure review

A sync engine that swallows errors silently corrupts NetBox data. Review the change for places where a failure is hidden, downgraded or reported as success. This is a focused pass over error handling, separate from the broader `code-review` checklist.

## Before you start

- Read the change: `git diff origin/main...HEAD`, and the error-handling code around it.
- Identify every operation that can fail: I/O, network calls, database writes, parsing, validation, serialisation, subprocesses and cleanup.
- Run the gates that catch some of these mechanically:

  ```sh
  make check
  golangci-lint run
  ```

## Checklist

### Errors that disappear

- Is every returned error checked? Look for `_ =`, `if err != nil { return nil }`, `if err != nil { continue }` without a record, and `defer` calls whose error is ignored.
- Is an error logged and also returned, or logged and then treated as success? Either handle it or return it, not both.
- Are errors wrapped with context and `%w`, so the caller can tell what failed and why?
- Are errors from `Close`, `Commit`, `Flush`, `Sync` or cleanup checked where they matter?
- Is context cancellation treated as a real failure, not as an empty success?

### Partial and batch failures

- Does a batch operation report every failed item, or stop and hide the rest?
- Does a partial write leave a clear record of what was written and what was not?
- Are retries bounded, and do they avoid hiding a permanent failure?
- Is an uncertain write settled by reading NetBox, rather than assumed to have succeeded or failed?
- Does a failed fetch, load, comparison or plan keep the last good state and report the failure?

### Reporting and exit codes

- Does the CLI exit non-zero when something failed, with the right exit code from [ADR 0018](../../adr/0018-cli-conventions.md)?
- Does JSON output include the failure, or does it silently omit the failed item?
- Does a warning stay a warning, and an error stay an error? Is a failure ever downgraded to a warning without a reason?
- Are errors in background work, goroutines or callbacks propagated to the caller?
- Does a test assert the failure path, not only the success path?

### Tests and mutations

- Do tests cover each failure path the change adds or touches?
- Would the tests fail if the error handling were removed? Break the handling in a scratch copy and check, or add a mutation to the step's mutation script.
- Do fuzz tests and integration tests check that errors are reported, not swallowed?

## Output

List each finding with its file and line, the error that is lost, the consequence (for example, a silent corruption or a false success), and the fix. Fix every finding that can hide a failure in a path that runs. Decline a finding only with a reason, and keep the declined list in the PR and the step's state.

## Commands

```sh
git diff origin/main...HEAD
make check
golangci-lint run
go test -race ./...
```
