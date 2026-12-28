# Development tooling

This document lists the tools, libraries, and AI skills used to build NetBox TrueUp AI, and why each was chosen. It doubles as a reference for setting up a complete development environment, including AI-assisted development with your own AI account.

**Audience:** human contributors and AI coding agents.
**Last reviewed:** 2026-12-17. Versions mentioned are current as of that date; `mise.toml`, `go.mod`, and the workflow files are the source of truth once they exist.

## Status legend

Each entry carries one of these statuses:

| Status | Meaning |
| --- | --- |
| **Use** | Decided. Introduced when the first feature needs it. |
| **Spike** | Preferred option. Confirmed (or replaced) by an Architecture Decision Record (ADR) after a short prototype. |
| **Later** | Wanted, but not needed for the first milestones. |
| **Optional** | Helpful for some contributors. Never required to build, test, or contribute. |

Any pull request that adds, removes, or replaces a tool updates this file in the same PR. Significant choices also get an ADR in `docs/adr/`.

## At a glance

| Area | Choice |
| --- | --- |
| Language | Go (latest stable; previous release also supported) |
| AI agent | Any agent following `AGENTS.md`; Claude Code is the checked-in adapter |
| NetBox access | Own thin REST client, driven by the target NetBox's OpenAPI schema |
| Storage | SQLite (single node) and PostgreSQL (HA) via sqlc + goose |
| Web UI | Server-rendered: templ + htmx, CodeMirror 6 for YAML editing, light/dark/NetBox themes |
| Config | cobra (CLI) + koanf (flags, env, file), plus settings edited in the UI |
| Quality | golangci-lint v2, `go test -race`, fuzzing, testcontainers-go |
| Supply chain | govulncheck, CodeQL, gitleaks, Dependabot, SBOMs, cosign, build provenance |
| Release | release-please (versions, changelog) + GoReleaser (binaries, packages, images) |
| Deploy targets | systemd, Windows Service, container image, Helm chart |
| Docs | Markdown, ADRs (MADR), Mermaid diagrams |

---

## 1. AI-assisted development

### 1.1 Agent

