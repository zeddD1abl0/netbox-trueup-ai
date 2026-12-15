---
status: accepted
date: 2026-12-10
decision-makers: "@zeddD1abl0"
---

# Apply plans once, and recover by reading NetBox

## Context and problem

TrueUp writes to NetBox only through plans a person has reviewed ([ADR 0010](0010-write-through-reviewed-plans.md)). Step 22 builds and records them in runs against main or a branch ([ADR 0040](0040-plan-in-runs-against-main-or-a-branch.md)); step 23 applies them, through the client that writes once and never retries ([ADR 0039](0039-write-to-netbox-once.md)). The questions are:

- Which plan is applied, who approves it, and how many applies run at once?
- What is checked before anything is written, and what while writing?
- What is recorded about each write, so that a crash or a lost answer is never written again, and how is a write whose outcome is unknown settled?
- What becomes of links when a plan creates objects in a branch, which main hasn't got?
- What does NetBox's changelog say about each write?

NetBox 4.7.2, read and probed against the disposable NetBox, settles the facts behind the answers:

- **A front port's mapping changes leave no message.** A `PATCH` of `rear_ports` alone leaves no changelog entry for the front port (`CHANGELOG_SKIP_EMPTY_CHANGES`), and the entries for its mappings carry no message. They do share the request's ID, `X-Request-ID`, with the request's other entries.
- **The changelog can't be read back reliably.** `/api/core/object-changes/` fails with a 500 on a page that holds a change to a mapping that still exists (`SerializerNotFound`: `Could not determine serializer for dcim.PortTemplateMapping`). So recovery mustn't depend on reading the changelog.
- **A bulk create keeps each object's message**, and is atomic ([ADR 0039](0039-write-to-netbox-once.md)).
- **An object only a branch holds is a 404 in main**, and IDs come from main's sequences, so an ID main has is the same object in a branch ([ADR 0033](0033-runs-against-main-or-a-chosen-branch.md)).
- **A 412** answers an update whose `If-Match` is stale, in a branch as in main, with the object's current ETag.
- **A protected main** (NetBox Changes' `protect_main`, which public netbox-branching hasn't got) refuses every write to main, with `"Changes directly to main are not permitted."`, as a 400 with `detail` alone or a 403. TrueUp can tell a refusal of the request from one of the object's fields, but not protection from another refusal.
- **A branch can stop being ready** during an apply, when a person synchronizes or merges it; netbox-branching's middleware then refuses every request in it.

## Decision drivers

- The plan a person reviewed is the plan written, and every write says who approved it.
- No write is ever sent twice, whatever fails, and every write sent is accounted for.
- An apply interrupted at any point can be completed without writing, and the next plan picks up from there.
- Links stay one per NetBox object ([ADR 0037](0037-link-each-netbox-object-once-for-every-target.md)), while a branch holds objects main hasn't got.

## Considered options

For choosing the plan:

1. `apply PLAN`, by the plan's number
2. The run's ready plan, chosen by run or branch, as `run show` chooses it

For how many applies run at once:

1. One per NetBox ([ADR 0010](0010-write-through-reviewed-plans.md))
2. One per target, as the roadmap and the architecture had it

For an outcome that is unknown:

1. Settle it by reading NetBox, never writing
2. Retry the write
3. Leave it to a person

For links to objects only a branch holds:

1. A column naming the branch, with each target seeing the link as its view allows
2. Links per target

For the changelog message:

1. `TrueUp plan N by APPROVER`, the plan's number leading to everything else
2. A message naming the sources, commits and files, as [ADR 0007](0007-provenance-and-changelog-messages.md) had it

## Decision

Chosen options: `apply PLAN`, one apply per NetBox, settling by reading NetBox, a branch column on links, and the short changelog message.

