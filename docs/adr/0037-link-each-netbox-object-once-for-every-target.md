---
status: accepted
date: 2026-11-27
decision-makers: "@zeddD1abl0"
---

# Link each NetBox object once, for every target, to the file its primary definition is in

## Context and problem

[ADR 0006](0006-manage-only-linked-objects.md) has TrueUp manage only the NetBox objects a person imports. A link records the object's type and ID, and what it follows, its primary definition: "the source and path of a definition, or NetBox itself". [ADR 0013](0013-compose-objects-across-sources.md) lets a person switch the primary to another source's definition, or to NetBox. Milestone 2's step 19 builds links, import requests, `import` and `unlink`. Before plans exist, that leaves these questions open:

- Comparisons are kept for main and for each branch ([ADR 0036](0036-read-netbox-through-a-branch-named-on-the-command-line.md)). Are links kept per target too?
- Definitions keep their internal IDs only while their type, file and identity hold, and comparisons refer to those IDs. What does a link refer to, and what happens to it when its file defines another model, or goes?
- Where does `import` get its outcomes, when recorded comparisons can be stale against NetBox or the source?
- What is a request, and what happens to one whose object NetBox gains first?
- What does a primary of NetBox mean before overrides exist (milestone 5)?
- How is the primary switched, and what is audited?

## Decision drivers

- A link is a person's decision about an object, and must say the same thing wherever plans run.
- A link follows an object through upstream renames (ADR 0006).
- TrueUp never drops a person's decision on its own; a person removes it.
- `import` acts on what NetBox and the sources hold now, and never guesses which definition an object follows (ADR 0006).
- Two commands at once can't link one object twice.
- Nothing in this step writes to NetBox.

## Considered options

For links' targets:

1. One link per NetBox object, serving main and every branch
2. Links per target, as comparisons are, a branch seeing main's and its own

For what a link refers to:

1. The file of its primary definition: its source, type and path
2. The definition's internal ID

For requests:

1. A request is a link whose object NetBox hasn't got yet, in the same table
2. A table of requests apart from links

## Decision

Chosen options: "one link per NetBox object", "the file of its primary definition", and "a request is a link in the same table".

