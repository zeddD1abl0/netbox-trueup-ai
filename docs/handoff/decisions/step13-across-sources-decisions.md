# step13-across-sources-decisions

> Maintainer answers for roadmap step 13 (2026-11-18): M1 split into 13 lookup table, 14 scope, 15 across sources; web UI pages under 1 s

Agreed 2026-11-18. Step 13 as first planned ("compare definitions across sources") was split into three
steps after the maintainer questioned comparing whole sources. Full draft: `.cache/step13/decisions.md`.

**Why:** the maintainer wants web UI search and an object's comparison (NetBox + two sources) under 1 s
on a local deployment, whatever the number of sources. Loading a source may take a while in a
background job with a notice ("Not all devices defined in `<source>` are available yet"); NetBox calls may
take longer if the UI says so. Comparing all ~13,800 library definitions every run is noise (nearly all
absent; `--exit-code` always fails).

**How to apply:**

- Step 13 `feat(source): load each source's definitions into the database` (branch
  feat/source-definitions): a lookup table, one row per definition of each source's latest snapshot:
  internal ID, source, object type, identity (grouping key), manufacturer, model, slug, part number,
  path (null if derived), file digest, definition JSON. Upserts keep IDs. Per source: loaded snapshot,
  reader version, state (loading/ready/failed), problems. Loaded on fetch, and by list/compare when
  missing or written by another reader version; one transaction per source; full reload (~3 s).
  Format reader version with a golden test. `list` reads the DB and gains `--search TEXT`
  (manufacturer, model, part number, ignoring case); `compare` reads definitions from the DB.
- Matched sources as key columns, not arrays (the maintainer proposed an array; accepted the reasons:
  SQLite has none, no FK on elements, reverse lookups, cross-source writes). The primary is M2's link.
- Step 14 `feat(compare): compare what NetBox has, or what a selection names`: default scope
  candidates and conflicts; `--manufacturer`, new exact `--model`, `--all`; exit 5 only for what was
  compared; JSON `scope`; comparisons gain definition_id, outcome, netbox_id; default run removes
  absent records.
- Step 15 `feat(compare): compare definitions across sources`: grouping by type and identity,
  defined-twice and clashes (among compared objects) as conflicts, two-level outcomes, a column per
  definition, records per definition alone, objects built by merging records.
- ADRs 0029 (lookup table; pages read the DB), 0030 (scope), 0032 (across sources; 0031 went to
  Dependabot auto-merge on 2026-11-20). Milestone 1 grows
  to 15 steps.
- Measured: search 6/20/60 ms at 1/3/10 sources (SQLite LIKE), one object 0.1 ms, 22 MB per library
  copy, NetBox 11 requests 58 ms locally; reading the library 2.8 s and 350 MB.
- x/net and x/crypto advisories: not in these PRs (indirect deps, no Dependabot PR).

**State (2026-11-20):** step 13 is PR #26 (feat/source-definitions), merged 2026-11-19: code review rounds 1-10 (10 clean), silent-failure-hunter (3 fixed), security review (no
findings), 34 mutations, 10 min fuzz. Declined items in `.cache/step13/declined.md`. Step 14 merged as PR #27; step 15's prompt is
`.cache/next-session-prompt.md`.

Related: [[step12-ports-decisions]], [[step10-compare-decisions]], [[step6-store-decisions]],
[[step7-postgres-decisions]].
