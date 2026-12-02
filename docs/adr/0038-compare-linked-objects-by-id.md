---
status: accepted
date: 2026-12-02
decision-makers: "@zeddD1abl0"
---

# Compare linked objects with their NetBox objects by ID, as their links claim them

## Context and problem

[ADR 0006](0006-manage-only-linked-objects.md) addresses a linked object by its NetBox ID, so that a model renamed upstream updates the same object, and reports orphans. [ADR 0037](0037-link-each-netbox-object-once-for-every-target.md) built links and requests in step 19, each following its primary definition's file, and one rule for which links claim which object. Until now `compare` knew nothing of links: it matched every definition by NetBox's uniqueness rules ([ADR 0025](0025-match-by-netbox-uniqueness-rules.md)), and its default scope was what NetBox has ([ADR 0030](0030-compare-what-netbox-has-by-default.md)), which said that linked objects join it in milestone 2. Step 20 of the roadmap does that. It leaves open:

- what "compared by ID" means for a definition whose identity now differs from its NetBox object's, as for a model renamed upstream;
- which link an object compared is compared as, when one link's definition defines one object and its NetBox object is another's identity;
- what the linked, orphaned and missing outcomes are, and whether they belong to definitions, objects or both, beside candidate, absent and conflict;
- which definitions of a linked object count, when several sources define it ([ADR 0032](0032-compare-definitions-across-sources-as-objects.md));
- what joins the default scope;
- how linked objects that NetBox's usual listings miss are read, in main or a branch;
- what is recorded.

## Decision drivers

- A comparison of a linked object shows what a plan would do to it (step 22).
- `compare`, `import` and `follow` agree on which objects are managed: step 19 needed one rule, settled after patches each sprouted the next.
- A scheduled `compare --exit-code` fails only where something is out of step that TrueUp manages, or could import.
- What NetBox does is the test: a rename into another object's identity is a collision, as NetBox would refuse it.
- No migration that isn't needed, and records stay one per definition.

## Considered options

For which link an object is compared as:

1. Step 19's claiming rule (`claimAll`), shared
2. A rule of compare's own: each link attaches to its primary's object alone

For outcomes:

1. Outcomes on two levels: each definition's (`linked`, `missing` added) and each object's (`requested`, `orphaned` too)
2. Candidate, absent and conflict alone, with the link beside them as a field

For what counts as a difference in a linked object:

1. Only the primary against NetBox, as a plan compares them
2. ADR 0032's rule, with only `managed` changed: any two set cells that differ

## Decision

Chosen options: "the claiming rule, shared", "outcomes on two levels", and "only the primary against NetBox".

