# Handoff: roadmap step 26

**Status:** 2026-12-17. Step 25 merged as #56 (`56a4ec3`); the agent-workflow follow-ups merged as #57 (`0b74789`). Branch `test/import-parity` from `main`.
**Next step:** roadmap step 26, `test(sync): create device types as NetBox's own import does`, the last step of milestone 2.

## State

- Repository state: `main` is at `0b74789`; no open PR for step 26 yet.
- Environment: a disposable NetBox may still be running from step 25 (`make netbox-up NETBOX_PROFILE=branching`). It is disposable and goes with `make netbox-down`; start afresh if you need a clean NetBox. `make netbox-up` writes a new superuser token to `.cache/netbox/token`.
- Dependabot's routine updates merge themselves ([ADR 0031](../adr/0031-merge-routine-dependabot-updates-automatically.md)), so `main` can move under the branch. Rebase if it conflicts, and never push to a Dependabot branch.
- First, check that #56 and #57 are merged and CI is green. If a check failed, read the failing job's log and fix it before branching.

## Decisions already made

- The milestone 2 plan is in [`decisions/m2-plan-decisions.md`](decisions/m2-plan-decisions.md), with the step notes in [`decisions/`](decisions/).
- Step 25's decisions are in [`decisions/step25-export-permissions-decisions.md`](decisions/step25-export-permissions-decisions.md) and [`state/step25/decisions.md`](state/step25/decisions.md); its declined items are in [`state/step25/declined.md`](state/step25/declined.md).
- The project is designed against open-source NetBox but must work on NetBox Cloud and Enterprise too ([`decisions/design-against-open-source-netbox.md`](decisions/design-against-open-source-netbox.md)).
- The maintainer settles each step's design before code. Put the decisions below to the maintainer, each with a recommendation, and record the answers in `decisions/step26-import-parity-decisions.md`.

## What is done

- Milestone 1 (list and compare manufacturers and device types) is complete.
- Milestone 2 steps 16 to 25 are merged: audit log, test NetBox with netbox-branching, NetBox branches, import and links, compare linked objects, client writes, runs and plans, apply, follow a run's branch and create branches, and the permissions export.
- Step 25's `permissions export` writes the least-privilege token's permissions; the integration tests import them and apply a plan with a regular user's token. Step 26 can use the same pattern if it needs a non-superuser token, or the superuser token for NetBox's own import.
- The branching profile's PostgreSQL sets `max_connections=200`; the parallel integration tests exhausted the default 100. Keep the new tests' parallelism in mind.
- `netbox check` shares `specTypes`, `readTypes` and `writeTypes` with the export; a new spec type joins all of them.
- The existing parity test (`TestCompareParity`) imports the test library through NetBox's own import and checks that `compare` finds it in step; step 26 extends that idea to what TrueUp creates.

## What is next

Step 26 as the roadmap has it ([docs/roadmap.md](../roadmap.md), milestone 2):

- The same files imported through NetBox's own import and applied by TrueUp make the same objects, every field compared, defaults included. Run by hand on 400 device types sampled from the whole library.

Step 26 closes milestone 2. The next milestone is the web UI (M3).

### Read before proposing anything

