---
name: security-review
description: Review a change for security problems, especially anything touching authentication, secrets, network, file or database access, or untrusted input. Use before opening a pull request, and for any change to the NetBox client, store, sources, formats, CLI or web UI. Harness shortcuts such as Claude Code's /security-review or claude-security map to this checklist.
---

# Security review

Treat everything from source repositories, YAML files, the web UI and NetBox responses as untrusted input. The project's security posture is in [AGENTS.md](../../../AGENTS.md#security) and [SECURITY.md](../../../SECURITY.md). Hooks are guardrails, not a security boundary; CI and the code are the enforcement.

## Before you start

- Read the change: `git diff origin/main...HEAD`. Commit or stage work first if your harness's review tool only reads commits.
- Identify the trust boundaries the change crosses: source files, Git remotes, NetBox responses, the database, the filesystem, the network, the CLI and the web UI.
- Run the objective scanners:

  ```sh
  make vuln
  make lint-repo
  golangci-lint run
  ```

## Checklist

### Injection and untrusted input

- Is SQL built only from parameters (`?` for SQLite, `$1` for PostgreSQL), never from strings? Does sqlc keep every query parameterised?
- Is any shell command built from untrusted input? Prefer `exec.Command` with separate arguments, never a shell string.
- Are file paths confined to their intended root, with `..`, symlinks and absolute paths handled? Does Git source reading use `os.Root` or equivalent?
- Are URLs and redirects restricted to allowed schemes and hosts? Is TLS verified? Are response sizes, timeouts and retries bounded?
- Is HTML escaped by `templ`? Is any user input written into a template, attribute or script without escaping?
- Are YAML, JSON and schema inputs bounded in size, depth and node count, and validated before use?

### Secrets

- Are tokens, passwords and keys kept in `config.Secret` or equivalent, never printed, logged or included in errors?
- Are secrets read from files with safe permissions, and never committed? Are `.env*`, key files and `secrets/` excluded?
- Does any test output, error message or JSON result include a token or a real hostname? Use documentation values (`example.com`, `192.0.2.0/24`, `2001:db8::/32`).
- Does `gitleaks` pass? Are fake tokens obviously fake and low-entropy?

### Authentication, authorisation and NetBox

- Does the change keep the least-privilege permission set? Does it ever need `delete`, `merge`, `revert`, `archive`, `sync`, `migrate`, `bypass` or superuser?
- Are NetBox writes made only through `apply` and `netbox branches create`, only to a disposable local NetBox in tests, and never to a shared or production instance?
- Are NetBox responses treated as untrusted: validated, bounded and never executed?
- Are branch permissions and `netbox check` still consistent with the permissions export?

### Data and audit

- Is the audit log append-only, written in the same transaction as the change it records, with the operating system user who acted?
- Are transactions atomic, and are locks held for the right scope? Can a crash leave partial state?
- Is PII or sensitive data kept out of logs and error messages?

### Supply chain and configuration

- Is any new dependency justified in the PR description, pinned, and checked by `govulncheck`? Prefer the standard library.
- Are CI checks, linter rules and security settings unchanged or strengthened, never weakened?
- Are GitHub Actions pinned to full commit SHAs, with read-only default permissions?

## Output

List each finding with its severity, file and line, the exploit or failure scenario, and the fix. Fix high and critical findings before opening the PR. Decline a finding only with a reason, and keep the declined list in the PR and the step's state.

## Commands

```sh
git diff origin/main...HEAD
make vuln
make lint-repo
golangci-lint run
govulncheck ./...
gitleaks git --redact --no-banner
```
