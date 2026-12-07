---
status: accepted
date: 2026-12-04
decision-makers: "@zeddD1abl0"
---

# Plan in runs against main or a branch

## Context and problem

TrueUp writes to NetBox only through plans a person has reviewed ([ADR 0010](0010-write-through-reviewed-plans.md)), in runs against main or a chosen branch ([ADR 0033](0033-runs-against-main-or-a-chosen-branch.md)). Step 22 builds and records plans; step 23 applies them. The questions are:

- How many runs can a target have open, and how many plans can a run hold that are ready to apply?
- What does a plan cover, which operations does it hold, and in what order?
- How does a body refer to an object the plan creates?
- What does a plan record, so that step 23 can tell it has gone stale?
- Where do change references go, and how long are plans kept?

NetBox 4.7.2, read and probed against the disposable NetBox, settles the facts behind the answers:

- **A front port can't keep a mapping it has.** NetBox refuses a `PATCH` whose `rear_ports` holds a (rear port, rear position) pair that is already stored, even the port's own, unchanged: `{"rear_ports":{"0":{"__all__":["The fields rear_port, rear_port_position must make a unique set."]}}}`. Django REST Framework builds a `UniqueTogetherValidator` from the `UniqueConstraint` in `PortMappingBase.Meta` (`dcim/models/base.py`), and the nested `FrontPortTemplateMappingSerializer` has no stored row to leave out, so it checks every mapping in the table. `reconcile_port_mappings` (`dcim/utils.py`) would keep the unchanged rows, but validation refuses the request first. Sending `{"rear_ports": []}` and then the whole set, with the ETag the first answer gave, works. This corrects the architecture's "the mappings only NetBox has are sent back with the definition's", which can't work in one `PATCH`. [ADR 0027](0027-nest-port-mappings-in-their-front-port.md) is left as it is.
- **A port's positions can't fall below the mappings it has when it is saved.** `FrontPortTemplate.clean` and `RearPortTemplate.clean` count the stored mappings before the `PATCH` replaces them. After the clear, both succeed.
- **Two mappings of one set with the same pair** pass the validator and fail on the constraint in `reconcile_port_mappings`, which is a 500.
- **A front port's ETag doesn't move** when its mappings change from the rear port's side, and a device type's ETag doesn't move when a template is added to it.
- **A device bay template needs its device type to be a parent first** (`DeviceBayTemplate.clean`).
- **Encoding.** A reference written as an ID works, decimals as JSON numbers work, and a placeholder object sent by mistake (`{"$operation": 3}`) is refused, writing nothing. `is_full_depth` left out is `true` through the API, where NetBox's import gives `false` (the spec's `ImportDefault`).

## Decision drivers

- What a person reviews is exactly what is written, links included.
- No plan holds a write that NetBox would refuse, where TrueUp can tell beforehand.
- Step 23 can tell a stale plan from a current one, before it writes anything.
- A ticket's whole trail can be found in the audit log.
- Replanning doesn't pile up rows that can never be applied.

## Considered options

For runs:

1. One open run per target, which every plan of it goes in
2. One open run per person and target

For a front port whose mappings change while it has some:

1. Clear the mappings, then set them, in two updates
2. Block it, for a person to change in NetBox's web UI

For a request whose object NetBox has now:

1. A `link` operation, applied with the plan
2. Link it when the plan is built

For change references:

1. Each plan records only its own
2. A plan carries over its run's last reference

## Decision

Chosen options: one open run per target, clear then set, link operations applied with the plan, and each plan's own change reference.

