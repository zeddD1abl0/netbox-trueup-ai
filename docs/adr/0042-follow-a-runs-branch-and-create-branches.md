---
status: accepted
date: 2026-12-15
decision-makers: "@zeddD1abl0"
---

# Follow what becomes of a run's branch, and create branches where branch management is on

## Context and problem

People merge branches in NetBox; TrueUp never does ([ADR 0033](0033-runs-against-main-or-a-chosen-branch.md)). Step 23 applies plans in a branch, and links the objects a branch run creates to that branch alone, since main hasn't got them ([ADR 0041](0041-apply-plans-once-and-recover-by-reading-netbox.md)). Until TrueUp notices what became of the branch, every other target sees those links as the requests they were, main's plans leave them out, and a branch deleted unmerged keeps its requests from being planned again. [ADR 0033](0033-runs-against-main-or-a-chosen-branch.md) also had TrueUp create a branch for a run, and delete the branches it created, where `netbox.manage_branches` is on. The questions are:

- When does TrueUp notice that a branch was merged, reverted, archived or deleted, and what does it do then?
- How does it tell a branch merged and then deleted from one deleted unmerged?
- Where is a branch's state recorded, and what happens to runs, links and comparisons of a branch that has ended?
- Should TrueUp create branches, and delete them?

netbox-branching 1.2.4 on NetBox 4.7.2, read and probed against the disposable NetBox, settles the facts behind the answers:

- **A merge** runs as a job in NetBox's worker, which sets the branch merging, replays its changes in one transaction, and sets it merged, with `merged_time` and `merged_by`. Both merge strategies create each object with the ID it had in the branch. A branch with no changes isn't merged: the job completes and the branch stays ready.
- **A revert**, of a merged branch only, undoes the merge's changes in main, sets the branch ready, and clears `merged_time` and `merged_by`. The branch keeps what it held, and can be merged again.
- **Archiving** is possible only for a merged branch, through NetBox's API, its UI and `auto_archive_days`. It drops the branch's schema and keeps its record. The roadmap's "archived without being merged" can't happen except through a script.
- **Deleting** a branch has no status check: it drops the schema, the record and every event and change of the branch, in one transaction. Nothing in NetBox then says the branch existed, or whether it was merged, except main holding the objects it created, by their IDs. A branch deleted before it is provisioned leaves its provisioning job to fail.
- **IDs.** A branch's tables take IDs from main's sequences, so main holding an object of a type with the ID a branch created it with means a merge brought it: nothing else gives main that ID for that type.
- **Creating** a branch needs `add_branch` and a write-enabled token, sets its owner to the token's user, and enqueues the job that provisions it: ready in three or four seconds on the test NetBox, longer as NetBox grows. Names are unique, and `max_branches` and `max_working_branches` refuse with 400. Branches aren't branchable, so a protected main doesn't refuse creating one.

## Decision drivers

- TrueUp's records catch up with what people do in NetBox, without a step to remember, and without TrueUp ever merging or deleting.
- Every link claims an object its targets hold, and the outcome doesn't depend on when TrueUp looked.
- Following late is harmless, so a command that can't follow goes on.
- Using branches and managing them are separate, so that a moderator can create branches that workers use.

## Considered options

For when to follow:

1. When a command that connects to NetBox, and acts on TrueUp's records, starts
2. In a command of its own
3. When every command starts

For deciding each link of a branch that has ended:

1. Read main by the links' IDs, whatever NetBox says of the branch
2. Trust the branch's status: merged promotes every link, gone gives every one back

For a revert:

1. Record it, and move no links
2. Make the links main no longer holds branch-only again

For the branch's state:

1. A `branches` table
2. Columns on runs

For creating and deleting:

1. Create, with branch management on, in a command of its own; never delete
2. Create with `plan --new-branch`, and delete the branches TrueUp created, as [ADR 0033](0033-runs-against-main-or-a-chosen-branch.md) had it
3. Neither: people create branches in NetBox

## Decision

Chosen options: follow when a connecting command starts, decide each link by reading main, record a revert and move nothing, a `branches` table, and create in a command of its own, never deleting.