- **One link per NetBox object, for every target.** A branch takes its IDs from main's sequences, and a merge applies each create with its ID (netbox-branching 1.2.4; [ADR 0033](0033-runs-against-main-or-a-chosen-branch.md)), so an object has one ID in main and in every branch. Comparisons are kept per target because they are what TrueUp saw in each; a link is a decision about an object, which is the same in each. The only links that a branch holds alone are those to objects that only the branch has, which a run creates there (step 23). They are linked for that branch until it is merged, as the architecture already says. That doesn't change a link's key, since an ID is never used twice across branches, so step 23 adds a column to say which branch. Step 19's `import`, `follow` and `unlink` therefore act on main, and take no `--branch`. With branching on, `import` compares with main also while `netbox.protect_main` is on: it changes what TrueUp manages, not what NetBox holds, as ADR 0036 lets `compare` read main.
- **Keyed by NetBox.** A link is of one NetBox, by its URL as the client gives it, since object #3 means nothing in another NetBox: `netbox.url` with its scheme and host in lower case, without the scheme's default port, and without a trailing slash, so that two spellings of one NetBox share their links. NetBox has no ID of its own to key by instead: `/api/status/`'s `hostname` is the serving host's. Links recorded for another URL, such as one `netbox.url` named before, are left alone, and `links` counts them. Moving them to a new URL is later work.
- **The file, not the definition's ID.** A link to a definition read from a file names its source, type and path, and follows the file, whatever the file defines: a model renamed in the file is a rename that the next plan makes in NetBox (ADR 0006). A definition the format derives, such as devicetype-library's manufacturers, has no file, so its link names its identity instead, and a rename upstream leaves that link orphaned. Nothing refers to definitions or sources by a foreign key. A load that removes a file leaves its link orphaned, and so does a source removed from the configuration; the link stays until a person unlinks it, and finds its file again if the source returns under the same name. Step 20 reports orphaned links. One link is to each NetBox object, and one link or request follows each definition, per NetBox. Only objects that stand on their own (manufacturers and device types) are linked: component templates are managed within their device type (ADR 0006, [ADR 0026](0026-compare-children-by-their-key.md)).
- **A request is a link without its object.** A request is a row whose NetBox ID is empty, and which a plan is to create (step 22). It becomes a link in place, keeping its ID, when the object is created, or when `import` or a plan finds that NetBox has it now. One unique index then keeps a definition to one link or request. Migration 00007 adds the table, `links`, on both engines.
- **`import` compares again.** `import [source...]` takes `compare`'s sources and selection (`--manufacturer`, `--model`), `--existing` for every object NetBox has that a source defines (`compare`'s default), or `--all`. One of them is required, since importing changes what TrueUp manages. It compares live, as `compare` does, and never reads recorded comparisons, which can be of another load, an older NetBox, a branch, or part of a selection. It records no comparisons itself. For each object:
  - an object not managed is linked if it is a candidate, requested if it is absent, and refused, with its reasons, if it is a conflict, or if several sources define it, since which definition it follows is the person's to choose by naming one source;
  - a request whose object NetBox has now is linked in place, when its own definition is compared;
  - an object already managed is left as it is: `import` never switches what a link follows. An object is managed when a link is to its NetBox object, a link or request follows one of its definitions, or one recorded its identity, unless another object of the same import claims that one by its NetBox object or a definition, so that importing another source's definition, or a file moved upstream, never gives an object a second link or request; two claiming one object are refused, with both named. One found by its identity alone is left as it is, even once NetBox has the object, since the file it follows may define another model now.

  `--model` imports device types alone: their manufacturers are compared but not imported, and with `--model`, `--manufacturer` narrows the device types alone, so that the command a note suggests for one device type chooses that one. A manufacturer NetBox has is referred to and left alone (ADR 0006), and step 22's plan adds a missing one.
- **Recorded together, against the loads read.** `import` changes links in one transaction, with their audit events. That transaction checks that every source compared still has the load whose definitions were read, not only the sources of the definitions followed, since the choice of primary depends on every source. If one has changed, nothing is recorded. The transaction decides each object's link from the links as they are inside it, under the links table's lock on PostgreSQL and the write lock on SQLite, so two imports of one object, even from two sources' definitions, which no unique index tells apart, take turns. A source that can't be read at all records nothing, since it could define any object. NetBox is read as it is when compared: nothing is written to it, and every later step reads a linked object again by its ID.
- **`follow` switches the primary.** `follow SOURCE` compares that source's definitions in the selection, and switches each object's link, or request, to follow its definition. The definition must be a candidate for the linked NetBox object, or absent for a request. A conflict, and a link whose definition matches another NetBox object or none, are refused, even one that follows that definition already. A request whose object NetBox has now is switched, and stays a request, which importing from that source then links. A switch to a definition another link or request follows now, as when files move upstream, is refused, naming it, since one link follows a definition at a time; if this `follow` switches that one away, following again takes it. Objects that nothing links or requests are left out and counted, since `follow SOURCE --all` compares every definition of the source; so is one whose definition a link follows that another object claims by its NetBox object, which that object's switch moves on. `follow --netbox` switches links to follow NetBox, which means "leave it as it is". Until overrides (milestone 5) such a link manages no field, but the object stays managed, isn't linked again by `import`, and keeps its history. A request can't follow NetBox, since a plan would have nothing to create it from. `--netbox` is a flag, because a source may be named `netbox`.
- **`unlink` and `links`.** `unlink [source...]` removes the links the selection chooses, leaving the objects in NetBox as they are, and withdraws requests. It chooses by the object each link recorded and by the source it follows, configured or not, without reading NetBox, so that orphaned links can go too. `links` lists a NetBox's links and requests as recorded. These, and `follow`, join the top-level verbs [ADR 0018](0018-cli-conventions.md) lists, beside `import`. Each exits with 4 when nothing was recorded, or names matched nothing, or, for `follow`, nothing chosen is linked; `import` and `follow` exit with 5 when objects were refused.
- **Audited.** `link.added` (a candidate linked, or a request whose object NetBox has now), `request.added`, `link.primary_changed`, `link.removed` and `request.withdrawn`, one event for each object, in the change's transaction ([ADR 0034](0034-audit-what-changes-what-trueup-manages.md)). Each names the source followed, the object (such as `Dell / PowerEdge R640`), the NetBox and the object's ID there. Its details hold the link's ID, what it follows (as `{"kind": "definition", "source", "path", "identity"}` or `{"kind": "netbox"}`), the version of the source read, and when it was requested or linked, where that applies. An object already managed, or refused, changes nothing and records nothing. A `link.primary_changed` event names the source followed after the change, or before it, for NetBox, in its `source`, which `audit --source` filters by; its details name both. A request whose file now defines another object, such as a model renamed upstream, records what it would create now, found by its definition at `import`, so that selections and the identity a request recorded stay true; that follows the source, whose new version is audited already, so it records no event of its own.

