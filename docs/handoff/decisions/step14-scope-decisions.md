# step14-scope-decisions

> Maintainer accepted all step 14 decisions (2026-11-19): unique_values column, NetBox reads unchanged, --model rules, scope JSON, comparisons by definition_id, load check, parity change

Agreed 2026-11-19 for roadmap step 14 `feat(compare): compare what NetBox has, or what a selection
names` (branch feat/compare-scope from main 1fc482c). Full draft: `.cache/step14/decisions.md`.
The maintainer accepted every recommendation without changes.

1. New column `definitions.unique_values`: the definition cut by its spec to identity, every
   uniqueness rule's fields, references to objects that stand on their own, and which are
   derived; same JSON shape as `definition`; written at load by a compare function. No index.
   In scope = cut-down's outcome isn't absent (whole differs only by child collisions).
2. NetBox reads unchanged (all manufacturers, device types of referenced manufacturers, children of
   compared candidates).
3. `--model` exact as NetBox would store it (trimmed), case included; same for `--manufacturer`;
   `--model` alone = every manufacturer's; with `--manufacturer` the cross product; a compared
   device type's manufacturer is compared with it; unknown name exit 4; `--all` + selection exit 2.
4. Text line after the summary in netbox scope only; JSON top-level `scope` after `ok`; source
   fields unchanged; usage.md absent jq uses `--all`.
5. Migration 00004 both engines: unique_values; comparisons keyed by definition_id (FK), old key
   columns dropped, outcome CHECK, rows joined or dropped. netbox/all scopes replace the source's
   records whole; selection replaces only its own. Two reads (unique values + load, then whole
   definitions by ID). RecordComparisons also checks the load (loaded_at, reader, settings).
6. Cost: default empty NetBox <= 0.5 s (1 copy), <= 1 s (2); 400 sample ~1-1.5 s; --all <= 3.8 s,
   672 MB.
7. Fuzz property in compare; store tests incl. migration; cmd tests per scope; parity test's repo
   holds more files than NetBox imports.
8. ADR 0030; architecture Comparison engine, Storage, Web UI.

**Why:** the maintainer's target user: a NetBox the maintainer expects to benefit has ~2,700
devices, 33 device types, 80 modules, 15 manufacturers, 35 device roles, 8 module type profiles.
So the default scope there compares ~48 definitions out of ~13,800.

**How to apply:** add a measurement case shaped like that NetBox (15 manufacturers, 33 device
types) beside the empty and 400-sample ones; keep the setup's counts out of the public repo
except as a generic "small NetBox" case. Module types and profiles are later milestones.

Related: [[step13-across-sources-decisions]], [[step10-compare-decisions]],
[[agent-environment-gotchas]].

**State (2026-11-20):** PR #27 merged 2026-11-20 as 236cc26 (feat/compare-scope: fdcd00b feat, e214b14/fcbdd94/56f3147/4e70c4d
fixes, 884e74a refactor, ce9a768 roadmap). Review rounds 1-5 (5 clean), silent-failure hunter (nothing
critical/high), security review (no findings), 33 mutations all killed, 10 min FuzzCompare. Declined items
in `.cache/step14/declined.md` and the PR. Measurements `.cache/step14/measurements.md`. Built beyond the
decisions: --all reads whole in one pass (the two-pass path cost 0.1-0.2 s); the parity test requires
imported definitions in step and only conflicts besides (NetBox collisions bring in e.g. Netgear/PLANET).
Open question flagged for M3: comparisons don't record which load they were made against.
During step 14 the maintainer said "Feel free to commit. Don't merge without me." Step 15's prompt:
`.cache/next-session-prompt.md` (step 14's kept as next-session-prompt-step14.md).