- **Two features** (maintainer, 2026-12-15). *Branching* (`netbox.branching`) uses branches: choosing an existing, ready branch, comparing, planning and applying in it, and following what becomes of it. *Branch management* (`netbox.manage_branches`, off by default) adds creating branches, and needs branching. With branching on and branch management off, a moderator creates branches, in NetBox or through a TrueUp with branch management on, and workers choose them. The setting is a feature switch in each configuration, not an access control: what enforces the split is NetBox, which lets only a token whose user has `add_branch` create one. Milestone 4's roles can make creating branches an action of its own.
- **When.** `compare`, `import`, `follow`, `plan`, `apply` (after recovery, before it begins), `netbox branches` and `netbox branches create` follow, with `netbox.branching` on, every branch of the NetBox that TrueUp records as open or merged, before doing anything else. `netbox check`, a diagnostic, doesn't, and nor do the commands that never connect, which keep working without NetBox. Following costs a database read when TrueUp records no branch to follow; otherwise the list of branches, which `plan`, `apply` and `compare` reuse to find their own, and, for each branch that has ended with links only it holds, reads of main by those links' IDs.
- **What NetBox says, and what is done.** A branch missing from the list is read again by its ID, since a list can be cut short; a 404, or a branch with another schema ID, is gone. Then, in one transaction, under the links lock, refused while a plan of the NetBox is applying or interrupted:

  | NetBox says | TrueUp records it | Its links only it holds | Its open run | Its comparisons | Events |
  | --- | --- | --- | --- | --- | --- |
  | merged | merged, with `merged_time` and `merged_by` | decided by main | finished | removed | `branch.merged` |
  | archived | archived | decided by main | finished | removed | `branch.merged`, unless recorded merged already |
  | gone | deleted | decided by main | finished if main showed it merged, abandoned otherwise | removed | `branch.deleted`, saying whether main showed it merged |
  | reverting | unchanged | unchanged | unchanged | kept | none: following waits for the revert to end |
  | ready, recorded merged: a revert | open again | stay links for every target | none | kept | `branch.reverted` |
  | anything else | unchanged | unchanged | unchanged | kept | none |