- **Runs.** A run is one person's work to bring one target in step: a NetBox's main, or one of its branches, by schema ID, which never changes, with its ID and name as the latest plan read them. A unique index allows one open run per target. Whoever plans against a target plans in its open run, and the audit log says who. `plan` starts a run when the target has none open, unless the plan has no operations. `run finish` closes the run and its unapplied plan; `run abandon` abandons both. Neither reads NetBox, so either works when NetBox or the branch has gone, and neither changes links, requests, comparisons or NetBox. With netbox.branching off, main is the only target. With it on and netbox.protect_main on, `plan` must name a branch, which must be ready.
- **Plans.** A run holds at most one plan ready to apply, held by a unique index: each new plan supersedes it. A plan covers every link and request of the NetBox, compared in the run's target as `compare` compares them ([ADR 0038](0038-compare-linked-objects-by-id.md)), and the objects they need that NetBox hasn't got. Sources named, `--manufacturer` and `--model` narrow it, as they narrow `compare`. A source that can't be read stops the plan.
- **Operations**, one row each, in the order to apply:
  - `create`: a request's object, with every field its definition sets and each writable field it leaves out whose spec has an `ImportDefault`; a missing prerequisite; and a template only the definition has. A front port's mappings travel in its `rear_ports`.
  - `update`: a `PATCH` of the managed fields that differ, of a linked object, or of one of its templates by the template's own ID.
  - `link`: a request whose object NetBox has now is linked when the plan is applied, and updated as a linked object is. The plan changes no links when it is built, so everything it does is reviewed and applied together. In a branch run, an object someone made by hand in the branch can then get a link that step 23 makes branch-only.
  - Nothing is deleted. Orphaned, missing and conflicting objects, and links that follow NetBox, are reported, not planned.
- **Order.** Standalone objects in the order their specs depend on each other: manufacturers, then device types. For each object: its own create or update, so that a device type becomes a parent before its device bays are created; then the clear of each front port whose mappings change; then the updates of its rear ports, so that a front port created after them can map a position one adds, which `PortMappingBase.clean` requires in NetBox's UI and import, though 4.7.2's API doesn't check it; then its templates' creates, each after what it refers to, such as a rear port before the front ports mapped to it; then its other templates' updates, the front ports' sets before the rest.
- **Clear, then set.** A front port whose mappings change, and has some in NetBox, gets two updates: `{"rear_ports": []}`, then the rest of its changes with the whole set, the definition's mappings and those only NetBox has, as NetBox gave them. The second's ETag is the first's answer, which the plan records as `etag_from`. A port without mappings in NetBox gets one update. For a few milliseconds between the two, the port has no mappings, and NetBox's changelog shows each mapping deleted and created again. If the second fails, the executor stops, and the next plan sets the mappings with one update.
- **Bodies.** `Spec.EncodeAPI` in `internal/model`, beside `DecodeAPI`, writes the fields given as NetBox's API takes them: strings, integers and booleans as they are, decimals as JSON numbers in their exact text, dates as `YYYY-MM-DD`, choices as their value, a nullable field's blank choice as null, sets as lists, references by NetBox ID, and nested collections as lists of children. A reference to an object the plan creates is the placeholder `{"$operation": N}`, for the operation that creates it. The executor replaces each one with the ID that create returned, and refuses a body that still holds one. Bodies are stored exactly as they will be sent, apart from placeholders and the changelog message, which step 23 builds ([ADR 0007](0007-provenance-and-changelog-messages.md)).
- **Checked before it is stored.** Every value is checked with its field's `Validate`, as NetBox would check it, except configurable choices, which a NetBox may extend. A create missing a field NetBox requires is checked too. An object that fails is blocked rather than planned.
- **Prerequisites.** An object a plan needs that NetBox hasn't got, in M2 a device type's manufacturer:
  - is created as any request is, when a request claims it;
  - blocks the needing object when a link to it names an object NetBox no longer has, when it is a conflict, or when it is blocked itself;
  - otherwise, is created from the definition of the needing object's own source, if that source defines it, or else of the only source that does. Several sources, or two needing objects whose sources define it differently, block it, with "import it from one". Its operation carries the link to add when it is applied, following that definition, by its identity for a derived manufacturer ([ADR 0006](0006-manage-only-linked-objects.md)).