This settles what ADRs 0006 and 0013 left open, without superseding either: "source and path" is the file, followed whatever it defines.

### Consequences

- Good, because a link means the same object in main and every branch, and a person imports once, not once per branch.
- Good, because a link follows its file through upstream renames, and outlives the file, the source, and loads, until a person removes it.
- Good, because a request becomes a link in place, keeping its ID for plans and the audit log.
- Good, because `import` decides from what NetBox, the sources and the links hold when it records, and two imports at once take turns.
- Bad, because an object someone created by hand in a branch can't be linked until the branch is merged. Step 22's planner finds it in its run's branch and links it there, rather than creating another.
- Bad, because it departs from the roadmap's wording, "against a run's target": before runs exist, the target is main.
- Bad, because a link whose NetBox URL changes, such as when `netbox.url` moves to a new host name, no longer applies until it is moved.
- Bad, because a derived definition renamed upstream leaves its link orphaned. For devicetype-library that is a manufacturer renamed in the library.
- Bad, because `import --all` against devicetype-library requests every device type NetBox hasn't got, about 13,000, at the cost of `compare --all`. Requests are withdrawn with `unlink`.
- Bad, because a release with migration 00007 can't be followed by an older one on the same database ([ADR 0021](0021-forward-only-migrations-when-opening.md)).

## Pros and cons of the options

### Links per target

- Good, because links would be kept as comparisons are, and abandoning a run would drop every link made in its branch.
- Bad, because a branch changing or unlinking one of main's links would need a row that hides main's, and two branches linking one object would need settling when both are merged.
- Bad, because with `netbox.protect_main` on, every import would happen in a branch, and main would hold no links until merges (step 24) moved them there.

### The definition's internal ID

- Good, because a link would join definitions and comparisons by ID.
- Bad, because a load gives a definition a new ID when its file defines another model, and deletes it when the file goes: the link would lose its object at an upstream rename, which ADR 0006 says it follows.

### A table of requests apart

- Good, because the architecture's storage table lists them apart.
- Bad, because "one link or request per definition" would span two tables, and a request becoming a link would move rows and change IDs.

## More information

- Step 19 of the [roadmap](../roadmap.md), and its pull request.
- netbox-branching 1.2.4: branches share main's ID sequences (`netbox_branching/provisioning.py`), and merges apply creates with their IDs (`ObjectChange.apply` in `netbox_branching/models/changes.py`).
- NetBox 4.7.2: `StatusView` in `netbox/netbox/api/views.py` gives `hostname` as `settings.HOSTNAME`, which defaults to `platform.node()` (`netbox/netbox/settings.py`).
- Definitions are keyed by source, type, path and identity, and a load deletes the rows whose key it doesn't hold (`deleteGoneDefinitions` in `internal/store/sqlite/definitions.go`).