- **Main decides each link.** For a branch merged, archived or gone, each link only it holds, every run's, whose object main has, read by ID, serves every target (`link.promoted`); one main hasn't got, such as an object deleted in the branch before the merge, is given back as abandoning its run gives it back: a request's link becomes the request again (`link.reverted`), and a link nothing requested is removed (`link.removed`). Promotion can't be wrong, since main has that type's ID only if a merge brought it; and a branch merged and then deleted before TrueUp looked is found merged. A gone branch is recorded merged if NetBox had said so, or if main holds any of its objects; a branch that only updated objects and was deleted unseen is recorded unmerged, a label only, since main is read afresh. Each link's event names the plan whose apply made the link, and its run, as `run abandon`'s now do too.
- **A revert** is recorded, the branch open again, and no links move: main's comparisons report the links whose objects the revert removed as missing, as for any linked object deleted in NetBox, and plans leave them out; the branch still holds them, and merging it again brings them back with their IDs. Moving them back would need a record of which merge promoted each link, and would depend on whether TrueUp saw the revert before a deletion.
- **Following is idempotent**: a branch's links are decided whenever NetBox says it has ended, whatever TrueUp recorded before, and following again finds nothing to do.
- **What can't be followed** is a warning, and the command goes on, changing nothing of that branch: the list unreadable, main unreadable by a branch's links' IDs (that branch alone), or a plan of the NetBox applying or interrupted, whose warning names `apply --recover`. `netbox branches` exits 5 when it couldn't follow everything. TrueUp's own database failing, as it reads its links or records what following decided, is no warning: the command stops, with 1, as on any other database failure. Following late is harmless: other targets see a branch's links as requests until then, and `apply`'s checks catch anything following changes under a plan.
- **Applies.** `apply` takes the apply lock, recovers, follows, then begins, and a plan whose run following ended can't be applied: "its run was finished, since branch X was merged in NetBox". An apply in flight when its branch is merged or deleted stops at NetBox's next refusal, as before. Recovery already reads main for a branch merged, archived or gone, and following promotes what it links.
- **`plan` in a branch TrueUp records merged or archived** records nothing, exit 4: the store checks the branch's record when it starts a run, so a plan built as the merge is followed can't open a run in it.
- **A branch recorded deleted that NetBox has again** (maintainer, 2026-12-15, in review). NetBox answers alike, a 404 and a list without it, for a branch deleted and one the token can't see, such as after its view permission gains a constraint; and a NetBox restored from a backup has its branches back. So a `plan` that finds a branch recorded deleted ready in NetBox records it open again, forgetting the merge it may have recorded before, with `branch.restored` and a warning to check the token's view permission; the run its deletion abandoned stays abandoned, and the links it gave back are planned again, as requests. Branches recorded deleted aren't followed, so this costs no reads: the branch is reopened when it is next used.
- **The `branches` table**, added by migration 00011 on both engines, holds a row per branch of a NetBox that TrueUp ran in or created: its schema ID, NetBox ID and name as last read, its state (`open`, `merged`, `archived` or `deleted`), when TrueUp created it, or nothing for a branch it found, NetBox's `merged_time` and `merged_by`, when it saw a revert, and when it recorded the branch archived or deleted. A branch outlives its runs, and several runs share one, so the state is the branch's, not a run's. The migration fills it from runs; `plan` adds a branch when it starts a run in it, and `netbox branches create` when it creates one. Links need nothing new: promotion clears `branch_schema_id`.
- **Creating.** `netbox branches create NAME [--change REF] [--wait DURATION]`, with branch management on, creates a branch and waits until it is ready, `--wait` at most (10 minutes by default). The name is trimmed as NetBox trims it, at most 100 characters, without control or bidirectional characters, and the description says `Created by NetBox TrueUp AI for alice`, with the change reference. A name NetBox has is refused before anything is sent. The create is a write: recorded as started (`branch.created`) before it is sent, sent once, and never retried. One whose outcome is uncertain is settled 10 seconds after it was sent by looking the name up: a branch of that name owned by the token's user is TrueUp's, since the name was free just before; anything else isn't. Once made, the branch is recorded as TrueUp's, in the transaction that completes the event. It exits 0 ready, 1 failed, 2 for usage (branching or branch management off, a bad name), 3 for configuration, 4 refused with nothing created, and 5 created but not ready, or uncertain. `plan --branch NAME` then plans in it as in any other branch: a command of its own lets a branch be prepared, and a change request opened on it, before anyone plans, and lets a schedule create one unattended (milestone 6). `netbox check`, with branch management on, asks with `OPTIONS` whether the token may add branches.
- **Never deleting** (maintainer, 2026-12-15). Deleting, like merging and archiving, is done by people in NetBox, which deletes a branch in any status and drops its history with no guard. This replaces [ADR 0033](0033-runs-against-main-or-a-chosen-branch.md)'s "delete the branches it created", and TrueUp never needs `delete_branch`. Branches TrueUp creates pile up until people delete them.
- **Shown.** What following records is logged on stderr by every command that follows, with stdout, JSON and exit codes unchanged, and listed by `netbox branches`, which marks the branches TrueUp created and the state of each one's latest run. `run list` and `run show` give each run's branch with its state, and the JSON of `run`, `plan`, `apply` and `history` gives when and by whom it was merged, and whether TrueUp created it.
- **Tests** merge, revert, archive and delete branches as a person would, through NetBox's API with the test NetBox's superuser token, the worker running the jobs (`netboxtest`'s `MergeBranch`, `RevertBranch`, `ArchiveBranch` and `DeleteBranch`). This revisits step 17's "no merge helper" for tests only: TrueUp's own code never merges.

### Consequences

- Good, because TrueUp's records catch up with a merge, a revert or a deletion the next time anyone uses TrueUp against that NetBox, with nothing to remember.
- Good, because each link's fate comes from what main holds, so a branch merged then deleted unseen is followed correctly, and no link claims an object main hasn't got.
- Good, because a moderator can create branches that workers, without branch management or `add_branch`, choose.
- Good, because TrueUp never deletes a branch, so a branch's history is lost only by a person's act in NetBox.
- Bad, because a command that connects pays a request for the list of branches whenever TrueUp records one to follow, and reads of main for each that has ended.
- Bad, because a revert leaves links for every target to objects main hasn't got, missing until the branch is merged again, or for a person to unlink if it is deleted.
- Bad, because a branch deleted unseen after updating objects only is recorded unmerged even if it was merged.
- Bad, because a token that loses sight of a branch makes following take it for deleted, abandoning its run and giving back its links; the branch is reopened when next planned in, but the run stays abandoned. Likewise a token whose view permission hides an object a merge brought to main makes following give back its link, as `compare` would find main without it: TrueUp sees NetBox only as its token does.
- Bad, because branches TrueUp creates pile up until people delete them in NetBox.
- Comparisons of branches that have ended, which [ADR 0036](0036-read-netbox-through-a-branch-named-on-the-command-line.md) left to pile up, are removed when the branch is followed.