- **Which plan.** `apply PLAN` applies the plan with that number, which must be its run's ready plan, its run open, of the NetBox `netbox.url` names. Naming the number binds the approval to what was reviewed: a run's ready plan can be superseded between review and apply. `plan` and `run show` print the number, and their hints quote it. The target is the plan's run's: main, or its branch, found by schema ID, which must be ready, with `netbox.branching` on. A run of main can't be applied while `netbox.branching` and `netbox.protect_main` are on, as it can't be planned.
- **Who approves.** With approval policies off, applying is approving ([ADR 0033](0033-runs-against-main-or-a-chosen-branch.md)): the operating system user running `apply` is the approver, the actor of its audit events, and named in every changelog message. There is no confirmation prompt: the number is the confirmation.
- **One apply per NetBox,** following [ADR 0010](0010-write-through-reviewed-plans.md) and correcting the roadmap's and architecture's "per target". Links and requests serve every target of a NetBox, so with a lock per target, an apply to main and one to a branch could each create a request's object, and only one could become its link. The lock dies with its process: a session advisory lock on PostgreSQL, on a connection held for the apply, keyed by a class of its own and a hash of the NetBox's URL; on SQLite, an exclusive file lock beside the database, named by the same hash. `apply` takes it without waiting, and when it is held exits 4, naming the plan being applied, who applies it, from which host and since when, from the audit log. On PostgreSQL, an apply whose host vanished holds it until PostgreSQL drops the connection; `pg_terminate_backend` ends it.
- **A plan's state.** A plan being applied is `applying`, set in the transaction that starts the apply, in which only one plan of a NetBox may be. `applying` with the lock held is an apply running; with the lock free, one interrupted. While a plan of a NetBox is `applying`, `import`, `follow`, `unlink`, and `plan`, `run finish` and `run abandon` of its run change nothing and exit 4. The apply lock is outer; the links lock is taken inside it per transaction, so they can't deadlock. An apply ends `applied`, `stale` or `failed`, with the reason it stopped and the operation it stopped at.
- **Before writing,** in this order, the first that fails stopping the apply with nothing written or recorded, the plan left ready, and exit 4: the release that built the plan is this one; NetBox's version is the one the plan read; the branch exists and is ready, and netbox-branching branches every type the plan writes, which the client reads now rather than as the first write is sent, so that a write recorded as started is the next request sent; each source the plan read is still configured, its latest load has the plan's reader and settings, and is of the source's latest snapshot; each file the plan's definitions came from has the digest it had; each link or request an operation acts for is as the plan's report recorded it, as the target sees it, and no link or request follows the definition of a prerequisite the plan creates, or claims its object. The last three are checked in the transaction that starts the apply, holding the links lock.
- **While writing,** each stopping the apply with the plan `stale` and exit 5: a 412 on an update; before a front port's clear, or its set where it had no mappings to clear, a read of the front port, whose `rear_ports` must be the mappings the plan recorded, since its ETag can't show a change made from the rear port's side; before a `link` operation, a read of the object, whose ETag must be the one recorded.
- **Order.** The plan's operations, by number, strictly. Each placeholder is replaced with the ID its create gave; a body that would still hold one, or names an operation not done, isn't sent. An update with `etag_from` takes the ETag of that operation's answer.
- **Batches.** Consecutive creates of one template type in one device type, whose placeholders name only operations done, go in one bulk create of at most 100 objects and 256 KiB, which NetBox makes whole or not at all. A library device type has 30 to 60 templates, so 400 device types are about 2,400 requests rather than 12,000. Manufacturers and device types are created one at a time, and updates are sent one at a time, with `If-Match`.
- **Recording each write.** Before a write is sent, its operations are recorded as `started`, with their audit events started, in one transaction; once its outcome is known, their results, their events' completions, and the links it makes, in another. Before each write, the apply checks it still holds the lock. An apply that can't record, or whose context ends, stops at once, leaving what it sent `started` for recovery. An interrupt stops it before its next write; a second stops it at once.
- **Outcomes.**

  | What happened | The operation's result | The apply | `apply` exits |
  | --- | --- | --- | --- |
  | NetBox made it | `succeeded`, with the ID made and NetBox's request ID | goes on | 0 when every one is done |
  | A 412, or a read that differs (nothing sent) | `stale` | stops; plan `stale` | 5 |
  | Refused | `refused`, with NetBox's errors | stops; plan `failed` | 5 |
  | Not sent | `not_sent` | stops; plan `failed` | 5 |
  | Uncertain | settled at once: `succeeded`, `not_made` or `uncertain` | stops; plan `failed` | 5 |
  | Stopped between writes | the rest not reached | stops; plan `failed` | 1 |
  | A crash, a kill, or a stop during a write | left `started` | plan left `applying` | none |

  A create NetBox refuses because the object exists by now is refused, not stale: TrueUp doesn't read NetBox's messages, which can be translated. Either way the next plan picks it up.