- **Blocked objects** are left out of the plan with their reasons, and so are the objects that need them. Reasons are: a prerequisite, as above; a value NetBox would refuse, or a required field left unset; a mapping set NetBox would refuse, such as one rear position twice, or a rear port's positions below the mappings it keeps; a cycle of references; and a write to, or link of, an object NetBox gives no ETag, having neither `last_updated` nor `created`, since NetBox then checks no `If-Match` (`ETagMixin._validate_etag`), and a change made to it since it was read couldn't be told. Any other object whose ETag can't be taken fails the plan, as an answer that can't be read does. The plan is recorded for the rest.
- **What a plan records for staleness.** The plan holds what step 23 checks before it writes anything:
  - for each source read, its snapshot's version and its load;
  - for each file a definition came from, its digest, and for a derived definition, the digests of the files it is derived from;
  - for each operation, the link or request it acts for;
  - NetBox's URL, version and target;
  - for each update and link, the object's ETag, from the listing it was read in, made as NetBox makes it ([ADR 0039](0039-write-to-netbox-once.md)), so `compare`'s listings ask for `last_updated` and `created`;
  - for each front port it changes, the mappings NetBox had, in the update's changes, since the port's ETag can't see a change made from the rear port's side;
  - the release of TrueUp that built it.

  Recording the plan checks, in one transaction under the lock `ChangeLinks` takes, that each source's load is still the one read and that the NetBox's links and requests are exactly those read. Otherwise nothing is recorded, and `plan` says to plan again.
- **Change references.** `plan --change REF` records a ticket's number or URL with the plan, and in the audit events about it: the run it started, the plan built, and the run ended with it unapplied. Each plan records only its own reference, never an earlier plan's. A reference is trimmed as NetBox trims text, at most 100 characters, and refused if it holds control characters, line or paragraph separators, or bidirectional controls, the rules `CheckChangelogMessage` applies to the changelog message step 23 puts it in. Its format isn't checked.
- **Storage.** Migration 00009 adds `runs`, `plans`, `plan_sources`, `plan_files` and `plan_operations`, and `run_id`, `plan_id` and `change_ref` to `audit_events`. Runs and plans are kept as long as the database. A plan that is superseded, closed or abandoned can never be applied, so its operations and files are deleted then. Its row keeps its sources, scope, counts, report and change reference, so `run show` still shows what it did for each object. A plan of the whole of devicetype-library would otherwise leave hundreds of thousands of rows behind each time it was replanned. Applied plans will keep everything, as history (step 23).
- **Commands.** `plan` prints and records the plan, and exits 5 when objects are blocked, orphaned, missing or in conflict, the plan being recorded for the rest; 4 when nothing is recorded because nothing chosen is linked or requested, a source couldn't be read, or the loads or links changed. `run list`, `run show`, `run finish` and `run abandon` list, show, finish and abandon runs, `run` being a noun with subcommands, as `source` is ([ADR 0018](0018-cli-conventions.md)). `run show` prints a plan from the database, as `plan` printed it.
- **Audit.** `run.started`, `plan.built`, `run.finished` and `run.abandoned` are recorded in the transaction of what they record ([ADR 0034](0034-audit-what-changes-what-trueup-manages.md)), each with the run, the plan and its change reference, which `audit --run`, `--plan` and `--change` choose by. Superseding a plan is in `plan.built`. `plan` recording nothing records no event.

### Consequences

- Good, because a target's plan is always the one ready plan of its one open run: there is no question of which of two people's plans is current.
- Good, because a plan can change a front port's mappings, which NetBox otherwise refuses in one update, and a reviewer sees the clear and the set as two steps.
- Good, because the links a plan makes are reviewed with it, and made only when it is applied.
- Good, because a plan holds no write NetBox would refuse for reasons TrueUp can see, and says why it left each object out.
- Good, because step 23 can tell a stale plan from the plan alone, and an update's ETag comes from the very read the plan was built from.
- Good, because a ticket's trail is one `audit --change` away, and an old plan's reference never lands on a new one's writes.
- Bad, because two people planning one target share its run, and the later plan supersedes the earlier one's, which the earlier person may not expect. `plan.built` records who built each.
- Bad, because between the clear and the set, a front port has no mappings in NetBox, and NetBox's changelog shows every mapping deleted and created again. In a branch, that is invisible to main.
- Bad, because a superseded plan's operations are gone. Its report says what it did for each object, but not with what body.
- Bad, because the ETag derivation copies NetBox's formatting, as [ADR 0039](0039-write-to-netbox-once.md) says.
