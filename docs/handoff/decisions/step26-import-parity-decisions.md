# step26-import-parity-decisions

> Step 26 (create device types as NetBox's own import does): decisions accepted 2026-12-17; match the two objects by NetBox's uniqueness rules (the fields that would reject a merge), compare every other spec field with defaults included, report differences with an explicit allowlist for expected ones (allowlisted pass, anything else fails), two NetBoxes, no new ADR

## Step 26: create device types as NetBox's own import does

Step 26, `test(sync): create device types as NetBox's own import does`, branch `test/import-parity` from
`main` (`0b74789`). Full draft with findings and sources: `.cache/step26/decisions.md`; state:
`.cache/step26/state.md`.

**Answers (2026-12-17):** the maintainer proposed matching the two objects by the fields that would reject
a merge (NetBox's uniqueness rules), then comparing the rest and reporting differences (e.g. "The
description is missing") rather than failing on every difference, using the same comparison that matches
device types across sources. Confirmed: allowlisted differences are reported and pass, anything else
fails; the test uses two NetBoxes.

**Key findings:**

- `TestCompareParity` (`cmd/netbox-trueup-ai/compare_integration_test.go`) imports the test library (or a
  sample) through NetBox's own import (`netboxtest.Import`), then checks `compare` finds every definition
  in step, and that changing a field or template in NetBox makes exactly that difference appear. It proves
  comparison, not creation.
- `TestImportDefaults` (`internal/model/dcim/dcim_integration_test.go`) imports one device type with one of
  each component template through NetBox's own import and checks every omitted field gets the spec's
  `ImportDefault`/`Default`. It proves the specs' import defaults, not the planner or apply path.
- `TestNestedDefaults`, `TestValidationAgainstNetBox`, `TestNormalizationAgainstNetBox` and
  `TestMappingPositionsAgainstNetBox` prove the specs' defaults, validation, normalization and bounds
  against NetBox.
- The planner (`internal/sync/plan.go`) creates a request's object with every field its definition sets,
  the fields NetBox's import defaults differently from its API's (`Field.ImportDefault`), and its templates
  (`createBody`, `importDefaults`). The apply path writes creates in batches (`internal/apply`).
- `compare` matches a definition to NetBox's objects by the type's uniqueness rules (`compare.Compare`,
  ADR 0025) and only counts differences for fields the definition sets (`Managed`; `isDefault` in
  `internal/compare/children.go`). It does not compare two NetBox objects directly.
- The specs (`internal/model/dcim`) describe every field TrueUp manages, with `Default`, `ImportDefault`,
  `ImportRequired`, and `Ignored` for read-only, bookkeeping and out-of-scope fields. `Spec.DecodeAPI` reads
  NetBox's API answers through the specs; `Field.Normalize` and `model.Equal` compare values. Most
  references carry their key from `DecodeAPI`; the mapping's `rear_port` is a `ShapeID` reference, so its
  ID must be resolved to the rear port's name.
- The integration tests in `cmd/netbox-trueup-ai` share one NetBox and run in parallel (`t.Parallel()`).
  `TestCompareParity` imports the test library's real manufacturer names, so a new test using the same
  names would collide with it.
- `docs/architecture.md`'s "Two sets of defaults" risk says milestone 2 adds a parity test that creates the
  same files both ways and compares the results. This is that test.

**Decisions:**

1. **What "the same objects" covers.** The device type and its manufacturer, every component template in
   every collection (`deviceType.Children`: console ports, console server ports, power ports, power
   outlets, interfaces, rear ports, front ports, module bays, device bays), matched by key (name), and each
   front port's port mappings, matched by position. Every field the specs describe, defaults included:
   fields the file sets and fields it leaves out (both must hold the same value, e.g. `is_full_depth`
   false from the import, `part_number` "", `subdevice_role` null, an interface's `enabled` true,
   `mgmt_only` false, a port's `positions` 1, a mapping's `rear_port_position` 1). References within the
   device type (an outlet's `power_port`, an interface's `parent`/`bridge`, a mapping's `rear_port`)
   compare by the referenced template's key (name), not by NetBox ID. Derived values: the manufacturer's
   slug is compared to `model.Slugify(name)`; the device type's `slug` and `model` are the file's values in
   both objects. Out of scope: fields the specs ignore (read-only IDs, URLs, timestamps, counts,
   `default_platform`, `module_type`, `module_bay_types`, `front_ports` on rear ports), images
   (`front_image`, `rear_image`), inventory item templates (ADR 0028), and anything NetBox's import
   ignores (`_is_power_source`, `is_powered` metadata). The two objects share the same uniqueness fields
   (same manufacturer, model and slug), so the device type's `manufacturer` reference and each template's
   `device_type` reference are compared too, by key (name), and must match.
2. **How the comparison works and what it reuses.** Match the two objects by NetBox's uniqueness rules —
   the fields that would reject a merge: for a device type, manufacturer + model and manufacturer + slug;
   for a manufacturer, name and slug — using the same comparison engine that matches definitions across
   sources and against NetBox (`compare.Compare`, ADR 0025). Then compare every other field the specs
   describe, defaults included, and report differences (e.g. `description: NetBox's import "X", TrueUp
   ""`). A new integration test, `TestCreateParity`, in `cmd/netbox-trueup-ai` (e.g.
   `create_parity_integration_test.go`), reusing `libraryTree`, `importLibrary`, `parityEnv`/a variant for
   the second NetBox, `gitRepoWith`, `fetched`, `trust`, `runLinks`, `runPlanJSON`, `runApplyJSON`, and
   `nb.Get`. Build a `compare.Definition` from the NetBox-import object: every spec field set (including
   defaults, so `compare` treats every field as managed and compares it), children as `model.Children`
   without the parent `device_type` field, references converted to keys (the mapping's `rear_port` is a
   `ShapeID` reference, so its ID is resolved to the rear port's name), and a synthetic source/path. Pass
   the TrueUp object as `compare.Observed` (with its children and manufacturer). `compare.Compare` matches
   by uniqueness and returns the rows; the test checks `Outcome == Candidate` and reports the differing
   rows. The two objects must share the uniqueness fields, so one NetBox can't hold both: the test uses
   **two NetBoxes** — the shared NetBox for NetBox's own import (with a unique manufacturer prefix so the
   objects don't collide with other tests) and a second NetBox started for the test (`netboxtest.Start`,
   stopped in `t.Cleanup`) for TrueUp's apply — then compares across them. Exact library files, no
   deletes; the cost is a second NetBox start (~4 min, 1 GB) and the integration job time.
3. **The sample and how it is chosen.** Reuse `libraryTree`'s deterministic even sample: sorted device type
   paths, every `len/sample`-th, the same 400 as `TestCompareParity`'s `-parity-sample 400`. No random
   seed. In CI, the test library (20 device types) covers every component type, port mappings, references
   and odd values (decimals, dates, choices, long strings, unicode). The 400 sample is for breadth across
   the whole library. The test logs what the sample covers: device types, manufacturers, each component
   collection's count, port mappings, and the duration. The 400 sample is run by hand with
   `-parity-library "$PWD/.cache/devicetype-library" -parity-sample 400`, as the roadmap says. The test
   library runs in CI.
4. **What to do with each kind of difference.** The test reports every difference in a spec field, a
   child, a reference or a derived value, with its path and both values (e.g. `description: NetBox's
   import "X", TrueUp ""`). Expected differences are on an explicit allowlist, each with a reason (e.g. a
   field NetBox's import ignores, a known gap recorded in the spec's `Ignored`); allowlisted differences
   are reported and pass. Any difference not on the allowlist fails the test. No silent skips. A difference
   in a field the file sets, a default, a child, a reference or a derived value is a parity bug: fix the
   spec (`ImportDefault`, `ImportRequired`, `Default`, `Normalize`, `Validate`, `Ignored`), the format
   (`internal/format/devicetypelib`), the planner (`internal/sync`) or the apply path (`internal/apply`)
   in this step, with a test that would have caught it, and remove it from the allowlist. Expected
   differences, excluded by construction: fields the specs ignore (read-only, bookkeeping, images,
   inventory items, fields with no spec, anything NetBox's import ignores). The manufacturer's slug is
   compared to `model.Slugify(name)`; the device type's `manufacturer` and each template's `device_type`
   are compared by key (the same manufacturer/device type in both objects, since the two objects share the
   uniqueness fields). If a difference is a NetBox bug or a library quirk that can't be fixed: record it in
   the spec's `Ignored` with a reason (if the field is out of scope) or on the allowlist with a comment and
   a reference, and report it in the PR.
5. **How it relates to the existing parity and defaults tests.** Keep all existing tests; the new test
   complements them: `TestCompareParity` proves `compare` matches NetBox's import's objects (comparison);
   `TestImportDefaults` proves the specs' `ImportDefault`/`Default` match NetBox's import for one device
   type with one of each template (specs); `TestNestedDefaults` proves the REST API's defaults for mappings
   (specs); `TestValidationAgainstNetBox` and `TestNormalizationAgainstNetBox` prove `Validate` and
   `Normalize` match NetBox (specs); `TestCreateParity` proves TrueUp's `import` + `plan` + `apply` creates
   objects that match NetBox's own import's objects, field by field, defaults included, across the sample
   (creation). No existing test is replaced or weakened. If `TestCreateParity` finds a spec gap, fix the
   spec and `TestImportDefaults`/`TestValidationAgainstNetBox`/`TestNormalizationAgainstNetBox` as needed.
6. **How it runs (by hand, CI, both) and how long it may take.** Both: in CI on the test library (20
   device types) in the existing integration job, on both profiles (stock and branching); by hand on 400
   device types with `-parity-library` and `-parity-sample 400`, as the roadmap says. CI time: the test
   starts a second NetBox (~4 min, 1 GB) and runs 20 device types through NetBox's import and TrueUp's
   apply, then reads and compares. The integration job is ~20 minutes; this adds about 4-5 minutes. By
   hand: the 400-device-type run takes longer (the second NetBox start, 400 imports through NetBox's web
   UI, a plan and apply of ~400 device types + manufacturers + templates, then reading and comparing both
   sets). The test logs its duration and counts. The by-hand command should pass a longer `-timeout` (e.g.
   `-timeout 60m`), since `go test`'s default is 10 minutes. The test is parallel-safe: unique prefixed
   manufacturers in the shared NetBox, no shared names with other tests; the second NetBox is its own
   stack, stopped in `t.Cleanup`.
7. **Docs and ADRs.** No new ADR: the step is a test of existing decisions (ADRs 0008, 0023, 0024, 0025,
   0026, 0027, 0030, 0037, 0038, 0039, 0040, 0041, 0043); the test design (two NetBoxes, uniqueness
   matching, an explicit allowlist) is a test choice, not a durable architectural decision. Update
   `docs/roadmap.md` (step 26 as built, PR number in a commit after the PR opens), `AGENTS.md` (status:
   milestone 2 done, next milestone 3), `docs/architecture.md` (the "Two sets of defaults" risk: resolved
   by step 26's parity test), `docs/tooling.md` (the "NetBox's own YAML import" row: mention the creation
   parity test too), `internal/compare/README.md` (the parity test section: mention `TestCreateParity` and
   its by-hand run), and `docs/handoff/next-step.md` for the next step (M3 planning). `docs/usage.md`
   doesn't document the parity test's by-hand run today; the `internal/compare/README.md` does.

**Why:** the maintainer settles each step's design before code ([[m2-plan-decisions]]).

**How to apply:** follow these in step 26; flag deviations in the PR and `.cache/step26/state.md`. Related:
[[step25-export-permissions-decisions]], [[step22-plan-runs-decisions]], [[step23-apply-plans-decisions]],
[[step10-compare-decisions]], [[step11-component-decisions]], [[step12-ports-decisions]].
