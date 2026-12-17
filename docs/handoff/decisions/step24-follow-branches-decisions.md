# step24-follow-branches-decisions

> Step 24 (follow a run's branch, create branches): all accepted 2026-12-15; TrueUp creates branches (for scheduled true-ups) but never deletes them; Branching and Branch Management separate; one main-read rule for merged/deleted

Step 24, `feat(sync): follow a run's branch, and create branches`, branch `feat/follow-branches` from main dfbaf32
(PR #54, step 23, merged; #53 merged). Full draft with findings and sources: `.cache/step24/decisions.md`; state:
`.cache/step24/state.md`; declined review items: `.cache/step24/declined.md`.

**Answers (2026-12-15):**

- The maintainer asked where branch management came from. It was my suggestion: ADR 0017 (2026-10-23) had TrueUp
  create and merge a branch per plan; M2 revision 3 kept creating as an opt-in toggle. Their own requirement
  (revision 2) was choosing an existing branch from NetBox's list.
- **Keep create:** "given that we're angling for scheduled true-ups, I would keep create."
- **Drop delete:** "Delete is a different thing, and I think that specifically should be in the NetBox realm."
  TrueUp never deletes a branch: no delete command, no deletion hints, no `delete_branch` permission. This replaces
  ADR 0033's "delete the branches it created" and the roadmap's "offers to delete"; step 24's title drops "and
  delete". TrueUp still follows deletions people make in NetBox.
- **Two features:** "Branching" (`netbox.branching`: choose existing branches, use them, follow them) and "Branch
  Management" (`netbox.manage_branches`: create branches), so branching can be on without management: "a
  'moderator' to create branches, etc. and then have 'workers' use the branches". In M2 the setting is a per-config
  switch; NetBox's `add_branch` on the token is the real gate; M4 roles add "create branches" as its own action.

**Then (2026-12-15): "Sounds good. I accept."** Accepted as drafted (with create kept, delete dropped):

- 1 follow at the start of compare, import, follow, plan, apply (after recovery) and netbox branches, with
  netbox.branching on; nothing followed = no request; failures warn and change nothing; no new command.
- 2/3 one rule for merged, archived and deleted: read main by the branch-only links' IDs; main has it -> link for
  every target (`link.promoted`), else given back (as abandon). Open run finished on merge, abandoned when deleted
  unless main showed it merged. Branch's comparisons removed. A revert is recorded (`branch.reverted`), links not
  moved back (reported missing in main). Archived = merged through the API.
- 4 no new lock: following refused while a plan of the NetBox is applying or interrupted; apply recovers,
  follows, then begins.
- 5 `netbox branches create NAME [--change] [--wait 10m]`, own command, unattended; 7 a `branches` table
  (migration 00011), no new run/link columns; RecordPlan refuses a branch recorded merged/archived/deleted.
- 8 CLI as drafted (following logged on stderr only); 9 events branch.created (started/completed),
  branch.merged/reverted/deleted, link.promoted, link.reverted/removed naming the plan that made each link, and
  `run abandon` switched to the same (settles step 23's declined item).
- 10 netboxtest gains MergeBranch/RevertBranch/ArchiveBranch/DeleteBranch through the API with the superuser
  token (test-only stand-ins for a person; revisits step 17's "no merge helper"); pure decision fn + fuzz.
- 11 ADR 0042.

**Review answer (2026-12-15):** "reopen it when next used": NetBox answers 404 alike for a branch deleted and one the
token can't see (constrained view permission), so a branch recorded deleted that `plan --branch` finds ready in
NetBox is recorded open again (`branch.restored`, a warning), its abandoned run and given-back links staying as they
are; recorded-deleted branches still aren't followed (no extra reads). Commits cc7fa5e..831f2fe made 2026-12-15. PR #55 opened 2026-12-16 (head d59f77d), after five review rounds.

**Why:** the maintainer settles each step's design before code ([[m2-plan-decisions]]).

**How to apply:** follow these in step 24; flag deviations in the PR and `.cache/step24/state.md`. Related:
[[step23-apply-plans-decisions]], [[step17-branching-netbox-decisions]], [[design-against-open-source-netbox]].
