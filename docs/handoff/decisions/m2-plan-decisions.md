# m2-plan-decisions

> Milestone 2 plan accepted 2026-11-23: steps 16-26, branches opt-in (branching off, protect_main on, manage_branches off), runs, no merge command, docs PR first with ADR 0033

Milestone 2 ("import and sync manufacturers and device types") planned and accepted 2026-11-23, after
PR #33 merged (9e84cd8) and closed milestone 1. Draft with all revisions: `.cache/m2/decisions.md`;
state: `.cache/m2/state.md`. Rules on NetBox editions: [[design-against-open-source-netbox]].

**Steps (accepted):** 16 audit log ([[step16-audit-decisions]]); 17 test NetBox with netbox-branching
(merge refused by branching's `merge_validators`, a test-only refusal of writes to main); 18 find and read
NetBox's branches (settings, detection, `netbox branches`, `--branch` on check and compare); 19 import and
links; 20 compare linked objects; 21 client writes; 22 runs and plans (`--branch`, `--change`, finish,
abandon); 23 apply (with `history`); 24 follow a run's branch, and create and delete branches; 25
permissions export; 26 parity of created device types. 16, 17, 21 can start at once.

**Branches (maintainer's answers):**

- Don't abandon main-only users (the maintainer dropped branching in their own deployment). Settings under
  `netbox`: `branching` (default off: every run writes to main), `protect_main` (default on: with branching
  on, runs use branches only and main isn't offered), `manage_branches` (default off: TrueUp may create a
  branch for a run, and delete only branches it created; docs say what it involves). Names approved.
  **Changed 2026-12-15 (step 24):** TrueUp creates branches but never deletes them (deleting is NetBox's); Branching
  and Branch Management are separate features. See [[step24-follow-branches-decisions]].
- Warn when NetBox has netbox-branching (`/api/status/` plugin list) but `branching` is off. Never warn that
  main "may" be protected (NetBox Changes' `protect_main` isn't visible): when a write to main is refused
  for protection, say so then, in a well-worded error naming the settings.
- A run: "true-up this branch (or main) of this NetBox", ending when the person finishes or abandons it.
  Abandoning leaves main untouched and discards the run's branch-only state.
- No `merge` command: merging is a human act in NetBox (after a change request where required), so the
  person confirms what's merged. TrueUp sets up the branch (if allowed), checks its status, records the
  merge (no longer offers to delete it: 2026-12-15).
- A superuser token writing to main despite protection, with `protect_main` off, is the operator's choice;
  the generated permission set never includes the bypass right.
- Verified in netbox-branching 1.2.4 (`.cache/netbox-branching-1.2.4`): branches share main's ID sequence
  and merges replay creates with their IDs, so links survive a merge; branch names are unique.

**Also accepted:** a `docs(roadmap): plan milestone 2` PR first, with ADR 0033 (design against open-source
NetBox; runs against main or a chosen branch, people merge; supersedes ADR 0017 and the change request
part of 0016); step 16 branches from main meanwhile and rebases. M1 open items: comparison loads to M3,
derived slug to M10, failed sources block rather than drop, creates send NetBox's import defaults where
they differ from the API's (step 22, proved by 26). Deletes of orphans, overrides, audit retention: not
in M2. Change references fold into 22 and 23.

**Why:** M2's "done when": import, apply, compare in step, audit, stale plans, and with branching on and
main protected a run writes only into its branch, which a person merges in NetBox.

**State (2026-12-04):** planning PR #34 merged 2026-11-23 (8db1c37): roadmap M2, ADR 0033,
architecture, tooling. Step 16 merged 2026-11-25 (#36, 6e3256e); see [[step16-audit-decisions]]. Step 17
(test NetBox with netbox-branching): merged 2026-11-27 (#37, 4742456), see
[[step17-branching-netbox-decisions]]. Step 18 (find and read branches): merged 2026-11-27 (#41, 51df4db), see
[[step18-netbox-branches-decisions]]. Step 19 (import and links): merged as a164409, see
[[step19-import-and-links-decisions]]. Step 20 (compare linked objects): merged as bf2cd79, see
[[step20-compare-linked-decisions]]. Step 21 (client writes): merged as 9e9b1a3, see
[[step21-netbox-writes-decisions]]. Step 22 (runs and plans): merged as 4088fe1, see [[step22-plan-runs-decisions]]. Step 23 (apply):
decisions accepted 2026-12-10, see [[step23-apply-plans-decisions]].

**How to apply:** follow these in each step; flag deviations in the PR and `.cache/m2/state.md`.
Related: [[step15-across-sources-decisions]], [[commits-are-standard]].