- **Claiming.** `compare` claims objects with `sync.Claims`, the rule `import` and `follow` use: the link to the NetBox object an object's identity matches, those that follow one of its definitions, and those that recorded its identity, unless another object compared claims that one by its NetBox object or a definition. An object one link claims is that link's object; two or more claiming one make it a conflict, and it is compared by identity. One link can claim several objects, such as the object its definition defines now and the one its NetBox object still is: each is compared with its NetBox object.
- **By ID.** Every definition of an object one link claims is compared with the link's NetBox object, by its ID, whatever NetBox calls it now (`compare.Definition.Linked`). Every other object that one of the type's rules matches, its identity included, is a collision, since a plan would give the linked object those values; a rule over a derived value is skipped, as a plan never writes one to an object NetBox has. A model renamed in its file is a managed difference, the rename a plan makes; renamed into a name another NetBox object has, it is a conflict, which step 19's `import` reported as `linked_elsewhere`. A request has no ID, so its definitions are matched by identity, as before: step 22's planner links a request whose object NetBox has now, rather than creating it.
- **Outcomes.** Each definition's outcome, which the database records, is `candidate`, `absent` or `conflict` as before, or for one compared by a link's ID, `linked`, `conflict`, or `missing` where NetBox hasn't got the object; a missing comparison names the object, has no NetBox column, and lists what creating it again would collide with, such as a device type deleted and made again by hand. Each object's outcome says what happens next: in this order, a conflict where two links claim it, `orphaned` where its link or request follows a definition that isn't there, `missing`, a conflict as before, but for an object a link claims, only where its primary collides or its primary's source defines it twice, `requested` for a request, `linked`, and otherwise its definitions' outcome. A link is orphaned, with its reason in JSON, when its source isn't configured (`source_not_configured`), its file is gone or defines no object of its type (`file_gone`), doesn't read (`file_invalid`), defines several (`several_definitions`), or a derived definition is no longer derived (`identity_gone`). A link of a source that couldn't be read isn't orphaned, since its definition can't be known; the source's error is reported. An object is in step when it is a candidate or linked without differences; requested, orphaned and missing objects never are.
- **The primary alone.** In an object a link or request claims, only the definition it follows, its primary, manages fields: a row is managed where the primary manages it, and differs where the primary's cell and NetBox's do. Other sources' definitions are shown beside it, as ADR 0032 shows them, but don't make it differ, nor a conflict where they collide with another NetBox object; an object whose link follows NetBox, a definition of another object, or one that has gone manages nothing, and its rows differ where any two cells do, for display only. Clashes follow: only a primary would hold its values, and other definitions of a claimed object what its NetBox object holds. This replaces ADR 0032's rule for managed rows in claimed objects; unclaimed objects keep it. Columns keep ADR 0032's order, and JSON names the primary's by index.
- **Scope.** By default, `compare` compares what NetBox has, as ADR 0030 settled, and every object a link or request of the NetBox claims, absent included, so that a request is compared; links that claim no object compared and are orphaned, or follow NetBox, are shown alone, with their NetBox object if NetBox has it. Naming sources leaves out the links that follow none of them. `--manufacturer` and `--model` also choose links and requests by the object each recorded, as `unlink` does, and compare what each one's definition defines now, with a device type's manufacturer. `--all` compares every definition, and every link and request.
- **Reading.** Manufacturers are listed whole, as before, so a linked manufacturer they leave out is missing. A linked device type that the listing by `manufacturer_id` didn't give, such as one moved to a manufacturer no definition names, is read by its ID (`netbox.Client.ListByID`, through NetBox's `id` filter, which takes any of the values given and leaves out one that matches nothing); one NetBox doesn't give is missing. A linked device type's templates are read as a matched one's are. With `--branch`, all of it is read in the branch, so an object can be missing there and linked in main; the comparisons are kept apart, as ADR 0036 keeps them.
- **Records.** Each definition's comparison is recorded as before, with the outcomes `linked` and `missing`, which migration 00008 adds to the comparisons table's CHECK on both engines. An object's outcome, and a link shown alone, which has no definition, aren't recorded. Recording checks the source's load, not the links: a record says what `compare` saw, NetBox and links included.
- **Not here.** `import` and `follow` compare by identity, as step 19 settled. `compare` writes no links, so it never refreshes the object a link recorded: with `--branch` it would record a branch's name on a link that serves every target, and the commands that change links refresh it.

### Consequences

- Good, because a linked object's comparison is what a plan would do: a rename upstream is a difference, not an absent definition and an orphaned object.
- Good, because `compare` and `import` can't disagree on which objects are managed.
- Good, because a source that disagrees with the one an object follows no longer keeps it out of step, so `--exit-code` fails only on what a plan would change, or what needs a person.
- Good, because orphans and missing objects are reported, each with the command that resolves it.
- Bad, because an imported object's outcome changes from candidate to linked, so a script that looked for `candidate` must look for `linked` too. JSON gains fields and values only (ADR 0018).
- Bad, because a release with migration 00008 can't be followed by an older one on the same database ([ADR 0021](0021-forward-only-migrations-when-opening.md)).
- Bad, because a token whose permissions hide a linked object makes it show as missing, as hidden objects show as absent.
- Bad, because one link can make two objects compared with one NetBox object, when its definition defines another model now than NetBox's object is.

## Pros and cons of the options

### A rule of compare's own

- Good, because each link would be one object.
- Bad, because `compare` could call an object a candidate that `import` says is linked, and every case step 19 settled would need settling again.

### Candidate, absent and conflict alone

- Good, because no migration would be needed.
- Bad, because a renamed primary is absent by its identity and linked by its ID, and a record of "absent, NetBox #3" would contradict itself.

### ADR 0032's rule, with only `managed` changed

- Good, because rows would mean the same in every object.
- Bad, because an object would be out of step for as long as two sources disagree on a field the primary manages, though a plan would change nothing.

## More information

- Step 20 of the [roadmap](../roadmap.md), and its pull request.
- NetBox 4.7.2: `BaseFilterSet.FILTER_DEFAULTS` gives `AutoField`s a `MultiValueNumberFilter` (`netbox/netbox/filtersets.py`), and `id` is in the `Meta.fields` of `ManufacturerFilterSet` and `DeviceTypeFilterSet` (`netbox/dcim/filtersets.py`). Probed against the disposable NetBox: `?id=1&id=999999` gives #1 alone, with 200.
