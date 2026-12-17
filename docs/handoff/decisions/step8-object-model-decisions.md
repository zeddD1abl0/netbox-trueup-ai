# step8-object-model-decisions

> Maintainer's answers for roadmap step 8 (object model and device type specs, branch feat/object-model), given 2026-10-28

Answers the maintainer gave on 2026-10-28 for roadmap step 8 (`feat(model): add the object model and device type specs`, branch `feat/object-model`):

1. **Schema reading:** plain `encoding/json`, not kin-openapi. Spike on NetBox 4.7.2's 14.7 MB schema: plain 150 lines, 0 deps, ~0.1 s, 27 MB peak; kin-openapi v0.151.0 91 lines, 6 new modules, ~1.1 s, 438 MB allocated, 166 MB peak, and its `Validate` rejects NetBox's schema (`servers: [{url: ""}]`). The plain prototype's one bug: dropping the `nullable` beside an `allOf`.
2. **Schema source:** a trimmed snapshot committed (only spec endpoints and the components they reference, ~42 KB) that `make test` checks specs against; the integration test fetches the live schema from netboxtest, trims it the same way, fails on a difference, and `-update` rewrites it.
3. **Field scope:** every writable data field NetBox has; tags, custom_fields, owner, default_platform, front_image, rear_image and read-only fields listed as ignored with reasons. The contract test fails on a schema field neither declared nor ignored.
4. **Values:** own fixed-point Decimal (int64 coefficient + places; NetBox's DecimalFields reach 16 digits), own civil Date, choices as strings, explicit Null distinct from blank and from unset.
5. **Normalization:** declared in specs as field semantics (trim, blank-is-null, places, unordered sets), implemented once per kind in `model`.
6. **Generation:** generate choice values from the committed snapshot NOW, with `make generate`, checked by `make generate-check` (I had recommended later).
7. **Component templates:** test-only prototype specs (front port, rear port, inventory item templates) in a `_test.go` of `model/dcim`, checked by consistency and contract tests; the device type spec declares no child collections yet.
8. **Race on main** (`TestOneWaitForAMigration`, step 7: `time.AfterFunc` releases on a connection the cleanup closes): fix it in this PR, as a separate commit.

Also found: the expected `golang.org/x/net` Dependabot PR wasn't open on 2026-10-28 or 2026-10-30; #12 (mise-action) failed integration tests from that race plus a testcontainers reaper timeout; #13 (koanf 2.4.1 + modernc.org/sqlite 1.61.0) replaced #11 and passes.

1. After the reviews, the maintainer said the security review's two below-the-bar notes (a nil panic in `Choices` on a null schema, an unquoted type in an error) are fine to ignore.

Merged as #14 on 2026-10-31; this note is history now. State at 2026-10-30: branch feat/object-model, signed commits 44e5715 (race fix), cd8d1b2 (feat), 19da558, 83758d1, eb53dbf (three review rounds of fixes), 140f303 (roadmap: step 8 done in #14). PR expected to be #14. Left to the maintainer: running `make reference` in CI so citations are checked there. PR draft in `.cache/pr-step8.md`.

Related: [[step7-postgres-decisions]], [[agent-environment-gotchas]], [[project-ground-rules]].