- **Settling a write** reads NetBox, never writes, once 10 seconds have passed since the write failed, since NetBox may still be making it, as it may a write the client gave up on; recovery, which can't tell when the process ended, waits until 10 seconds after the client's timeout (`netbox.timeout`) would have ended the write. A create: the object is looked up in the target by each of its spec's uniqueness rules whose fields the body sets; none found by any is `not_made`, one whose fields are the body's is `succeeded`, with its ID, and anything else is `uncertain`, as is a create NetBox answers a lookup for in a way reading again won't change, such as 400 for a filter naming a parent it hasn't got, deleted since or made in a branch deleted since. An update: the object is read by ID; its ETag still the one sent is `not_made`, every field the body set holding the body's value is `succeeded`, and anything else, or the object gone, `uncertain`. Recovery doesn't know the ETag a front port's set took from its clear, so finds a set NetBox never got `uncertain`. A batch is atomic, so a mix of made and not made is `uncertain` for each, as is a batch some of which couldn't be settled, each keeping what was found of it. The changelog isn't read, since it can't be read reliably. "Not made" means "not found when NetBox was read again"; if NetBox makes it later, the next plan finds it.
- **Recovery** completes an interrupted apply, under the lock: `apply PLAN` runs it first for every plan of the NetBox left `applying`, and `apply --recover` runs it alone. In the plan's target, it settles each operation left `started`, records each completion with `"recovered": true`, and the links a create found made makes, marks the plan `failed`, reason `interrupted`, and records `plan.recovered`. An apply that recorded every write it sent, but not its end, ends where its writes say: `applied` if every one succeeded, or stopped at the first that didn't. If the plan's branch was merged, or archived, which is merged and deprovisioned, or has gone, main is read, which holds what a branch wrote only if it was merged. A branch gone can't say whether it was, so a write main holds as it was sent, which someone may have made there, is `uncertain`, with no link; one main hasn't got wasn't made. A branch in any other state that isn't ready, such as failed, stops recovery until it is ready again, merged or deleted, and with `netbox.branching` off, a branch's plan isn't recovered. If NetBox, or a branch that exists, can't be read, recovery fails, changing nothing; an answer that can't settle a write, which reading again won't change, leaves it `uncertain`. If the plan recovered is the one named, `apply` stops there and exits 5: it must be planned again.
- **Links made by applying**, in the transaction that records the write: a request's create links the request to the new object; a prerequisite's create adds the link its operation carries; a `link` operation links its request, after reading the object.
- **Branch-only links.** `links.branch_schema_id` names the branch that alone holds a link's object, or is null for a link that serves every target. It is set for every create in a branch run, whose ID main can't have, and for a `link` operation in a branch run whose object main hasn't got, found by reading it in main by ID. Every other target sees such a link as the request it was: `compare` shows it requested, created in that branch; `import` leaves it; and plans leave it out, reported as in another branch, as are objects that need it. Abandoning the branch's run gives back, in the same transaction, each that run's applies made, as its plans' operations record them: a request's link becomes the request again (`link.reverted`), and a link that nothing requested is removed (`link.removed`). Finishing the run leaves them, for step 24 to follow the branch's merge or deletion, and abandoning a later run of the same branch leaves them too, as the branch holds their objects still.
- **The changelog message** is the same for every write of a plan: `TrueUp plan 42 by alice`. The plan's number leads to its record in TrueUp, which holds its sources, their commits, each operation's file and its change reference (`run show --plan`, `history --plan`, `audit --plan`). This replaces [ADR 0007](0007-provenance-and-changelog-messages.md)'s message, which named those. The approver is the user's name, or `uid 1000` without one, or `bob via sudo` under sudo, with any character NetBox's changelog mustn't hold replaced with U+FFFD, and cut with an ellipsis to keep the message within 200 characters. A mapping change's entries carry no message; NetBox's request ID, recorded with each write and its audit event, ties them to the plan.
- **A write to main refused as a request**, as a 403 or a 400 without field errors, adds a hint that main may be protected, and how to plan through branches. Field errors, 412s and writes in a branch don't get it. Nothing is guessed in advance ([ADR 0033](0033-runs-against-main-or-a-chosen-branch.md)).
- **Storage.** Migration 00010 adds the states `applying`, `applied`, `stale` and `failed` to plans, with when their apply started and ended, why it stopped and at which operation; to each operation its result, the ID it made, NetBox's request ID, its error, its event and when it started and was done; and `branch_schema_id` to links. Plans applied, whole or in part, keep their operations and files as long as the database: they are the sync history. The architecture's "links record the source version and time of their last successful sync" is dropped: a link serves every target, and `history` answers it per target from the operations.
- **Commands.** `apply PLAN` and `apply --recover`, each with `-o json`, exit 0 when every operation was applied, or every interrupted apply recovered; 1 when the command failed or was stopped; 2 for usage; 3 for configuration; 4 when nothing was written; 5 when the apply stopped part way, or the plan named had been interrupted and is recovered. `history` lists the writes plans made or tried, oldest first, the latest 100 by default, chosen by source, manufacturer, model, run, plan, change reference and time, with who approved each plan, from the audit log. `run show` gives each operation's result. `audit` answers "who did what"; `history` "what did TrueUp do to this object".
- **Audit.** `plan.applied`, started in the transaction that starts the apply and completed in the one that ends it; `object.created` and `object.updated`, one pair per operation, started before it is sent and completed after, with NetBox's request ID and the outcome; `link.added` for each link an apply makes; `link.reverted` and `link.removed` for those abandoning a branch's run gives back; and `plan.recovered`, once per recovery. A plan found stale before writing records nothing.

### Consequences

- Good, because the plan written is the plan reviewed, by its number, and every write in NetBox's changelog names it and its approver.
- Good, because no write is sent twice: each is recorded as started before it is sent, never retried, and settled by reading.
- Good, because an apply killed at any point is completed by the next, without writing, and the next plan picks up what is left.
- Good, because a branch can hold objects main hasn't got while each NetBox object keeps one link, and abandoning the branch's run gives main its requests back.
- Good, because templates go in batches, five times fewer requests than one at a time.
- Bad, because one apply at a time per NetBox makes a second person wait, even for another target. M6 can revisit it, with requests reserved per target.
- Bad, because settling waits 10 seconds, and recovery the client's timeout too, and an object renamed, or made differently by someone, between a write and its settling is `uncertain` or `not_made`, for a person to look at, though the next plan reads NetBox afresh either way.
- Bad, because a mapping change's changelog entries carry no message: only the request ID ties them to the plan.
- Bad, because an update whose ETag came from an earlier write of the same apply can't be settled by its ETag after a crash, only by its fields.
- Bad, because the main-protection hint can't tell protection from another refusal of the request, so it says "may".