`AGENTS.md` (the cross-tool convention, see [agents.md](https://agents.md)) is the canonical agent guide. Any AI agent can contribute, whatever model or harness runs it. Harness-specific configuration is an adapter that points back to `AGENTS.md`; [ADR 0044](adr/0044-keep-agent-instructions-harness-neutral.md) records the split, and [docs/agent-workflow.md](agent-workflow.md) describes the layering.

| Role | Use for | Notes |
| --- | --- | --- |
| Design and review | Architecture, specs, comparison rules, security and correctness review | Use the strongest reasoning model available. Put design decisions to the maintainer before code. |
| Implementation | Features, tests, refactors and bug fixes | A fast, capable coding model. Keep steps small and let the objective gates check the result. |
| Mechanical | Documentation edits, formatting, test runs, mechanical refactors | A cheap, fast model is fine. |

Models tested (informational, not prescriptive):

| Date | Model | Harness | Notes |
| --- | --- | --- | --- |
| 2026-12-17 | Claude Opus 5.5 | Claude Code | Design, the comparison engine and reviews in milestones 1 and 2. |
| 2026-12-17 | Claude Sonnet | Claude Code | Routine edits. |

A model switch mid-step needs the step's state and decisions files and a fresh `make check` baseline.

**Harness adapters:** [Claude Code](https://github.com/anthropics/claude-code) (CLI or VS Code extension) is one adapter; its plugins, hooks, settings and shortcuts are in [docs/adapters/claude-code.md](adapters/claude-code.md). Another harness gets its own adapter that points back to `AGENTS.md`, `docs/skills/` and `docs/handoff/`.

### 1.2 Project skills

These live in [`docs/skills/`](skills/) and are versioned with the code. `.claude/skills` is a symlink to that directory, so Claude Code discovers them; another harness reads the same files. Each one is written when the code it describes first exists, so it documents a real procedure rather than a guess.

| Skill | Purpose |
| --- | --- |
| `add-netbox-object` | Checklist for teaching TrueUp a new NetBox object type or child collection (ADR 0008): its spec, schema snapshot and choices, tests against NetBox's defaults, import and validation, how each format reads it, how compare reads it from NetBox, the parity test and the docs. Written in roadmap step 12, from the object types of steps 8 to 12; override handling joins it in milestone 5. |
| `netbox-parity` | Before writing comparison rules for a field, look up how NetBox itself validates and serializes it in the pinned NetBox source (section 3.1). The aim is to match NetBox's behaviour, not guess at it. Written in roadmap step 8, from writing the manufacturer and device type specs. |
| `db-change` | Add a migration and queries for **both** SQLite and PostgreSQL, regenerate sqlc, extend the shared storage tests, and run them on both engines. Written in roadmap step 6; its PostgreSQL steps are required since step 7. |
| `write-adr` | Create a numbered ADR from the template, add it to the index, and link any ADR it supersedes. |
| `code-review` | Review a change for correctness bugs in the paths that run, before opening a pull request. Repeat until a round finds no correctness bug. |
| `security-review` | Review a change for security problems: injection, secrets, authentication, network, file and database access, and untrusted input. |
| `silent-failure-review` | Find places where errors are swallowed, ignored or turned into success, especially in sync, comparison, apply and store code. |

### 1.3 Third-party Go skills

From [samber/cc-skills-golang](https://github.com/samber/cc-skills-golang) (MIT). Install **only** this subset, at user scope (`~/.claude/skills/`), from a commit you have reviewed. The full plugin adds about 48 skills. Several of them push libraries this project doesn't use (testify, viper, the samber libraries, DI frameworks), which would steer agents the wrong way.

| Skill | Why |
| --- | --- |
| `golang-security` | Secure-coding guidance for injection, crypto, secrets, SSRF, and cookies. Already installed in the original environment. |
| `golang-safety` | Defensive coding against nil misuse, slice aliasing, and integer overflow. |
| `golang-error-handling` | Consistent error wrapping. The sync engine must never lose an error. |
| `golang-concurrency`, `golang-context` | Workers, cancellation, and graceful shutdown in a long-running HA service. |
| `golang-database` | Transactions, pooling, and migrations across two database engines. |
| `golang-testing` | Table-driven tests, fuzzing, goleak, integration tests. |
| `golang-lint` | golangci-lint v2 configuration. |
| `golang-continuous-integration` | GitHub Actions workflows for Go. |
| `golang-dependency-management` | `go.mod` hygiene and govulncheck. |
| `golang-observability` | slog, Prometheus metrics, OpenTelemetry. |
| `golang-spf13-cobra` | CLI command tree. |
| `golang-project-layout` | `cmd/` and `internal/` layout at bootstrap. |

Third-party skills are instructions that run with your agent's permissions. Read them before installing, and pin to a commit.

### 1.4 Harness adapters

- **Claude Code:** [docs/adapters/claude-code.md](adapters/claude-code.md) describes the plugins, checked-in settings, hooks and shortcuts. `CLAUDE.md` imports `AGENTS.md`; `.claude/` holds the adapter.
- **Other harnesses:** add an adapter file or directory that points back to `AGENTS.md`, `docs/skills/` and `docs/handoff/`. Keep the rules in `AGENTS.md`, not in the adapter.

### 1.5 Optional: NetBox MCP server

[netboxlabs/netbox-mcp-server](https://github.com/netboxlabs/netbox-mcp-server), pointed at your **local development** NetBox with a read-only token, lets the agent check real object shapes and field values while working. Configure it at user or local scope. Never commit its token, and never point it at production.

---

## 2. Core toolchain

| Tool | Status | Why |
| --- | --- | --- |
| [Go](https://go.dev) | Use | Required by the project brief. Single static binary for every target. `go.mod` declares the previous supported release so contributors on either supported Go version can build. CI tests both; releases use the latest. |
| [gopls](https://pkg.go.dev/golang.org/x/tools/gopls) | Use | Go language server for editors and agents (Claude Code via `gopls-lsp`). |
| [mise](https://mise.jdx.dev) | Use | One `mise.toml` pins every tool version, Go included. Local machines, the dev container, and CI all read it, so everyone runs the same versions. Uses checksum-verified backends where available. Go and Node take the latest patch release promptly, because those releases usually carry security fixes. Other tools wait until a release has been public for 7 days. |
| GNU Make | Use | Thin task runner (`make test`, `make lint`, `make generate`). Preinstalled on Linux and macOS, and well understood by humans and agents. Targets only wrap `go` commands, so Windows contributors can run those directly or use the dev container. |
| [Dev container](https://containers.dev) | Use | `.devcontainer/` gives a ready environment in VS Code or GitHub Codespaces: Go, mise tools, Docker-in-Docker, and the [Claude Code dev container feature](https://github.com/anthropics/devcontainer-features). |
| Git | Use | Version control. |
| [GitHub CLI](https://cli.github.com) (`gh`) | Use | Creating PRs and issues and checking CI from the terminal. Agents use it to open PRs. |
| Docker with Compose | Use | Runs the disposable NetBox for integration tests and for `make netbox-up` ([internal/netboxtest](../internal/netboxtest/README.md)), PostgreSQL for the storage tests (`internal/store/postgres/pgtest`), and later container builds. |
| [netbox-docker](https://github.com/netbox-community/netbox-docker) | Use | Standard way to run a disposable NetBox locally, at any version. We use its image (`netboxcommunity/netbox`, pinned by digest) and the environment variables its configuration reads, with a Compose file of our own in `internal/netboxtest`: smaller than netbox-docker's, with one Valkey, a worker only in the `branching` profile, and only on 127.0.0.1. |
| [netbox-branching](https://github.com/netboxlabs/netbox-branching) (test only) | Use | NetBox Labs' plugin for branches, under its Limited Use License, which TrueUp targets where NetBox has it ([ADR 0033](adr/0033-runs-against-main-or-a-chosen-branch.md)). The test NetBox's `branching` profile installs 1.2.4, the line for NetBox 4.7, into netbox-docker's image ([ADR 0035](adr/0035-test-against-netbox-with-and-without-branching.md)): from PyPI, wheel only, pinned by hash, with `uv pip install --require-hashes`, which netbox-docker's image ships. It has no dependencies. Built on this machine and in CI, never published; TrueUp itself never ships or imports it. Dependabot proposes its patch releases, and a maintainer reviews them. |
| [Node.js](https://nodejs.org) (current LTS) | Use | Runs markdownlint-cli2 and builds the web UI's JavaScript and CSS bundle with esbuild. Bundled output is committed, so a plain `go build` needs only Go. Node 20 is end-of-life. |

---

## 3. Application libraries

### 3.1 NetBox access and comparison

| Tool | Status | Why |
| --- | --- | --- |
| Own REST client (`net/http`) | Use | `internal/netbox`, a thin client that handles exactly what we need: the version check, v2 tokens, cursor pagination, filtered listings, timeouts, retries with backoff, size limits and TLS, and in milestone 2 `ETag`/`If-Match` for safe concurrent updates and bulk operations. We keep control of NetBox version support instead of depending on a generated SDK release (see go-netbox in section 9), and add no dependency. Confirmed by [ADR 0019](adr/0019-own-netbox-rest-client.md) with the milestone 1 client, which only reads. |
| NetBox's OpenAPI schema (`/api/schema/`), read with `encoding/json` | Use | Each NetBox object type is described by a hand-written spec (ADR 0008). A contract test checks every spec against the schema the target NetBox publishes: fields, writability, types, choices, nullability, lengths and bounds. `internal/model/openapi` reads it with the standard library alone, which in the step 8 spike was about ten times faster than kin-openapi and used a sixth of the memory, with no new dependency (see kin-openapi in section 9). Each spec package commits a trimmed snapshot in `testdata/openapi.json`, which `make test` checks specs against; integration tests check the snapshot against the disposable NetBox, and `make schema` refreshes it. Choice values are generated from the snapshot by `make generate` (`netbox-choices`), and checked by `make generate-check`. [ADR 0023](adr/0023-check-specs-against-the-schema-with-plain-json.md) records the measurements. |
| NetBox source at pinned tags (`.cache/reference/`, gitignored) | Use | `make reference` shallow-clones [netbox-community/netbox](https://github.com/netbox-community/netbox) at the supported version (4.7.2, see ADR 0003). Humans and agents read NetBox's own import and validation code there so our comparison logic matches it. |
| [devicetype-library](https://github.com/netbox-community/devicetype-library) | Use | Real-world YAML for fixtures and tests. Likely the first supported sync source. |
| Own comparison engine (`internal/compare`) | Use | Matches definitions to NetBox's objects by NetBox's uniqueness rules and compares them side by side, from specs, with no I/O and no dependency, and fuzzed against a plain reading of the rules. No diff or reconciliation library knows NetBox's rules, such as derived values that count only on create ([ADR 0025](adr/0025-match-by-netbox-uniqueness-rules.md)). |
| NetBox's own YAML import, in the disposable NetBox | Use | The parity tests import devicetype-library's files through NetBox's bulk import view, signed in with a web session (`netboxtest.Import`): `TestCompareParity` checks that `compare` finds them in step, and `TestCreateParity` checks that TrueUp's import, plan and apply create the same objects, every field compared, defaults included. It is the import the library is made for, so it is the reference for what a correct device type looks like in NetBox. |

### 3.2 YAML, schemas, and Git sources

| Tool | Status | Why |
| --- | --- | --- |
| [go.yaml.in/yaml/v3](https://github.com/yaml/go-yaml) | Use | Maintained path of the de-facto Go YAML library. Its `yaml.Node` API keeps comments and key order, which we need when users edit YAML in the UI and we write it back. `gopkg.in/yaml.v3` is frozen. Move to v4 once it leaves release candidate (v4.0.0-rc.8 as of November 2026). Used by the config loader to check that the config file is a mapping, by koanf's YAML parser, and by `internal/format`, which parses source files into its node tree and resolves every unquoted value itself, as PyYAML's `SafeLoader` does, since NetBox's YAML import and devicetype-library's tests read files that way and go-yaml resolves by YAML 1.2's rules ([ADR 0024](adr/0024-read-source-files-as-pyyaml-does.md)). |
| [santhosh-tekuri/jsonschema](https://github.com/santhosh-tekuri/jsonschema) (v6) | Use | Validates source files against the JSON schemas the source holds, such as devicetype-library's own, before anything is mapped. Draft 2020-12, which the library's schemas use for `if`/`then` and `dependentRequired`, with exact decimal numbers, Go's linear-time regular expressions, and the official test suite passed. Pinned at v6.0.3 (2026-06-28); it adds only `golang.org/x/text`, which TrueUp has already. Its default loader reads local files, so `internal/format` replaces it with one that refuses every URL, and registers each schema under its own `$id`. v6.0.3 panics on a number whose exponent `big.Rat` can't hold, fixed upstream but unreleased; TrueUp's reader keeps every number within a float64's range. Alternatives in [ADR 0024](adr/0024-read-source-files-as-pyyaml-does.md). |
| [go-git](https://github.com/go-git/go-git) (v6, beta) | Use | Clones source repositories in pure Go, so the container image and Windows builds don't need a `git` binary, and reads a commit's files from Git's object store without checking them out. v6 rather than the stable v5, because only v6 can ask a server to leave out large files (a partial-clone filter), which cuts devicetype-library's download from 871 MB to 489 MB at the default limit, and lets TrueUp set its HTTP client, redirect policy and allowed schemes for each fetch rather than for the whole process. Pinned at 6.0.0-beta.1 until 6.0.0, with betas taken through Dependabot. Measurements and the alternatives are in [ADR 0020](adr/0020-git-sources-with-go-git.md). Its go-billy v6 filesystem confines clones to their directory through `os.Root`. Tests serve repositories with go-git's own server, and with `git http-backend` where `git` is installed, since go-git's server can't filter. |

### 3.3 Storage

| Tool | Status | Why |
| --- | --- | --- |
| [modernc.org/sqlite](https://pkg.go.dev/modernc.org/sqlite) | Use | Pure-Go SQLite. No CGO, so cross-compiling for Windows, macOS, and arm64 stays trivial. At v1.60.1 (2026-09-29), which goose v3.29.0 also requires. It is SQLite's C code translated to Go, which the race detector slows about 25 times, so the storage tests take longer under `make test` than they would in production. |
| [pgx](https://github.com/jackc/pgx) (v5) | Use | The standard PostgreSQL driver for Go, pure Go, for databases that several hosts share. At v5.11.0 (2026-09-07), the version goose v3.29.0 requires, so it raised nothing in the module graph. sqlc generates code for its own interface (`sql_package: pgx/v5`), with `COPY` for file lists, and goose migrates through its `database/sql` adapter. `database.url` is read as pgx reads it, with libpq's parameters and environment variables ([ADR 0022](adr/0022-postgresql-schema-and-advisory-locks.md)). It brings pgpassfile, pgservicefile and puddle, all by its author, and `golang.org/x/text`. |
| [sqlc](https://sqlc.dev) | Use | Generates type-safe Go from plain SQL. One query set per database engine sits behind a shared Go interface, and a single test suite runs against both. SQL stays explicit and reviewable, with no reflection-based ORM. Pinned in `mise.toml` at 1.31.1 (2026-04-22), which mise installs from sqlc's GitHub releases through its aqua backend. Those releases publish no checksums or signatures, so mise can't verify the download beyond TLS. Only developers and CI run sqlc, and what it generates is committed, reviewed, and checked by `make generate-check`. |
| [goose](https://github.com/pressly/goose) | Use | Versioned migrations for both engines, embedded in the binary and applied, forward only, when a command opens the database ([ADR 0021](adr/0021-forward-only-migrations-when-opening.md)). At v3.29.0 (2026-10-11), through its `Provider` API, with no global state. Its own lockers cover PostgreSQL and MySQL, so SQLite takes a file lock instead. goose's `go.mod` lists many database drivers; only the packages TrueUp imports are built, but its requirements raise some test-only modules, such as moby's client, through Go's version selection. |
| [golang.org/x/sys](https://pkg.go.dev/golang.org/x/sys) | Use | File locks (`internal/filelock`): `flock` on Unix, `LockFileEx` on Windows, which the operating system releases when a process dies. They keep a SQLite database's schema from changing under a process that has it open, and make fetches of one source take turns. On Windows, the audit log's actor too (`internal/audit`): the account a process runs as, from its token, which `os/user` fails to give for some service accounts. From the Go team, and in the module graph already through other modules. |

### 3.4 Jobs and high availability

| Tool | Status | Why |
| --- | --- | --- |
| [River](https://github.com/riverqueue/river) | Spike | Durable job queue with built-in leader election, so only one node runs scheduled syncs in an HA cluster. Supports PostgreSQL and SQLite, matching our two backends. The spike confirms the SQLite driver works with our setup. Fallback: PostgreSQL advisory locks plus an in-process scheduler. |

### 3.5 Web UI

| Tool | Status | Why |
| --- | --- | --- |
| `net/http` (standard library) | Use | Go's built-in router handles method and path patterns, and its cross-origin protection (Go 1.25+) covers CSRF. No web framework dependency. The web server sets timeouts, a header limit, a body limit and security headers, and shuts down gracefully. |
| [templ](https://templ.guide) | Use | Type-checked HTML templates compiled to Go. Template mistakes fail the build instead of failing at runtime. Pinned at v0.3.1118 in `mise.toml` (the CLI) and `go.mod` (the runtime library); generated `*_templ.go` files are committed and checked by `make generate-check`. |
| [htmx](https://htmx.org) | Use | Interactive pages without a single-page-app framework. The UI stays server-rendered in Go, the JavaScript surface stays small, and contributors stay in one language. Pinned at 2.0.11 in `package.json`; configured with `allowEval` and `allowScriptTags` off so the strict Content Security Policy needs no `unsafe-eval`. |
| [CodeMirror 6](https://codemirror.net) (YAML language + merge view) | Spike | Editing YAML before sync and showing side-by-side diffs (source vs NetBox, original vs override). Much lighter than Monaco. The spike in step 41 closes it (ADR 0051). |
| [esbuild](https://esbuild.github.io) | Use | Bundles the small amount of JavaScript (htmx, CodeMirror plus glue) and CSS. Pinned at 0.28.2 in `mise.toml` and `package.json`; `scripts/build-web.mjs` builds `internal/web/assets/dist`, which is committed and embedded in the binary with `embed`. |
| [scs](https://github.com/alexedwards/scs) | Spike | Evaluated in ADR 0047; our own session table is the default, so sessions work across HA nodes without depending on a library's store. |
| [go-oidc](https://github.com/coreos/go-oidc) (v3) + `golang.org/x/oauth2` | Use | OpenID Connect sign-in for the web UI, with roles mapped from the identity provider's groups (ADR 0046, ADR 0047). go-oidc v3.22.0 does discovery, JWKS caching and ID token verification (signature, issuer, audience, expiry); `golang.org/x/oauth2` v0.38.0 does the authorization code exchange with PKCE S256. `github.com/go-jose/go-jose/v4` comes in indirectly through go-oidc. |
| SAML library (to be chosen) | Spike | SP-initiated SAML sign-in in milestone 3 (ADR 0046). XML signature handling is a common source of vulnerabilities, so the library must be maintained and well reviewed; candidates are compared in ADR 0052. |
| SCIM 2.0 endpoints (own code or a library, to be chosen) | Spike | Provisioning users and groups from the identity provider in milestone 3 (ADR 0046); a library and a small implementation of our own are compared in ADR 0053. |
| `golang.org/x/crypto/argon2` | Use | argon2id password hashing for local UI accounts. |
| `crypto/tls` (standard library) | Use | HTTPS listener, mTLS client certificate verification and TLS 1.2 or later, with no third-party TLS library (ADR 0050). |
| `crypto/aes` and `crypto/cipher` (standard library) | Use | AES-GCM encryption of secrets stored in the database, with a master key from the environment or a file (ADR 0048). |

### 3.6 Configuration, CLI, and service integration

| Tool | Status | Why |
| --- | --- | --- |
| [cobra](https://github.com/spf13/cobra) | Use | Command tree (`serve`, `migrate`, `permissions export`, `version`), help text, and shell completion. Its flag library, [pflag](https://github.com/spf13/pflag), is also used directly, to define a flag for each setting. Conventions for commands are in ADR 0018. |
| [koanf](https://github.com/knadh/koanf) (v2) | Use | Layers configuration with clear precedence: flags, then environment, then file, then database, then defaults (ADR 0012). Precedence is simply load order, so settings stored in the database fit in as one more layer, and loading layers separately shows where each value came from, which `config show` and the UI's read-only marking need. It also keeps key case, and reads every prefixed environment variable rather than only keys it already knows. viper was considered (section 9). We use the core module, the `env/v2` and `posflag` providers, and the YAML parser. We don't use the `file` provider: it exists mainly to watch files, pulling in fsnotify, and settings only change on restart. TrueUp reads the file itself, with a size limit and a permission check. If live reloading is ever wanted, the `file` provider is the way to do it. |
| `log/slog` (standard library) | Use | Structured logging. JSON output for containers, text for terminals. Logs go to stderr, so stdout carries only a command's result. |
| [`golang.org/x/term`](https://pkg.go.dev/golang.org/x/term) | Use | Password prompts in the CLI: `user create` and `user passwd` read a password without echo when standard input is a terminal, and one plain line from a pipe otherwise, so a password is never a flag or environment variable. |
| [golang.org/x/sys/windows/svc](https://pkg.go.dev/golang.org/x/sys/windows/svc) | Use | Native Windows Service support from the official Go module. |
| [go-systemd](https://github.com/coreos/go-systemd) (`daemon`) | Use | systemd readiness and watchdog notifications (`Type=notify`). |
| [prometheus/client_golang](https://github.com/prometheus/client_golang) | Use | `/metrics` endpoint: sync durations, object counts, errors. |
| [OpenTelemetry Go](https://opentelemetry.io/docs/languages/go/) | Later | Traces across fetches, comparisons, plans and NetBox calls, and metrics over OTLP alongside Prometheus. Planned for milestone 6. |

---

## 4. Code quality and testing

| Tool | Status | Why |
| --- | --- | --- |
| [golangci-lint](https://golangci-lint.run) (v2) | Use | One linter runner: staticcheck, gosec, errcheck, revive, and others. It also runs the formatters (gofumpt, goimports). Run locally and in CI with the same config, which sets the `integration` build tag so that integration tests are linted too. |
| [gofumpt](https://github.com/mvdan/gofumpt) | Use | Stricter `gofmt`, which ends formatting debates. Runs through golangci-lint. |
| `go test -race` | Use | Every CI test run uses the race detector. This is a concurrent server. |
| Go native fuzzing | Use | Fuzz the YAML parser, comparison engine, and override merge, where unexpected input does the most damage. |
| [go-cmp](https://github.com/google/go-cmp) | Use | Readable diffs in test failures. Test-only; never used in production code. |
| [testcontainers-go](https://golang.testcontainers.org) | Use | Integration tests start real containers: a disposable NetBox, and PostgreSQL for the storage tests. Test-only, core module only, so no PostgreSQL module: `pgtest` starts the image that `internal/store/postgres/pgtest/compose.yaml` pins, PostgreSQL 16, on 127.0.0.1, and gives each test a database of its own. The NetBox stack is defined once, in `internal/netboxtest/compose.yaml`, which `make netbox-up` runs with Docker Compose. `netboxtest` reads the same file and runs each service of the chosen profile with the core module, building the `branching` profile's image with it from the files it embeds, and rejects any Compose key it can't run the same way, so the two can't drift. It also imports moby's API types, which the core module's container options take. Integration tests carry the `integration` build tag, run with `make test-integration`, and have their own CI job. CI runs them against every supported NetBox version, which is 4.7.2 for now, with and without netbox-branching. Its reaper container, which removes what a crashed test leaves behind, publishes a control port on every interface while tests run; [the README](../internal/netboxtest/README.md#the-reaper) says how to keep it off a network you don't trust. |
| [goleak](https://github.com/uber-go/goleak) | Use | Catches goroutine leaks in a long-running service. |
| [Playwright](https://playwright.dev) | Use | End-to-end UI tests in CI from milestone 3. Agents can also use the Playwright MCP plugin interactively. |
| [lefthook](https://github.com/evilmartians/lefthook) | Use | Fast Git hooks from a single binary: block commits on `main`, format, lint changed files, gitleaks, commit-message check, and block pushes to `main`. Hooks are a convenience; CI and the main ruleset enforce the same checks. |

Generated code (sqlc, templ, bundled JS and CSS) is committed. CI regenerates it and fails if the result differs from what is committed. `make generate` regenerates sqlc's packages, the specs' choice values, templ's `*_templ.go` files and the esbuild bundle; `make generate-check` generates them afresh into a temporary copy and fails on any difference, a missing or left-over file included. It is part of `make check`, and a step in CI's "Lint and scan" job, which runs `npm ci` first. `make tools` installs the mise tools and runs `npm ci`.

---

## 5. Security and supply chain

| Tool | Status | Why |
| --- | --- | --- |
| [govulncheck](https://go.dev/doc/security/vuln/) | Use | Reports only the Go vulnerabilities our code actually calls. Runs in CI and on a schedule. |
| [CodeQL](https://codeql.github.com) | Use | GitHub code scanning for Go, JavaScript, and Actions workflows. Free for public repositories. |
| [gitleaks](https://github.com/gitleaks/gitleaks) | Use | Secret detection in the pre-commit hook and in CI, alongside GitHub's secret-scanning push protection. |
| [Dependabot](https://docs.github.com/en/code-security/dependabot) | Use | Update PRs for Go modules, GitHub Actions, Docker base images, the test NetBox's images in `internal/netboxtest/compose.yaml` and its netbox-branching in `internal/netboxtest/branching/requirements.txt`, and npm, with a 7-day cooldown on new releases (security updates aren't delayed). Native to GitHub, with no third-party app. It doesn't cover `mise.toml`, so tool pins there are bumped by hand. Patch and minor updates of Go modules and the test databases' images merge themselves once every required check passes, apart from prereleases, go-git's betas, the NetBox image and new Go releases in `go.mod`; the rest wait for a maintainer ([ADR 0031](adr/0031-merge-routine-dependabot-updates-automatically.md)). |
| [dependabot/fetch-metadata](https://github.com/dependabot/fetch-metadata) | Use | Reads what a Dependabot pull request updates, so the auto-merge workflow can choose which updates merge themselves ([ADR 0031](adr/0031-merge-routine-dependabot-updates-automatically.md)). Dependabot's own action. It refuses a pull request whose first commit isn't Dependabot's with a signature GitHub verified; the workflow checks every other commit itself. |
| Signed commits | Use | Every commit must carry a signature GitHub verifies (GPG or SSH). A ruleset enforces this on `main`, and a PR check enforces it for each commit in a pull request (ADR 0004). |
| [OpenSSF Scorecard](https://github.com/ossf/scorecard) | Use | Ongoing public score of the repository's security practices. |
| [actionlint](https://github.com/rhysd/actionlint) + [zizmor](https://docs.zizmor.sh) | Use | Lint GitHub Actions workflows for correctness and for security problems such as template injection and over-broad permissions. |
| Pinned actions | Use | Every third-party action is pinned to a full commit SHA. Workflow tokens default to read-only. |
| [Syft](https://github.com/anchore/syft) + [Grype](https://github.com/anchore/grype) | Use | Syft generates SBOMs for every release artifact and image (through GoReleaser). Grype scans images for known vulnerabilities. One vendor's toolchain for both. |
| [cosign](https://github.com/sigstore/cosign) | Use | Keyless signing of release checksums and container images. No signing keys to store or leak. |
| [GitHub artifact attestations](https://github.com/actions/attest-build-provenance) | Use | Build provenance (SLSA) for binaries and images, verifiable with `gh attestation verify`. |

---

## 6. Build, packaging, and release

| Tool | Status | Why |
| --- | --- | --- |
| [Conventional Commits](https://www.conventionalcommits.org) | Use | Structured commit messages (`feat:`, `fix:`, `docs:` and so on) that drive versioning and the changelog. |
| [action-semantic-pull-request](https://github.com/amannn/action-semantic-pull-request) | Use | PRs are squash-merged, so the PR title becomes the commit message. This check enforces the convention on the title. |
| [release-please](https://github.com/googleapis/release-please) | Use | Maintains a release PR with the next version and changelog. Merging it tags the release. Releases happen when a maintainer decides, not on every commit. |
| [GoReleaser](https://goreleaser.com) | Use | One config builds binaries for Linux, Windows, and macOS (amd64 and arm64), plus checksums, SBOMs, signatures, and multi-arch container images. |
| [nFPM](https://nfpm.goreleaser.com) (via GoReleaser) | Use | `.deb` and `.rpm` packages that install the binary, a hardened systemd unit, and a service user. |
| [distroless](https://github.com/GoogleContainerTools/distroless) static, `nonroot` | Use | Minimal runtime image with no shell or package manager, running as non-root. Possible because the binary is static (no CGO). |
| [GHCR](https://docs.github.com/en/packages/working-with-a-github-packages-registry/working-with-the-container-registry) | Use | Hosts container images and the Helm chart (OCI) next to the code. |
| [Helm](https://helm.sh) (v4) | Use | Kubernetes chart in `/helm`, for both single-replica SQLite and multi-replica PostgreSQL deployments. |
| [chart-testing](https://github.com/helm/chart-testing) + [kind](https://kind.sigs.k8s.io) | Use | Lint and install-test the chart on a throwaway Kubernetes cluster in CI. |
| [kubeconform](https://github.com/yannh/kubeconform) | Use | Validates rendered manifests against Kubernetes schemas. |
| [helm-docs](https://github.com/norwoodj/helm-docs) | Use | Generates the chart's values table in `helm/README.md` from `values.yaml` comments, so the docs can't drift. |

---

## 7. Documentation

| Tool | Status | Why |
| --- | --- | --- |
| Markdown in the repository | Use | Docs are versioned and reviewed with the code. Every directory a human would browse (`/helm`, `/docker`, `/deploy`, `/docs`) gets a `README.md`. |
| ADRs in [MADR](https://adr.github.io/madr/) format | Use | `docs/adr/NNNN-title.md` records each significant decision: context, options considered, outcome. This file says *what* we use; ADRs say *why* in depth. |
| [Mermaid](https://mermaid.js.org) | Use | Diagrams as text that GitHub renders inline and PRs can diff. |
| [markdownlint-cli2](https://github.com/DavidAnson/markdownlint-cli2) | Use | Consistent Markdown style. |
| [lychee](https://github.com/lycheeverse/lychee) | Use | Checks for broken links in the docs, in CI and on a schedule. |
| Docs website | Later | Decided when the docs outgrow browsing on GitHub. |

---

## 8. GitHub repository configuration

These settings are applied by a repository admin. They are listed here so the setup is reproducible for forks.

- **Ruleset on `main`:** require a pull request (no approval count, see ADR 0004), require status checks (Lint and scan, both Test jobs, Integration tests, Conventional title and Signed commits), require signed commits, linear history (squash merge only), and block force-pushes and deletion.
- **Pull requests:** allow auto-merge, which the Dependabot auto-merge workflow turns on for routine updates (ADR 0031).
- **Security:** private vulnerability reporting, secret scanning with push protection, Dependabot alerts and security updates, CodeQL.
- **Actions:** default `GITHUB_TOKEN` permissions set to read-only; workflows request write access per job.
- **Community files:** `README.md`, `LICENSE`, `CONTRIBUTING.md`, `SECURITY.md`, `CODE_OF_CONDUCT.md` ([Contributor Covenant](https://www.contributor-covenant.org)), `CODEOWNERS`, issue forms, and a PR template with a checklist for both human and AI-assisted contributions.

---

## 9. Considered and not chosen

| Option | Why not |
| --- | --- |
| [go-netbox](https://github.com/netbox-community/go-netbox) | Generated NetBox SDK, but its latest release targets NetBox 4.3 while NetBox is at 4.7. Depending on it would tie our NetBox version support to its release cadence. |
| [Diode Go SDK](https://github.com/netboxlabs/diode-sdk-go) | Write-only gRPC ingestion. It needs a Diode server, and the reconciler that decides what changes is not open source. Our product needs its own read, compare, and write loop. Could become an optional output later. |
| viper | The most familiar choice, and from the same organization as cobra. But its precedence order is fixed, with no place for settings stored in the database between the config file and defaults, and its merged view can't say which layer a value came from. It also lowercases every key, and `Unmarshal` ignores environment variables for keys it hasn't otherwise seen. Version 1.20 cut its dependencies considerably, so size is no longer the main reason. |
| GORM, ent | Reflection or heavy code generation that hides the SQL. sqlc keeps queries explicit and reviewable. |
| mattn/go-sqlite3 | Needs CGO, which complicates cross-compiling for Windows and arm64. |
| gopkg.in/yaml.v3 | Frozen. The same API is maintained at `go.yaml.in/yaml/v3`. |
| [goccy/go-yaml](https://github.com/goccy/go-yaml) | A second YAML library for the job `go.yaml.in/yaml/v3` already does, resolving unquoted values by YAML 1.2's rules just the same, where TrueUp needs PyYAML's ([ADR 0024](adr/0024-read-source-files-as-pyyaml-does.md)). |
| [xeipuuv/gojsonschema](https://github.com/xeipuuv/gojsonschema), [google/jsonschema-go](https://github.com/google/jsonschema-go), [kaptinlin/jsonschema](https://github.com/kaptinlin/jsonschema) | For validating source files: gojsonschema stops at draft-07, which lacks the `dependentRequired` devicetype-library's schemas use, and hasn't had a release since 2019; the other two are before 1.0 (v0.4.3 and v0.9.10 in November 2026) and less proven against the official test suite than santhosh-tekuri/jsonschema ([ADR 0024](adr/0024-read-source-files-as-pyyaml-does.md)). |
| React, Vue, or another SPA | A second toolchain and language, a larger client-side attack surface, and an API layer we don't otherwise need. |
| Monaco editor | Much heavier than CodeMirror 6 for the same YAML editing. |
| testify | The standard library plus go-cmp covers our needs with one fewer dependency. |
| testcontainers-go's compose module | It runs a Compose file directly, but brings in docker/compose, docker/cli, buildkit and containerd: 139 modules against about 50 for the core module, all for tests. Reading our one Compose file with the core module keeps a single definition of the test stack without them. |
| pre-commit (Python framework) | Adds a Python runtime to a Go project. lefthook is a single binary. |
| Task (go-task) | A good tool, but Make is already installed nearly everywhere. Revisit if Windows-native development becomes common. |
| Renovate | More capable than Dependabot (it can update `mise.toml`), but requires installing a third-party app with write access. Revisit if keeping tool pins current by hand becomes a burden. |
| Trivy | Capable scanner. Grype was chosen to stay on one SBOM toolchain with Syft. |
| [kin-openapi](https://github.com/getkin/kin-openapi) | Reads OpenAPI documents into a typed model. For checking specs against NetBox 4.7.2's schema, v0.151.0 added six modules, took about 1.1 s and 166 MB to load the 14.7 MB schema against 0.1 s and 27 MB for plain decoding, and its own validation rejects NetBox's schema, whose `servers` list has an empty URL. Plain JSON decoding needs about 330 lines of our own ([ADR 0023](adr/0023-check-specs-against-the-schema-with-plain-json.md)). |

---

## 10. Setting up a development environment

Once the bootstrap PRs land, most of this is automated by `mise.toml`, `.devcontainer/`, and `.claude/settings.json`.

**Fastest path:** open the repository in a GitHub Codespace, or in VS Code with "Reopen in Container". Then skip to step 4.

**Manual setup:**

1. Install Git, Docker with Compose, and [mise](https://mise.jdx.dev/getting-started.html).
2. In the repository, run `make tools` to install the pinned toolchain, including Go, and the web build's npm packages. Then run `make hooks` to install the Git hooks. You don't need to activate mise in your shell: `make` and the Git hooks find the pinned tools themselves, including when Git runs from an IDE or an AI agent.
3. Set up [commit signing](../CONTRIBUTING.md#signing-commits), and authenticate the GitHub CLI with `gh auth login`.
4. Choose an agent harness and follow its adapter. For Claude Code, follow [docs/adapters/claude-code.md](adapters/claude-code.md#setting-up-claude-code): install Claude Code, trust the folder, and install the plugins listed in `.claude/settings.json`. Another harness needs only an adapter that points at `AGENTS.md`, `docs/skills/` and `docs/handoff/`.
5. Optional: run a local NetBox with `make netbox-up` and set up the NetBox MCP server against it (section 1.5).
6. Run `make check` to confirm the environment works.
