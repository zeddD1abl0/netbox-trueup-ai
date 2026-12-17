# AGENTS.md

Instructions for AI coding agents working on NetBox TrueUp AI. Human contributors should start with [CONTRIBUTING.md](CONTRIBUTING.md). Everything here applies to humans too; this file is just more explicit.

## Project

NetBox TrueUp AI is a Go server that keeps [NetBox](https://github.com/netbox-community/netbox) in step with YAML definitions held in Git repositories and, later, other sources. See [README.md](README.md) for the planned feature set.

**Status:** early development. The command tree, configuration and logging exist, integration tests can start a disposable NetBox, with or without netbox-branching, a NetBox client backs `netbox check`, `source fetch` fetches Git sources into a cache and records each fetch in a database, on SQLite or PostgreSQL, and `migrate` creates and migrates that database. `internal/model` holds the object model and the specs of manufacturers, device types and their console, power, interface, port and bay templates, with front ports' mappings nested in them, checked against NetBox's OpenAPI schema. `internal/format` reads devicetype-library's device types, as NetBox's own import reads them, into definitions, which `source fetch` loads into the database once per version, and `list` prints and searches from there ([ADR 0029](docs/adr/0029-keep-a-lookup-table-of-definitions.md)). `internal/compare` matches definitions to NetBox's manufacturers and device types by NetBox's uniqueness rules and compares them field by field, with their templates matched by name and front ports' mappings by position, which `compare` records: by default what NetBox has, matched first by each definition's unique values, or what `--manufacturer` and `--model` name, or everything with `--all` ([ADR 0030](docs/adr/0030-compare-what-netbox-has-by-default.md)). `compare` prints objects: every source's definitions of one object, grouped by type and identity, side by side with NetBox's, merged from each definition's own comparison, with definitions repeated in a source and objects that would clash as conflicts ([ADR 0032](docs/adr/0032-compare-definitions-across-sources-as-objects.md)). Inventory item templates, which NetBox has deprecated, aren't supported ([ADR 0028](docs/adr/0028-no-inventory-item-templates.md)). `internal/audit` and the store keep an append-only audit log, written in the transaction of each change it records, with the operating system user who acted; `source fetch` records the sources it adds, reconfigures, moves to a new version and removes, and `audit` lists them ([ADR 0034](docs/adr/0034-audit-what-changes-what-trueup-manages.md)). With `netbox.branching` on, the client requires netbox-branching 1.2.x, `netbox branches` lists what a run can target, and `netbox check --branch` and `compare --branch` read through a branch named on the command line, with comparisons recorded for main and each branch apart ([ADR 0036](docs/adr/0036-read-netbox-through-a-branch-named-on-the-command-line.md)). `internal/sync` decides what `import`, `follow` and `unlink` do to links, which say which NetBox objects TrueUp manages and what each follows: one link per NetBox object, serving main and every branch, to its primary definition's file, or NetBox, with requests for objects NetBox hasn't got as links without one; `import` compares with main and links candidates, requests absent objects and refuses conflicts, each change audited, and `links` lists them ([ADR 0037](docs/adr/0037-link-each-netbox-object-once-for-every-target.md)). `compare` compares each object a link claims, by the same rule, with the NetBox object the link names, by ID, with only the definition it follows managing its fields, and reports links whose definition has gone as orphaned and those whose NetBox object has gone as missing; linked objects join its default scope ([ADR 0038](docs/adr/0038-compare-linked-objects-by-id.md)). The client can write: it creates objects, one at a time or in an atomic batch, and updates one object at a time with `If-Match`, its ETag derived from what a listing read, never retrying, and says whether a failed write wasn't sent, was refused by NetBox, or may have been made; it writes only when made to, in a branch only the types netbox-branching branches, and `netbox check` asks NetBox with `OPTIONS` what the token may add and change, exiting with 5 when it can't write everything ([ADR 0039](docs/adr/0039-write-to-netbox-once.md)). `plan` builds a plan of what to write to bring every object links and requests claim in step, in main or a branch: creates, updates and links in dependency order, a front port's mappings cleared then set, missing manufacturers created and linked when applied, and objects NetBox would refuse blocked, with the ETags read and its sources' loads and files' digests for staleness; it records the plan in its target's one open run, superseding the run's ready plan, with each plan's own `--change` reference, and `run` lists, shows, finishes and abandons runs, all audited ([ADR 0040](docs/adr/0040-plan-in-runs-against-main-or-a-branch.md)). `apply` writes a plan, named by its number, to its run's target, and is the only command that writes to NetBox: one apply per NetBox at a time, under a lock that dies with its process; the plan checked current first; each write recorded as started before it is sent, never retried, and one whose outcome is uncertain settled by reading NetBox; every changelog message `TrueUp plan N by APPROVER`; and an apply interrupted recovered by reading NetBox. Links a branch run makes to objects main hasn't got name the branch, and abandoning the run gives them back; `history` lists the writes ([ADR 0041](docs/adr/0041-apply-plans-once-and-recover-by-reading-netbox.md)). With `netbox.branching` on, the commands that connect to NetBox and act on TrueUp's records first follow the branches TrueUp ran in or created, which a table of their own records: a branch merged, archived or gone has each link only it held serve every target where main, read by ID, holds its object, and given back where it hasn't, its open run finished, or abandoned if it wasn't merged, and its comparisons removed; a revert is recorded and moves nothing, and a branch recorded deleted that a plan finds again is open again. With `netbox.manage_branches` on too, `netbox branches create` creates a branch and waits until it is ready; TrueUp never deletes one ([ADR 0042](docs/adr/0042-follow-a-runs-branch-and-create-branches.md)). `permissions export` writes the NetBox permissions TrueUp's token needs, from the specs and the settings, as a JSON array for NetBox's permissions API ([ADR 0043](docs/adr/0043-export-the-permissions-trueups-token-needs.md)). [docs/usage.md](docs/usage.md) shows what the commands do today. The planned design is in [docs/architecture.md](docs/architecture.md) and the order of work in [docs/roadmap.md](docs/roadmap.md). Before assuming a component exists, check the code, [docs/adr/](docs/adr/) and [docs/tooling.md](docs/tooling.md).

**NetBox target:** 4.7 ([ADR 0003](docs/adr/0003-initial-netbox-target.md)). Your training data about NetBox may be out of date; verify against the reference source (below) or current documentation.

## Agent adapters

This file is the canonical guide for every agent, whatever model or harness runs it ([ADR 0005](docs/adr/0005-ai-first-development.md), [ADR 0044](docs/adr/0044-keep-agent-instructions-harness-neutral.md)). Harness-specific configuration is an adapter that points back here:

- **Claude Code:** [`CLAUDE.md`](CLAUDE.md) imports this file, and `.claude/` holds its settings, hooks and skills.
- **Other harnesses:** add an adapter file or directory for the harness that points back to this file and the project skills. Keep the rules here, not in the adapter.

Project skills, review checklists and durable decisions live in the repository, not in one harness's storage; [docs/agent-workflow.md](docs/agent-workflow.md) describes the layering.

## Commands

| Task | Command |
| --- | --- |
| Install the pinned toolchain | `make tools` (needs [mise](https://mise.jdx.dev)) |
| Build | `make build` |
| Test (with race detector) | `make test` |
| Integration tests, against a disposable NetBox and PostgreSQL (needs Docker) | `make test-integration`, and `make test-integration NETBOX_PROFILE=branching` for the NetBox with netbox-branching |
| Start or remove a disposable NetBox for manual testing | `make netbox-up` (`NETBOX_PROFILE=branching` for netbox-branching), `make netbox-down` |
| Regenerate the code generated from SQL and from schema snapshots, and check it | `make generate`, `make generate-check` |
| Refresh the specs' OpenAPI schema snapshots from a disposable NetBox, and regenerate (needs Docker) | `make schema` |
| Format | `make fmt` |
| Lint Go | `make lint` |
| Lint workflows and Markdown, scan for secrets | `make lint-repo` |
| Vulnerability check | `make vuln` |
| Everything CI runs, apart from the integration tests | `make check` |
| Fetch NetBox source for reference | `make reference` |

Run `make check` before proposing a pull request, and `make test-integration` if Docker is available, with `NETBOX_PROFILE=branching` too for anything that touches NetBox.

## Layout

| Path | Contents |
| --- | --- |
| `cmd/netbox-trueup-ai/` | Entry point and cobra commands |
| `internal/` | Application packages |
| `internal/model/` | The object model: generic objects, values, and specs of NetBox object types ([ADR 0008](docs/adr/0008-describe-object-types-with-specs.md)), read from NetBox's API (`DecodeAPI`) and written as it takes them (`EncodeAPI`); `model/dcim/` holds dcim's specs, `model/openapi/` reads NetBox's OpenAPI schema, and `model/spectest/` holds the tests every spec package runs ([ADR 0023](docs/adr/0023-check-specs-against-the-schema-with-plain-json.md)). See its README |
| `internal/netbox/` | The NetBox REST client, which finds netbox-branching's branches and reads through them, and writes when made to, which only `apply` and `netbox branches create` do, and the permissions TrueUp's token needs ([ADR 0019](docs/adr/0019-own-netbox-rest-client.md), [ADR 0036](docs/adr/0036-read-netbox-through-a-branch-named-on-the-command-line.md), [ADR 0039](docs/adr/0039-write-to-netbox-once.md), [ADR 0042](docs/adr/0042-follow-a-runs-branch-and-create-branches.md), [ADR 0043](docs/adr/0043-export-the-permissions-trueups-token-needs.md)) |
| `internal/netboxtest/` | The disposable NetBox: `compose.yaml`, with a `stock` profile and a `branching` one built from `branching/` with netbox-branching, and the package that starts it for integration tests, seeds it, and creates, merges, reverts, archives and deletes branches, as people do ([ADR 0035](docs/adr/0035-test-against-netbox-with-and-without-branching.md)). See its README |
| `internal/source/` | Sources: snapshots, file listings, path checks and limits for every kind ([ADR 0009](docs/adr/0009-source-kinds-and-format-adapters.md)); `source/git/` is the Git kind ([ADR 0020](docs/adr/0020-git-sources-with-go-git.md)), and `source/sourcetest/` serves a directory as a source for tests |
| `internal/format/` | Formats: definitions, problems, the YAML reader that reads files as PyYAML does, within limits, and JSON Schema validation ([ADR 0024](docs/adr/0024-read-source-files-as-pyyaml-does.md)); `format/devicetypelib/` is devicetype-library's format. See its README |
| `internal/compare/` | The comparison engine: matching definitions to NetBox's objects by its uniqueness rules, and comparing versions of an object side by side, with no I/O ([ADR 0025](docs/adr/0025-match-by-netbox-uniqueness-rules.md)). See its README |
| `internal/sync/` | What importing, following and unlinking do to links, what following a branch that has ended does to them (`FollowBranch`), and the planner (`Plan`), which builds a plan's operations from the objects compared, their links and NetBox's ETags, all with no I/O ([ADR 0037](docs/adr/0037-link-each-netbox-object-once-for-every-target.md), [ADR 0040](docs/adr/0040-plan-in-runs-against-main-or-a-branch.md), [ADR 0042](docs/adr/0042-follow-a-runs-branch-and-create-branches.md)) |
| `internal/apply/` | The executor: checks a plan is current, writes its operations in order, recording each write before it is sent and its outcome after, settles uncertain writes and recovers interrupted applies by reading NetBox ([ADR 0041](docs/adr/0041-apply-plans-once-and-recover-by-reading-netbox.md)). See its README |
| `internal/audit/` | The audit log's vocabulary: actors, among them the operating system user running a command, actions, results, events and filters, and the times `audit` takes ([ADR 0034](docs/adr/0034-audit-what-changes-what-trueup-manages.md)) |
| `internal/glob/` | Include and exclude patterns, with `**` |
| `internal/localdocker/` | Checks that tests' containers run on this machine's Docker and publish ports on 127.0.0.1 only, for `netboxtest` and `pgtest` |
| `internal/filelock/` | Operating system file locks, shared and exclusive |
| `internal/store/` | The storage interface: sources and snapshots, each source's definitions, comparisons, links, runs and plans, the branches runs use, and audit events; `store/sqlite/` and `store/postgres/` are the engines, each with its migrations, queries and sqlc's generated package, `store/engine/` chooses the engine, `store/storetest/` holds the tests every engine runs, and `store/postgres/pgtest/` starts PostgreSQL for them ([ADR 0011](docs/adr/0011-store-state-with-sqlc-and-goose.md), [ADR 0021](docs/adr/0021-forward-only-migrations-when-opening.md), [ADR 0022](docs/adr/0022-postgresql-schema-and-advisory-locks.md)) |
| `docs/` | Documentation. `docs/architecture.md` describes the design, `docs/roadmap.md` the planned steps, `docs/adr/` holds decision records, `docs/tooling.md` lists every tool and why it was chosen, and `docs/agent-workflow.md` describes how agents work on the project |
| `.github/` | CI workflows, Dependabot, issue and PR templates |
| `.claude/` | Claude Code adapter: project settings, hooks and skills |

## Rules

### Always

- Work on a branch and open a pull request. `main` only changes through merged PRs.
- Write commit messages and PR titles as [Conventional Commits](https://www.conventionalcommits.org): `type(scope): summary`, imperative mood, at most 72 characters. Types: `feat`, `fix`, `docs`, `refactor`, `perf`, `test`, `build`, `ci`, `chore`, `revert`.
- Sign every commit. If signing fails, stop and tell the human; don't work around it.
- Keep each PR to one logical change, with tests for any behaviour change.
- Update documentation in the same PR: `docs/tooling.md` for any new or changed tool or dependency, an ADR for any significant decision ([what counts](docs/adr/README.md)), and the README of any directory whose usage changes.
- Keep the attribution your tool adds to commits and pull requests, such as a `Co-Authored-By` trailer.

### Never

- Never commit secrets, tokens, or real hostnames, addresses or data from anyone's network. Use documentation values: `example.com`, `192.0.2.0/24`, `2001:db8::/32`.
- Never write to a NetBox instance other than a disposable local one (`internal/netboxtest`), and never run a sync against shared or production NetBox.
- Never push to `main`, approve a pull request, or merge one. A human maintainer does those, apart from Dependabot's routine updates, which merge themselves once every required check passes ([ADR 0031](docs/adr/0031-merge-routine-dependabot-updates-automatically.md)). A commit pushed to a Dependabot pull request turns its auto-merge off, so the maintainer merges it.
- Never bypass checks: no `--no-verify`, no `--no-gpg-sign`, no `-c commit.gpgsign=false`.
- Never weaken a CI check, linter rule or security setting to make a change pass. Explain the problem to a human instead.
- Never add a dependency without a reason in the PR description. Prefer the standard library.
- Never edit generated files by hand. Change the source and regenerate: for the database, change the migrations and queries and run `make generate`.

## Go conventions

- Format with `make fmt` (gofumpt and goimports).
- Wrap errors with context and `%w`: `fmt.Errorf("load source %q: %w", name, err)`. Either handle an error or return it, not both. No panics outside `main`.
- Functions that do I/O take a `context.Context` as their first parameter.
- Log with `log/slog` using structured key-value pairs. Never log secrets or tokens.
- Write table-driven tests using the standard library, plus `go-cmp` for comparing values. Call `t.Parallel()` where it's safe.
- Put packages under `internal/` unless they are deliberately public API.
- Commands follow [ADR 0018](docs/adr/0018-cli-conventions.md): results on stdout, everything else on stderr, `--output json` for scripts, and its exit codes.
- A new setting goes in the table in `internal/config/schema.go` and in [docs/configuration.md](docs/configuration.md). A secret uses the `config.Secret` type, so it can't be printed or logged.

## Matching NetBox behaviour

The comparison engine must treat fields the way NetBox does. Before writing a spec or comparison rules for a model or field, read NetBox's own code at the target version: `make reference` puts it in `.cache/reference/`. The `netbox-parity` project skill says where to look and how to check what you find. Cite the NetBox source you followed in the spec and in the PR description.

## Security

Treat everything from source repositories, YAML files, the web UI and NetBox responses as untrusted input. Vulnerabilities are reported privately; see [SECURITY.md](SECURITY.md).
