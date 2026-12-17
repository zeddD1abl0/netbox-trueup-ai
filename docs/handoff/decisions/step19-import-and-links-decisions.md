# step19-import-and-links-decisions

> Step 19 (import and links): all 7 decisions accepted 2026-11-27; PR #42 open 2026-11-30 after 7 review rounds; links per NetBox object, follow the file, one table, ADR 0037

Step 19, `feat(sync): import definitions and link them to NetBox`, branch `feat/import-and-links` from main
51df4db (PR #41 merged). Full draft with findings: `.cache/step19/decisions.md`; state: `.cache/step19/state.md`;
declined review items: `.cache/step19/declined.md`.

**Answers (2026-11-27):** "They all sound correct to me." Accepted as drafted:

- 1a links per NetBox object, serving main and every branch; step 19 matches against main, no `--branch` (an
  object has one ID in every target; branch-only links come with step 23 as an added column). Deviation from the
  roadmap's "against a run's target", to say in the PR.
- 1b keyed by NetBox URL (`Info.URL`), type, ID; primary = source + type + path (follows the file), or identity
  for a derived definition; no FK to definitions/snapshots; orphaned links and requests stay (only unlink drops).
- 1c one `links` table, a request = netbox_id NULL; migration 00007_links on both engines.
- 2 `import [source...] (--manufacturer|--model|--existing|--all)`, scope required (exit 2); `unlink` by recorded
  object, no NetBox read; `follow SOURCE` / `follow --netbox`; `links` listing; exit 4 nothing recorded / names, 5
  refused.
- 3 outcome table; several sources' definitions refused unless one source named; unreadable source records
  nothing; invalid files reported (exit 4), rest imported.
- 4 compare again live, record no comparisons, check every compared source's load in the one transaction.
- 5 actions link.added, request.added, link.primary_changed, link.removed, request.withdrawn.
- 6 tests as drafted; 7 ADR 0037, new pure `internal/sync` for import's decisions.

**Why:** the maintainer settles each step's design before code ([[m2-plan-decisions]]), and expects designs may
change later, so don't over-build beyond step 19.

**How to apply:** follow these in step 19; flag deviations in the PR and `.cache/step19/state.md`. Related:
[[step18-netbox-branches-decisions]], [[step15-across-sources-decisions]], [[step16-audit-decisions]].

**State (2026-12-02):** PR #42 merged as a164409 (all checks green); step 20 is [[step20-compare-linked-decisions]]. Before merging: PR #42 open (2026-11-30), nine signed commits on `feat/import-and-links` from 51df4db:
ec5fbd8 feature, 4cf5055 round 1, b4be793 silent-failure fixes, 38e3b09/80aa6ac/5d74e95/32f6b7e/60e4320/07fbb50
rounds 2-7, 53c4373 roadmap, 0391d79 CodeQL fix (test details marshalled). CI all green at 0391d79 after a rerun (reaper flake). At 07fbb50: make check, both integration profiles 26/26, 65 mutations killed,
/security-review clean, round 7 no correctness bug. Beyond the decisions (in the PR): ChangeLinks decides inside
its transaction (links table lock on PostgreSQL); one claiming rule (`claimAll`: NetBox object, followed
definitions, recorded identity unless another object claims it; two claims refused); identity-only finds never
changed by import, follow switches them; a request's recorded object is refreshed with no audit event
(`LinkChange.Audited`); follow leaves unlinked objects out, refuses a switch to a definition another link
follows; --model makes --manufacturer narrow device types; NetBox URL key normalized. Declined items in
`.cache/step19/declined.md` and the PR. Step 20 prompt: `.cache/next-session-prompt-step20.md`.
