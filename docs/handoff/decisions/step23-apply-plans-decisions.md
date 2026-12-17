# step23-apply-plans-decisions

> Step 23 (apply plans): decisions 1-11 accepted 2026-12-10 with one change: changelog message is only 'TrueUp plan N by APPROVER'; apply PLAN by number, lock per NetBox, branch-only links, ADR 0041; PR #54 open 2026-12-14

Step 23, `feat(sync): apply plans`, branch `feat/apply-plans` from main 4088fe1 (PR #49, step 22, merged). Full
draft with findings and sources: `.cache/step23/decisions.md`; state: `.cache/step23/state.md`; declined review
items: `.cache/step23/declined.md`.

**Answers (2026-12-10):** one change, the rest taken as drafted (said so in the reply):

- 6 changelog message: "a change log message should be a reference to the specific plan in NetBox True Up (TrueUp
  plan 42 by Alice)". Every write's message is `TrueUp plan N by APPROVER` only; source, commit, file and change
  reference live in the plan's record. ADR 0041 replaces ADR 0007's list of what a message names; roadmap and
  architecture text follow. `plan --change` keeps its step 22 rules.

Accepted as drafted: 1 `apply PLAN` by number (not by run/--branch), applier = approver, one apply at a time per
NetBox (ADR 0010, not per target) by a process lock (PG session advisory, SQLite file lock) plus plan state
`applying`; import/follow/unlink of the NetBox and plan/run end of the run refused while applying. 2 pre-write
checks (release, NetBox version, branch ready, source reader/settings, file digests, links as the report recorded)
leave the plan ready, exit 4, nothing recorded; 412, mappings re-read, link op re-read stop as `stale`. 3 strict
order, template creates batched (≤100 objects, ≤256 KiB), standalone and updates one at a time, new package
`internal/apply`. 4 outcomes table, settle uncertain writes by reading NetBox after 10 s, recovery by `apply
--recover` or at `apply` start, main-protection hint on a 403 or a 400 without field errors. 5 `links.branch_schema_id`,
other targets see it as the request, abandon gives links back (`link.reverted`/`link.removed`), finish leaves them.
7 migration 00010 (plan states applying/applied/stale/failed, op results, branch column), no sync columns on
links. 8 exit 4 nothing written / 5 stopped part way, `history`. 9 `plan.applied`, `object.created`/`updated`
started+completed, `plan.recovered`. 10 tests as drafted. 11 ADR 0041.

**State (2026-12-14):** PR #54 open from `feat/apply-plans` (669f96f), after ten review rounds; deviations and
declined items in its body (`.cache/step23/pr-body.md`). Go/x/net bump is its own PR, #53 (maintainer's call,
2026-12-14). Step 24 prompt: `.cache/next-session-prompt-step24.md`.

**Why:** the maintainer settles each step's design before code ([[m2-plan-decisions]]).

**How to apply:** follow these in step 23; flag deviations in the PR and `.cache/step23/state.md`. Related:
[[step22-plan-runs-decisions]], [[step21-netbox-writes-decisions]], [[step19-import-and-links-decisions]],
[[design-against-open-source-netbox]].