- **ADRs:** 0008 (specs), 0023 (schema snapshots), 0024 (YAML as PyYAML), 0025 (matching by uniqueness rules), 0026 (children by key), 0027 (port mappings nested in their front port), 0028 (no inventory item templates), 0030 (compare what NetBox has by default), 0032 (compare definitions across sources as objects), 0037 (links), 0038 (compare linked objects by ID), 0039 (writes), 0040 (planning), 0041 (applying), 0043 (permissions export).
- **`docs/architecture.md`:** "Formats and validation", "Object model and specs", "Comparison engine", "Linking, planning and applying (M2)".
- **Code:** `internal/model` and `model/dcim` (specs, `DecodeAPI`, `EncodeAPI`, `Normalize`, `Validate`, `ImportDefault`, `ImportRequired`); `internal/format/devicetypelib` (how the library's files map to definitions, including the derived manufacturer and component lists); `internal/compare` (matching, grouping, side-by-side comparison); `internal/sync` (the planner, including how it sends NetBox's import defaults where they differ from its API's); `internal/apply` (how creates are written); `cmd/netbox-trueup-ai` (`compare`, `import`, `plan`, `apply`, and the existing parity tests `TestCompareParity`, `TestImportDefaults`, `TestNestedDefaults`, `TestValidationAgainstNetBox`, `TestNormalizationAgainstNetBox`); `internal/netboxtest` (`Import`, seeding, and the disposable NetBox).
- **NetBox 4.7.2** (`make reference`, then the `netbox-parity` skill): the import forms (`DeviceTypeImportForm`, the component import forms) and `BulkImportView._process_import_records` and `_save_object`; the serializers and model defaults, and where the import's defaults differ from the API's; how the import handles component templates, port mappings, references and derived values; what NetBox's import does with a file it refuses, and what it fills in for a field the file leaves out.
- **devicetype-library** (`.cache/devicetype-library`): the whole library, its schemas, and the 400-device-type sample.

### Questions the design has to answer

- **What "the same objects" means.** Every field of the device type and its component templates, defaults included; children matched by key; port mappings by position; references resolved; derived values (such as a manufacturer's slug) compared; what is out of scope (images, inventory items, anything NetBox's import ignores).
- **How to compare.** Reuse `compare` and the existing parity test, or a new test that imports a sample through NetBox's own import and applies the same files with TrueUp, then compares the two NetBox objects field by field. What the test reads from NetBox, and how it reports a difference.
- **The sample.** How to choose 400 device types from the whole library (deterministic seed, coverage of manufacturers, component types, port mappings, odd values), and how to run it by hand and in CI (or only by hand, as the roadmap says).
- **Differences.** What to do when the two objects differ: fix the spec, the format, the planner or the apply path; record a gap in the spec; or report it. Which differences are expected (for example, fields NetBox's import ignores) and which are bugs.
- **Existing tests.** How step 26 relates to `TestCompareParity`, `TestImportDefaults`, `TestNestedDefaults`, `TestValidationAgainstNetBox` and `TestNormalizationAgainstNetBox`; whether it replaces, extends or complements them.
- **Performance.** How long the sample takes, and whether it runs in the integration job or only by hand.
- **Docs and ADRs.** Does this need an ADR? What do `docs/usage.md`, `docs/architecture.md`, `docs/roadmap.md` and `AGENTS.md` say?

### Decisions to put to the maintainer, each with a recommendation

1. What "the same objects" covers, field by field.
2. How the comparison works and what it reuses.
3. The sample and how it is chosen.
4. What to do with each kind of difference.
5. How it relates to the existing parity and defaults tests.
6. How it runs (by hand, CI, both) and how long it may take.
7. Docs and ADRs: does this need one?

## Gates

- `make check`
- `make test-integration` with `NETBOX_PROFILE=stock` and `NETBOX_PROFILE=branching`, each from a `git archive HEAD` copy under `.cache/int-tree26-<profile>`, in the background, side by side (about 20 minutes each)
- The review checklists: [`code-review`](../skills/code-review/SKILL.md), [`security-review`](../skills/security-review/SKILL.md) and [`silent-failure-review`](../skills/silent-failure-review/SKILL.md)
- Mutations: break each fix in a copy of the tree under `.cache/mut`, and see its test fail. `.cache/step25/mutate.py` is a template: keep every mutation in it, including review rounds', so they can be rerun. Before a full run, check that every mutation's site is still found exactly once: fixes move them. A mutation that leaves a variable or import unused doesn't build, and proves nothing: keep it used. Check the mutation's test pattern covers the test meant to kill it.
- Declined review items: list each one in the PR with its reason, and keep a running list in `state/step26/declined.md`. Review rounds re-raise declined items. Give the reason once in the PR, and don't re-litigate them. When a round re-raises something the maintainer decided, cite the date of the answer.
- Docs to update: `docs/roadmap.md` with the real PR number, in a commit after the PR opens, and the docs decision 7 lists.

## Gotchas

[`gotchas.md`](gotchas.md) lists traps from earlier steps. The ones most likely to matter here:

- Never `cd` into `.cache/`, fetched trees or the integration copies; use absolute paths, or `make -C`, `go -C`.
- Two integration runs side by side can race on testcontainers' reaper ("unexpected container status removing"). Load can also fail the SQLite store's timing guard `snapshots_read_while_fetches_are_recorded` ("the reads saw 2 versions"), and `TestNetBoxCheckFails` "NetBox can't be reached" can meet a reused port under `go test ./...`. Rerun the failed package alone.
- TrueUp reads every `TRUEUP_` environment variable as a setting, so name a profiling or test variable otherwise.
- A measurement's config points `netbox.token_file` at `.cache/netbox/token`; never put the token in a config, since an error can print it.
- A tool call's JSON can turn `\uXXXX` escapes into literal characters: build Go escapes with `chr(92)` in a Python script, and check the result.
- go-cmp panics on unexported fields, so keep JSON result types that tests compare free of them.
- A test helper that does I/O takes `ctx` first.
- `tail` on a full test run's output can hide a failing package: grep for `FAIL` too.
- A background command's output file is its whole transcript: don't read it; wait for its completion notification.
- The GPG cache lasts about 10 minutes, shorter than a review round. Keep each commit message in `.cache/commit-step26*.txt` and stage beforehand. Commit with `timeout 90 git commit ...`: a timed-out pinentry otherwise hangs. If signing times out, stop and ask the maintainer to unlock it (`echo test | gpg --clearsign > /dev/null`), then retry. Ask once for several commits where you can. Check with `git log --show-signature -1`. Lefthook's lint reads the working tree, so stash unstaged changes that don't build before committing.
- This machine runs other projects' containers. Filter `docker ps`, and never touch them.

## Open questions

- None yet. Put step 26's design decisions to the maintainer before writing code.
