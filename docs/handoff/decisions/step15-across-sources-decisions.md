# step15-across-sources-decisions

> Maintainer accepted all 9 step 15 decisions (2026-11-20): grouping by normalized identity, clashes by 'would hold', object outcomes, merged rows, output, records unchanged, cost, tests, ADR 0032

Agreed 2026-11-20 for roadmap step 15 `feat(compare): compare definitions across sources` (branch
feat/compare-across-sources from main 93af265), the last step of milestone 1. The maintainer accepted
every recommendation without changes. Full draft with examples: `.cache/step15/decisions.md`.

1. Grouping: key = type + identity as NetBox would store it (normalized through the spec, references
   by key), computed in Go from unique values; no migration; `identity` column stays raw. Objects in
   order of first definition (config order, format order); columns likewise, then NetBox. Defined
   twice = one object, a column each, a conflict. Derived manufacturers: one object. Scope: an object
   is in scope if any definition is; then all its definitions are read whole, compared, shown and
   recorded (absent included). Check per definition: whole absent iff unique values absent.
2. Clashes: two compared objects whose definitions would leave NetBox holding the same values for a
   non-identity uniqueness rule ("would hold" = own value where managed, NetBox's object's
   otherwise; unset/null doesn't apply; refs by key), unless the NetBox object one of them matches
   holds them already. Among compared objects only; computed from results alone. `--all` on empty
   NetBox makes the library's 4 manufacturer pairs conflicts.
3. Definition outcome vs NetBox as today (counts, records). Object: conflict if any definition is,
   defined twice, or clashes; else shared outcome. In step = candidate, no object differences.
   Exit 5 counts objects.
4. Columns per definition then NetBox; rows union in spec order, children in first-definition order
   then NetBox-only by key; child cells true / false (has parent) / unset (hasn't parent); differs
   across all; managed if any definition manages; derived if any; built by merging per-definition
   results, refusing differing NetBox sides.
5. Text: objects line after the sources table; not-in-step table per object with a line per
   definition (SOURCE, FROM); differences with a column per source (`src (1)`, `src (2)`). JSON: one
   object each; `duplicated_in`, `clashes`, definition columns gain outcome/in_step/differences/
   collisions; top-level `counts`; jq by column kind; `list` unchanged.
6. Records: per definition, today's JSON, no migration; decoding records is M3's; scopes replace as
   step 14; pulled-in definitions recorded; clashes/defined twice not recorded; load not recorded.
7. Cost: two copies default <= 0.8 / 1.05 / 2.2 s, --all <= 10 s, 1.75 GB, ~270 MB JSON; one copy
   within 10% of step 14; new case small NetBox + library + 33-device-type second source <= 0.65 s.
8. Tests: engine tables, fuzz up to 3 sources (oracles; merge == direct; alone == together), cmd with
   two Git sources, parity second source (one field changed, one template added).
9. ADR 0032; architecture Comparison engine, Storage, Web UI, decisions table; ADR 0013 stands.

**Why:** milestone 1's last "done when": two sources defining one device type shown side by side
with NetBox; records stay per definition so M3 pages rebuild objects from them.

**State (2026-11-23):** PR #33 open (6 signed commits, 42de81a..f3eebbb), every review done;
awaiting CI and the maintainer. Milestone 1 is done when it merges.

**How to apply:** follow these in the PR; flag any deviation found while building in the PR and the
state file `.cache/step15/state.md`. Related: [[step14-scope-decisions]],
[[step13-across-sources-decisions]], [[commits-are-standard]].
