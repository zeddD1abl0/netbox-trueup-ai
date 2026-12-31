# Architecture

This document describes how NetBox TrueUp AI is designed: its components, how data moves between them, and where the trust boundaries are. Read it before you build or change a component.

**Status:** design. Milestones 1 and 2 are built: the CLI, configuration and logging; the SQLite and PostgreSQL store; the NetBox REST client (read and write); Git sources; the devicetype-library format; the object model and specs; the comparison engine; the audit log; links; runs, plans and apply; branch following and creation; and the permissions export. Milestone 3 (the web UI) is under way: steps 28 to 31 serve the shell, themes and security middleware, HTTPS and trusted proxies, local sign-in with sessions, and administration of users, roles and groups; the rest is planned in [roadmap.md](roadmap.md). Each component below names the milestone that builds it; [roadmap.md](roadmap.md) lists the steps. When the code and this document disagree, fix one of them in the same pull request. Decisions that had real alternatives are recorded as [ADRs](adr/), and this document links to them instead of repeating their reasoning.

## Principles

1. **TrueUp manages only what it is told to.** A NetBox object is managed only after a person imports a definition and TrueUp links the two. Unlinked objects, and fields a definition doesn't set, are left alone. TrueUp never deletes anything on its own. ([ADR 0006](adr/0006-manage-only-linked-objects.md))
2. **Only the latest version counts.** TrueUp reads the latest content of each source (for Git, the latest commit on the configured branch or tag) and never goes back to an older version. It records which version it read, so you can see what each comparison and sync was based on. ([ADR 0009](adr/0009-source-kinds-and-format-adapters.md))
3. **NetBox's rules, not ours.** Matching, defaults and field comparison follow what NetBox 4.7 does, taken from its source code and API schema. Each rule cites where it came from. ([ADR 0003](adr/0003-initial-netbox-target.md), [ADR 0008](adr/0008-describe-object-types-with-specs.md))
4. **Compare, plan, then write.** Nothing reaches NetBox except from a stored plan that a person approved, written to main, or into a NetBox branch that a person then merges in NetBox. Teams that need change management can require approval by others, tie each plan to an external change, and send every plan through a branch; a single user isn't slowed down by any of it. ([ADR 0010](adr/0010-write-through-reviewed-plans.md), [ADR 0016](adr/0016-permissions-and-approval-policies.md), [ADR 0033](adr/0033-runs-against-main-or-a-chosen-branch.md))
5. **Every change has a name on it.** Every action in TrueUp, and every write to NetBox, is recorded with who did it, when, how and with what result, and can be streamed to other systems. ([ADR 0014](adr/0014-audit-every-action.md))
6. **Everything from outside is untrusted.** Source files, NetBox responses and browser input are validated before they are used. See [Trust boundaries](#trust-boundaries).
7. **One binary at any scale.** The same binary runs as a CLI, as a single-node server on SQLite, or as a cluster of replicas on PostgreSQL.

## Extension points

TrueUp starts narrow and grows along three independent axes. Each axis has its own extension point, so growth on one doesn't require changes to the others, or to the comparison engine, planner or UI.

| Axis | First | Later | Extension point |
| --- | --- | --- | --- |
| [Source kinds](#sources) | Git | HTTP, local files, others | A source kind: fetch content and produce snapshots |
| [Formats](#formats-and-validation) | devicetype-library | Other layouts, such as a format for any NetBox object | A format adapter: turn the files in a snapshot into definitions |
| [Object types](#object-model-and-specs) | Manufacturers, device types and their component templates | Module types, module type profiles, module bay types, rack types, and more | A spec, plus mapping in each format that carries the type |

devicetype-library itself already spans several object types: about 13,200 device type, 2,050 module type and 150 rack type files. Module types refer to a module type profile by name, so profiles join with module types.

## Vocabulary

| Term | Meaning |
| --- | --- |
| Source | Where definitions come from: a kind, a location, a format, and the paths to read. For example, devicetype-library's Git repository at `master`. |
| Source kind | How a source's content is fetched: Git first, then HTTP, local files and others. |
| Snapshot | A source's latest content, read at a single version (a commit for Git, a content digest for other kinds) so that one run never mixes files from different versions. TrueUp keeps only the latest snapshot of each source. |
| Format | The layout of a source's files and how they map to NetBox objects. The first format is devicetype-library's. |
| Object type | A NetBox model TrueUp understands, such as `dcim.devicetype` or `dcim.interfacetemplate`. |
| Spec | The declarative description of an object type: endpoint, fields and their semantics, uniqueness rules, dependencies. |
| Definition | One object as one source describes it, such as the device type in `device-types/Dell/PowerEdge-R670.yaml`. Several sources can define the same object. |
| Primary definition | What a managed object follows, chosen when it is imported: one source's definition, or NetBox, which means "leave it as it is" apart from its overrides. |
| Override | A choice, for one field of one object, to take its value from somewhere other than the primary definition: another source, NetBox ("leave it"), or a local edit stored in TrueUp's database. |
| Desired object | The primary definition after injected values and overrides are applied: what TrueUp wants NetBox to hold. |
| Observed object | The object as NetBox returns it, normalized through the same spec. |
| Side-by-side comparison | Every version of one object in columns, field by field: each source's definition, NetBox's object, the live edit and the desired object. |
| Import | A person's request to bring an object under management, following a chosen definition: link it to the matching NetBox object, or request that a plan create one. |
| Link | The record that a NetBox object (object type and ID, in one NetBox) is managed, and what it follows: its primary definition's file (source and path), or NetBox. One link serves main and every branch, since an object keeps its ID in all of them. |
| Request | A link whose object NetBox hasn't got yet, which a plan is to create; it becomes a link in place once the object exists. |
| Plan | A stored, ordered list of writes that would bring linked NetBox objects in line with their desired objects. |
| Approval policy | An optional rule, for some scope of objects, that a plan needs approval from particular people before it reaches NetBox. Off by default. |
| Change reference | The ticket for the external change a plan belongs to, by URL or by ticket number. |
| Run | A person's work to true-up one target of a NetBox: main, or a branch. The target is chosen first; the run holds its plans, and ends when the person finishes or abandons it. |
| Branch | A NetBox branch, from the netbox-branching plugin, that a run writes into, and a person reviews and merges in NetBox. |
| Audit event | The record of one action: who did it, what, when, how and with what result. |

## System context

```mermaid
flowchart LR
    operator(["Operator<br/>browser or CLI"])
    idp(["Identity provider<br/>OIDC, SAML, SCIM"])
    src[("Sources<br/>Git first; HTTP, files later")]
    netbox["NetBox 4.7<br/>REST API"]
    db[("SQLite or PostgreSQL")]
    obs(["Prometheus,<br/>OpenTelemetry collector"])
    ext(["Webhook receivers,<br/>log and SIEM pipelines"])

    subgraph trueup["NetBox TrueUp AI: one or more replicas"]
        app["netbox-trueup-ai"]
    end

    operator -- "HTTPS, or CLI on the host" --> app
    idp -- "who signed in" --> app
    app -- "fetch; write only for export" --> src
    src -.->|"push webhooks"| app
    app -- "read; write through approved plans" --> netbox
    netbox -.->|"change webhooks"| app
    app <--> db
    obs -- "scrape /metrics" --> app
    app -- "OTLP" --> obs
    app -- "events, audit log" --> ext
```

## Components

| Component | Responsibility | Planned package | Milestone |
| --- | --- | --- | --- |
| [Sources](#sources) | Fetch content, record snapshots, read the files in a snapshot | `internal/source/...` | M1 (Git), M9 (more kinds) |
| [Formats](#formats-and-validation) | Parse and validate source files, and map them to definitions | `internal/format/...` | M1 |
| [Object model and specs](#object-model-and-specs) | Generic objects, and a spec for each object type | `internal/model/...` | M1 |
| [Comparison engine](#comparison-engine) | Group definitions across sources, match them to NetBox, and compare any number of versions of an object | `internal/compare` | M1 |
| [NetBox client](#netbox-client) | REST access: reads in M1, writes in M2 | `internal/netbox` | M1, M2 |
| [Storage](#storage) | Database access and migrations | `internal/store/...` | M1 |
| [Configuration](#configuration) | Declared and runtime settings, including encrypted secrets | `internal/config` | M1, M3 |
| [Linking, planning and applying](#linking-planning-and-applying-m2) | Links; building, storing and applying plans | `internal/sync`, `internal/apply` | M2 |
| [Change management](#change-management) | Change references and NetBox branches; approval policies that can be turned on | `internal/sync`, `internal/policy` | M2, M4 |
| [Identity, access and audit](#identity-access-and-audit) | Sign-in (local, OIDC, SAML, trusted proxy), SCIM provisioning, built-in and custom roles, scoped permissions, and an append-only record of every action | `internal/auth`, `internal/policy`, `internal/audit` | M2 (audit), M3 (sign-in, SAML, proxy auth, SCIM, roles), M4 (scopes, approval policies) |
| [Web UI](#web-ui-m3) | Browse, compare side by side, edit live, import, review and apply, settings, users and roles | `internal/web` | M3 |
| [Jobs](#web-ui-m3) | Run fetches, loads, comparisons, plans and applies in the background | `internal/jobs` | M3 (in-process), M6 (River, leases) |
| [Overrides and injected values](#overrides-and-injected-values-m5) | Compose desired objects from the primary definition, other sources, NetBox and edits | `internal/override` | M5 |
| [High availability](#high-availability-m6) | Schedules, leader election, job leases | `internal/cluster` | M6 |
| [Observability](#observability) | Logs, metrics for Prometheus and OpenTelemetry, traces | `internal/telemetry` | M1 (logs), M6 |
| [Events and integrations](#events-and-integrations-m7) | Inbound webhooks, outbound webhooks, streaming the audit log out | `internal/events`, `internal/webhook` | M7 |

### Data flow

```mermaid
flowchart TB
    repo[("Sources")]
    api["NetBox REST API"]
    db[("Database")]

    subgraph app["TrueUp"]
        fetch["Sources<br/>fetch, snapshot"]
        format["Format<br/>parse, validate, map"]
        group["Group definitions<br/>by object"]
        layers["Compose<br/>primary definition,<br/>injected values, overrides"]
        reader["NetBox client<br/>read"]
        compare["Comparison engine"]
        planner["Planner"]
        review{{"A person reviews<br/>and approves"}}
        executor["Executor"]
        writer["NetBox client<br/>write"]
    end

    repo -- "latest content" --> fetch
    fetch --> format
    format -- "definitions" --> group
    group --> layers
    layers -- "desired objects" --> compare
    api -- "observed objects" --> reader
    reader --> compare
    compare -- "diffs" --> planner
    planner -- "plan" --> review
    review --> executor
    executor --> writer
    writer -- "POST, PATCH with If-Match" --> api

    fetch -.->|snapshots| db
    format -.->|definitions, loaded once per version| db
    compare -.->|comparisons| db
    planner -.->|plans| db
    executor -.->|"history, links"| db
    db -.->|"links, overrides"| layers
```

In milestone 1 the flow stops at the comparison engine: TrueUp reads, compares and reports, and records what it compared.

```mermaid
sequenceDiagram
    actor Op as Operator
    participant CLI as compare command
    participant Src as Sources and format
    participant NB as NetBox client
    participant Cmp as Comparison engine
    participant DB as Database

    Op->>CLI: compare
    CLI->>NB: check NetBox version and token
    opt with --fetch
        CLI->>Src: fetch the latest version, and read it with its format
        Src->>DB: record the snapshot, and load its definitions and file errors
    end
    opt the database holds nothing this release read from the version last fetched
        CLI->>Src: read the version in the cache with its format
        Src->>DB: load its definitions and file errors
    end
    CLI->>DB: read the definitions and file errors
    DB-->>CLI: definitions, file errors
    CLI->>NB: list manufacturers, and the device types and templates of those named
    NB-->>CLI: observed objects
    CLI->>Cmp: match and diff
    Cmp-->>CLI: outcomes and differences
    CLI->>DB: record comparison
    CLI-->>Op: report as text or JSON
```

Milestone 2 adds importing, planning and applying:

```mermaid
sequenceDiagram
    actor Op as Operator
    participant TU as TrueUp
    participant DB as Database
    participant NB as NetBox

    Op->>TU: import a selection of definitions
    TU->>DB: store links for matched objects, and import requests
    Op->>TU: plan, against main or a branch
    TU->>NB: read linked objects with their ETags, in the run's target
    TU->>DB: store the run and its plan
    TU-->>Op: plan for review
    Op->>TU: apply the plan, by its number
    TU->>DB: take the NetBox's apply lock, recover any apply interrupted
    TU->>DB: check the plan is current, mark it applying
    loop each write, in the plan's order
        TU->>DB: record the write as started
        TU->>NB: POST or PATCH, with If-Match and changelog_message
        NB-->>TU: result, or 412 if the object changed
        TU->>DB: record the result, link created objects
    end
    TU->>DB: mark the plan applied, release the lock
    opt the run's target is a branch
        Op->>NB: merge the branch, after a change request where one is required
        TU->>NB: read the branch's status
        TU->>DB: record the merge
    end
    Op->>TU: finish the run
```

## Sources

A source is where definitions come from. Each source has a **kind**, which decides how its content is fetched, and a **format**, which decides how its files are read ([ADR 0009](adr/0009-source-kinds-and-format-adapters.md)). The two are independent: the devicetype-library format reads the same files whether they come from Git, over HTTP or from a local directory.

| Kind | Fetches | Snapshot version | Milestone |
| --- | --- | --- | --- |
| Git | The latest commit on a branch or tag of a repository | The commit | M1 |
| HTTP | A file or an archive at a URL | A digest of the content | M9 |
| Local files | A directory on the server | A digest of the content | M9 |
| Others, such as a catalog API | Defined by the kind | Defined by the kind | When needed |

A source is configured with a name, a kind, a location (a repository URL, a URL or a directory), settings specific to its kind such as a Git branch or tag, a format, include and exclude path patterns, a reference to its credentials, and later a fetch schedule.

Every kind does the same job behind one interface:

- **Latest only.** A fetch reads the source's latest content and replaces the previous snapshot. Older versions are never read again, for comparing, planning or display.
- **Snapshots.** A fetch records the source's version, time and outcome in the database, and the files the snapshot contains, each with its path, size and digest. A failed fetch records its outcome and keeps the previous snapshot, as the cache does. Comparisons, plans and links record the version they used, so you can see what they were based on. Nothing outside the source layer knows which kind produced a snapshot.
- **Loads.** Each version fetched is read once, with the source's format, and its definitions and the problems with its files are kept in the database, which everything else reads them from; a source's files are read again only by its next version, or by a release whose format reads them differently ([ADR 0029](adr/0029-keep-a-lookup-table-of-definitions.md), [Storage](#storage)).
- **Limits and paths.** Limits on file size, file count and path patterns are applied before any file is parsed. Paths are normalized and confined to the snapshot: no absolute paths and no `..`, and symbolic links are skipped.

### Git sources (M1)

- **Fetching** uses go-git v6, so neither the binary nor the container image needs a `git` executable ([ADR 0020](adr/0020-git-sources-with-go-git.md)). Each node keeps a cache in its data directory, `<data_dir>/cache/sources/<name>/`: a bare, shallow, single-branch clone of the latest commit, in a directory of its own. A fetch that finds a new commit makes a new clone, and switches to it only once it is complete and its files have passed every check, so a failed fetch leaves the previous one. The cache is disposable; deleting it costs a re-fetch. `netbox-trueup-ai source fetch` fetches the configured sources.
- **Versions.** A fetch resolves the configured branch or tag, or the default branch, to its latest commit, which becomes the snapshot's version. If the cache already holds that commit, nothing is downloaded.
- **Repository size.** A clone asks the server to leave out files larger than the source's `max_file_size` (a `blob:limit` partial-clone filter), which TrueUp would skip anyway. At the default of 1 MiB, devicetype-library downloads 489 MB rather than 871 MB, and at 128 KiB 64 MB, with every YAML file still in. go-git can't fetch a left-out file later, so raising `max_file_size` means a new clone. A server that can't filter sends everything, up to `max_fetch_size`.
- **Reading** walks the commit's tree in Git's object store. Nothing is checked out to disk, so hooks, filters and submodules never come into play, and a symlink is just a tree entry that TrueUp skips.
- **Transport.** `https` only for now, with TLS always verified, no redirects, a proxy only from `HTTPS_PROXY`, and nothing read from Git's own configuration or credential helpers. Credentials for private repositories, and `ssh`, come later.

### Writing to sources (M10)

A Git source can be marked writable. Exporting a NetBox object writes its definition, in the source's format, to a branch, and links the object to the new file. Write credentials are separate from read credentials, and normal syncing never needs them. Other kinds may support writing later.

## Formats and validation

A format turns the files in a snapshot into definitions, without knowing which source kind produced them. Each format is an adapter in its own package. The first is devicetype-library's ([ADR 0009](adr/0009-source-kinds-and-format-adapters.md)), starting with its device types; its module and rack types follow.

For each file, the adapter ([ADR 0024](adr/0024-read-source-files-as-pyyaml-does.md)):

1. parses the YAML with `go.yaml.in/yaml/v3` into a node tree, and reads every unquoted value as PyYAML's `SafeLoader` does, since NetBox's own YAML import and the library's tests read files with it: `yes` is true, `010` is 8, and `02351930`, which isn't octal, is text. A file is at most 256 KiB, 16 levels deep and 50,000 nodes, and holds one document, a mapping. Anchors, aliases, merge keys, tags, keys that aren't text and keys given twice are refused, and so are values NetBox can't hold, such as dates where it wants text, and infinity;
2. validates it against the format's JSON schema. For devicetype-library these are the library's own `schema/*.json` files from the same snapshot, each known by its `$id`, compiled with a loader that refuses every URL. The format adds `schema/*.json` to a source's include patterns, so that a source that includes some device types only still has them, and without them, or if they don't compile, the source reads nothing;
3. maps it to definitions in the object model, converting the format's layout to NetBox's (see below);
4. validates the definitions against their specs: types, lengths, choices and required fields as NetBox 4.7 defines them.

A file that fails any step is reported with its path, line and column, the field, such as `interfaces[3].type`, and the reason, in TrueUp's words, quoting values cut short, and skipped. It doesn't stop the rest of the snapshot. Warnings point at what TrueUp reads but NetBox may not take as it is, such as a choice an administrator would have to add, and two definitions NetBox couldn't hold together.

The mapping step is where a format and NetBox differ. For devicetype-library:

- `manufacturer` is a name. It becomes a reference to a `dcim.manufacturer`, matched by name as NetBox's own import does (`DeviceTypeImportForm` in `dcim/forms/bulk_import.py`): exactly, case and white space included, and resolved to an ID when planning. A name with white space at an end is refused, since NetBox would trim the manufacturer's name and then not find it.
- Manufacturers are objects in their own right, not just references. The library has no manufacturer files, so the adapter derives a manufacturer definition for each name the library's valid files give: the name, and a slug made the way NetBox's UI makes one (`slugify` in `project-static/src/buttons/reslug.ts`, cut to 50 characters, since the slug field of NetBox's organizational models sets no `maxlength`). A derived value like that slug is used only when TrueUp creates the object; for an existing manufacturer it isn't managed, so importing never rewrites a slug other tools rely on. Each spelling of a name is a manufacturer of its own, as it is to NetBox's import: the library names both `Netgear` and `NETGEAR`, which would both get the slug `netgear`, and that is reported, for a person to settle in NetBox or in the source. A derived manufacturer has no file of its own: it is identified by its source and name, lists the files that name it, and goes away with the last of them. Manufacturers are then listed, compared, imported and synced like any other object, and other sources can define them more fully.
- Component lists use hyphenated keys (`console-ports`, `front-ports`). Each becomes a collection of child objects of the device type (`console_ports`), with the keys NetBox's import form takes and the library's schema allows. `inventory-items` is ignored, with a warning, once TrueUp has checked it is a list of mappings, as NetBox's import does: NetBox has deprecated inventory item templates in favour of modules, and TrueUp doesn't support them ([ADR 0028](adr/0028-no-inventory-item-templates.md)).
- `port-mappings` is a separate list, but NetBox 4.7's REST API takes a front port template's mappings as a nested `rear_ports` list (`FrontPortTemplateSerializer` in `dcim/api/serializers_/devicetype_components.py`), and replaces the whole set whenever that list is sent (`PortSerializer` in `dcim/api/serializers_/base.py`). The adapter folds each mapping into its front port, keyed by its position on the front port ([ADR 0027](adr/0027-nest-port-mappings-in-their-front-port.md)). As NetBox's import does, it refuses a mapping that names a port the file hasn't got, maps to a rear port position beyond the rear port's positions, or maps a front or rear port's position that another mapping does.
- `is_powered` is a hint for the library's own tests, and `front_image` and `rear_image` are booleans saying an image file exists. None of them is a NetBox field. They are kept as metadata and never sent to NetBox. NetBox's own YAML import ignores them too, because `DeviceTypeImportForm` doesn't list them.
- The library doesn't carry some NetBox 4.7 fields, such as `end_of_life`, `cooling_method`, `exclude_from_utilization` and `default_platform`. Since TrueUp manages only the fields a definition sets, those stay under NetBox users' control unless an override or injected value sets them. A key the library's schema starts to allow before the adapter reads it is a warning, and ignored.

devicetype-library holds 13,187 device type files that name 402 manufacturers, in 398 directories, as of November 2026; TrueUp reads them all in about 2 seconds. A source's include patterns limit what is read. `netbox-trueup-ai list` prints a source's definitions and problems, from the version last fetched.

## Object model and specs

TrueUp handles NetBox objects generically: an object is an object type plus a map of field values. A value is a string, integer, decimal, boolean, date, choice, reference, set or child collection. What each object type means lives in its spec ([ADR 0008](adr/0008-describe-object-types-with-specs.md)), which declares:

- the REST endpoint, and the object types it depends on (a device type needs its manufacturer);
- the object's identity: the one uniqueness rule that says two definitions, or a definition and a NetBox object, are the same thing. For device types that is manufacturer and model; for manufacturers, the name;
- the uniqueness rules NetBox enforces, from the model's fields and `Meta.constraints`: `name` and `slug` each for manufacturers (`OrganizationalModel` in `netbox/models/__init__.py`), `(manufacturer, model)` and `(manufacturer, slug)` for device types (`dcim/models/devices.py`), `(device_type, name)` for component templates (`dcim/models/device_component_templates.py`), and `(front_port, front_port_position)` and `(rear_port, rear_port_position)` for port mappings (`PortMappingBase` in `dcim/models/base.py`). Specs also record where a rule has gaps. An interface template's `(parent, channel_id)` doesn't cover an interface without a parent: its `parent` is null, and PostgreSQL treats nulls as distinct;
- each field's type, whether it is writable, nullable, blank or required, its default, and how NetBox normalizes it. Where NetBox's own import gives a field another default than its REST API, the spec records both: a device type's `is_full_depth` is true through the API but false through the import, which fills a form and takes a missing checkbox as false, and the import requires `u_height`, which the API defaults to 1;
- child collections, such as the component templates on a device type, and the key that identifies a child within its parent;
- the write shape, where it differs from what the API returns: a reference read as a brief object and written as an ID, a generic reference carried in two fields (an IP address's `assigned_object_type` and `assigned_object_id`), or children with no endpoint of their own, which a parent carries in one of its fields, as a front port template carries its mappings in `rear_ports`;
- citations of the NetBox files and classes the spec follows, at the pinned version.

Specs live in `internal/model`, one package per NetBox app, starting with `internal/model/dcim`. An object's values are kinds of their own: a decimal is exact, an integer coefficient over a power of ten, so `u_height: 1` and `1.0` are the same value; a date has no time zone; a choice is its stored value; and a field that is null differs from one that is blank and from one a definition doesn't set at all. The values of choice fields are generated from NetBox's schema, and a spec marks those an administrator can change through NetBox's `FIELD_CHOICES` setting, such as a device type's `airflow`.

A contract test checks every spec against the OpenAPI schema (`/api/schema/`) of the target NetBox: the fields exist, writability, types, nullability, lengths and bounds agree, and choice values match, and every field of the API is either described or ignored with a reason. Unit tests check a trimmed snapshot of the schema that each spec package commits, and integration tests check that the snapshot matches the disposable NetBox's schema, and that NetBox's defaults, normalization and validation are those the specs describe ([ADR 0023](adr/0023-check-specs-against-the-schema-with-plain-json.md)). Comparison, overrides, planning, the UI's diff views and the permission-set generator all work from specs. Supporting a new object type therefore means writing its spec and tests, not new comparison code. The `netbox-parity` project skill holds the procedure for writing a spec from NetBox's source, and the `add-netbox-object` skill ([tooling.md §1.4](tooling.md#14-project-skills-we-will-write-these)) the checklist for a whole object type.

Definitions refer to other objects by natural key, such as a manufacturer's name. References are resolved to NetBox IDs when planning.

## Comparison engine

The comparison engine is pure: it takes objects and specs and returns differences, with no I/O. It is fuzzed, and it is the part of the project most worth getting exactly right.

**Grouping across sources.** Several sources can define the same object: a Git source and a file source might both define a Dell PowerEdge R710. Definitions are grouped into objects by their spec's identity rule, as NetBox would store it: two device type definitions with the same manufacturer and model, white space at the ends aside, describe the same object, and a difference in slug shows as a difference. Different objects that would leave NetBox holding the same values for another of its uniqueness rules, such as one slug for two models, clash: NetBox couldn't hold both, so each is a conflict for a person to resolve. A definition would hold its own value of a field it manages, and NetBox's object's otherwise; values a NetBox object either matches already holds aren't a clash, since comparing with NetBox reports them on the definition that would change them. Clashes are looked for among the objects compared. If one source defines an object twice, the object is a conflict too. Grouping works the same for any number of sources ([ADR 0032](adr/0032-compare-definitions-across-sources-as-objects.md)).

**Matching NetBox.** A linked object is compared with the NetBox object its link names, by ID, whatever NetBox calls it now: every other object one of the type's rules matches, its identity included, is a collision, so a model renamed upstream is a difference, and renamed into a name another NetBox object has, a conflict ([ADR 0038](adr/0038-compare-linked-objects-by-id.md)). Which link an object is compared as is the rule `import` claims objects by ([ADR 0037](adr/0037-link-each-netbox-object-once-for-every-target.md)): an object one link claims is that link's, and two claiming one make it a conflict. For an unlinked object, or one a request claims, the engine looks for the NetBox objects its definitions would collide with under NetBox's uniqueness rules, if they were created ([ADR 0025](adr/0025-match-by-netbox-uniqueness-rules.md)). Values count exactly, as PostgreSQL's deterministic collations compare them, case and white space included: a definition's as NetBox would store them, normalized through the spec, and NetBox's as it returns them. A value the format derived, such as a manufacturer's slug, counts only where TrueUp would create the object: once the identity matches, it can't collide, since importing never writes it. A reference, such as a device type's manufacturer, is resolved to a NetBox ID by the identity of what it refers to, exactly, as NetBox's own import finds a manufacturer by name; a device type whose manufacturer NetBox lacks is absent. Two NetBox objects with the same values for one rule, which NetBox's constraints forbid, are reported as a conflict, never trusted to say which is the match, and so is a device type whose manufacturer's name both have. Each definition gets an outcome against NetBox, which is recorded, and so does each object, which says what happens next: claimed by two links, a conflict; its link orphaned, orphaned; then missing; a conflict if one of its definitions is, if a source defines it twice (in an object a link claims, its primary, and its primary's source), or if it clashes; requested for a request; linked; and otherwise the outcome its definitions share, since one identity matches one NetBox object or none. An object is in step when it is a candidate or linked, and NetBox and every definition agree on every field managed:

| Outcome | Of | Meaning |
| --- | --- | --- |
| Candidate | Definition, object | The identity rule matches one NetBox object, and no other uniqueness rule collides with a different object. For example, the model matches and the slug differs, which shows as a difference. Importing links to it. |
| Absent | Definition, object | Nothing matches. Importing creates the object. |
| Conflict | Definition, object | Creating the object would collide with a NetBox object that isn't its match, or for a linked one, renaming it would: the model matches one device type and the slug another, or only the slug matches. An object two links claim is one too. A person decides. |
| Linked | Definition, object | Compared with the linked NetBox object, by its ID, and nothing else collides. A plan updates what differs between the primary and NetBox. |
| Missing | Definition, object | Linked, but NetBox hasn't got the object any more, in the target compared. A person decides. |
| Requested | Object | A request claims it: a plan creates it, or links it in place once NetBox has it. Its definitions are absent, or candidates. |
| Orphaned | Object | Its link or request follows a definition that isn't there: the file has gone or doesn't read, the source isn't configured, or the format no longer derives it. A person unlinks it, or follows another definition. |

**Scope.** By default a comparison takes what NetBox has: the objects any of whose definitions match a NetBox object, or would collide with one, with all of their definitions; the definitions of objects NetBox hasn't got are only counted. A selection, such as a manufacturer or a model, takes what it names, absent included, and a device type's manufacturer with it; `--all` takes everything ([ADR 0030](adr/0030-compare-what-netbox-has-by-default.md)). Every object a link or request claims joins the default scope, absent included, and links that claim nothing compared and are orphaned, or follow NetBox, are shown alone; a selection chooses links by the object each recorded too ([ADR 0038](adr/0038-compare-linked-objects-by-id.md)). The scope comes from the same matching that compares: each definition is first matched cut down to its unique values, the fields its type's identity and uniqueness rules name, its references to objects that stand on their own, and which of those were derived. Matched with the same objects, that gets the whole definition's match, and so its outcome, but for a candidate whose NetBox object holds a child twice, which only the whole finds; so only the definitions in scope are read whole.

**Side by side.** The engine compares any number of versions of one object at once: each source's definition, NetBox's object, the live edit in the UI, and the desired object. The result is a table with a row for every field path any version sets, including children, and a column for each version, marking where the versions differ. This is the view people use to decide which source an object follows and which fields to override. A plan's diff, desired object against NetBox, is the two-column case. In milestone 1 the columns are each definition of the object and NetBox's object. Each definition is compared with NetBox alone, and an object's table is built by merging its definitions' comparisons: a definition's cell is unset where it doesn't set the field, and on a child's row, false where it has the child's parent but not the child; a row differs where two cells that are set differ, so differences between sources count, and is managed where some definition manages it. In an object a link or request claims, only its primary manages: a row is managed where the primary manages it, and differs where the primary's cell and NetBox's do, as a plan compares them, so other sources shown beside it don't make it differ ([ADR 0038](adr/0038-compare-linked-objects-by-id.md)). Each row's path is a list of steps, a field's or a collection's name, or a child's key ([ADR 0026](adr/0026-compare-children-by-their-key.md)); each cell is unset or holds a value, null included; and a row is managed when the definition sets the field and it isn't derived on an object NetBox has. Each child has a row of its own, saying whether each version has it, and rows for the fields the definition sets or NetBox holds at other than their defaults; a child only NetBox has is reported, but isn't managed. A nested collection, such as a front port's mappings, is compared within its parent, and its rows' paths go on from the parent's, such as `front_ports["FP1"].rear_ports[1].rear_port`; under a front port NetBox lacks, its mappings' NetBox cells are unset, so the front port is one difference ([ADR 0027](adr/0027-nest-port-mappings-in-their-front-port.md)). A difference is a managed row whose versions differ. `compare --output json` prints this structure, and the database records it ([usage.md](usage.md#reading-the-json)).

**Field ownership.** When planning, only the fields the desired object sets are compared. A definition that leaves a field out doesn't manage it, which matches NetBox's own import: when a record carries an `id`, only the fields present in it are updated (`_process_import_records` in `netbox/views/generic/bulk_views.py`). Defaults matter only when an object is created; NetBox applies them, and the plan shows them so the reviewer sees what will be created.

**Normalization.** Every version goes through the same spec, so values are compared as NetBox stores them, not as they happen to be written. Examples from NetBox 4.7.2:

- Choice fields read back as `{value, label}`, or `null` when blank (`ChoiceField.to_representation` in `netbox/api/fields.py`). TrueUp compares the value, and treats blank and null alike.
- Decimals are compared as decimals at the field's precision, so `u_height: 1` equals `1.0`. `u_height` is a `DecimalField` with one decimal place, and the API returns decimals as JSON numbers (`COERCE_DECIMAL_TO_STRING: False` in `netbox/settings.py`).
- Strings are compared after trimming leading and trailing whitespace, as Django REST Framework's `CharField` does to input, with Python's `str.strip`, which counts four more characters as whitespace than Go does (U+001C to U+001F).
- References are compared by NetBox ID once resolved. Sets, such as tags, ignore order. Port mappings are a front port's children, told apart by their position on the front port, as NetBox's own `reconcile_port_mappings` tells them apart (`dcim/utils.py`), and a mapping's rear port compares by its name within the device type.
- Children are matched by their key within the parent. If a key matches more than one child in NetBox, which NetBox's constraints forbid, the object is reported as a conflict, and neither child is compared.

**Output.** For each object: its outcome, the side-by-side table, and for planning the differences between the desired object and NetBox (field changes, children to add or change, children present only in NetBox, which are reported but never removed, and the fields left unmanaged). The CLI prints text or JSON, and the UI renders the same structure.

## NetBox client

TrueUp uses its own thin REST client, `internal/netbox`, built on `net/http` alone ([ADR 0019](adr/0019-own-netbox-rest-client.md)). The client covers exactly what TrueUp needs, and `netbox-trueup-ai netbox check` uses it to check that NetBox is supported, that the token can read every object type TrueUp reads, and that it can add and change every one TrueUp writes:

- **Version check.** It calls `GET /api/status/` on connect, and refuses to work with any NetBox release but 4.7.x ([ADR 0003](adr/0003-initial-netbox-target.md)). Every later answer must carry the same `API-Version` header, `4.7`, so a NetBox upgraded mid-run is noticed.
- **Authentication.** v2 tokens (`Authorization: Bearer nbt_…`). v1 tokens still work on 4.7 but are deprecated and removed in NetBox 5.0, so TrueUp warns when one is used. On connect, `/api/authentication-check/` confirms the token: NetBox refuses a bad token everywhere, but a proxy that drops the `Authorization` header leaves a request without one, which `/api/status/` answers when `LOGIN_REQUIRED` is off. The token is never logged, request logging redacts the `Authorization` header, and the token is removed from any text NetBox sends back before it reaches an error.
- **Reads.** Cursor pagination (`?start=`) for full listings, following NetBox's next link rather than page sizes, since NetBox quietly caps pages at its own `MAX_PAGE_SIZE`. Children are read with filters covering many parents per request, not one request per object, so read cost scales with the selection, not the library. NetBox ignores filters it doesn't know, so the client checks that each child belongs to a parent it asked for. `compare` lists every manufacturer, and the device types of the manufacturers the definitions name, by `manufacturer_id`, since both device type rules include the manufacturer, then the linked device types those listings didn't give, by `id`, which takes any of the IDs given and leaves out one NetBox hasn't got, and then the component templates of the device types the definitions match or are linked to, by `device_type_id`, one listing for each collection; it asks for `fields=` the spec's fields and nested collections alone, such as a front port template's mappings in `rear_ports`, and an answer that doesn't decode through the spec fails the command rather than leaving an object out.
- **Permissions.** NetBox answers 403 for a list the token's user may not view, so the client can tell which object types a token can read. Only a 403 with NetBox's `API-Version` header counts; one from a proxy or firewall is an error. What the token may write it learns without writing: `OPTIONS` on a list endpoint needs only an authenticated user, and NetBox lists `POST` among its actions only if the token may add the objects, and `PUT` only if it may change them, both taking the token's `write_enabled` into account (`BulkOperationMetadata.determine_actions` in `netbox/netbox/api/metadata.py`). A permission with constraints counts as granted, for writing as for reading. `permissions export` writes the permissions TrueUp's token needs, from the specs and the settings, as a JSON array for NetBox's permissions API: view on what TrueUp reads, add and change on what it writes, netbox-branching's view where branches are used and its add where branch management is on, never delete, merge, revert, archive, sync, migrate, NetBox Changes' bypass or a superuser ([ADR 0043](adr/0043-export-the-permissions-trueups-token-needs.md)).
- **Writes (M2).** `POST` of one object or of a JSON array, and `PATCH` of one object, each with a `changelog_message`, and `If-Match` on updates ([ADR 0039](adr/0039-write-to-netbox-once.md)). A client writes only if it was made to (`Options.Writes`), which only applying a plan will do, so every other command is read-only by construction. Each write is one request, never retried, with no query: TrueUp never uses `?background=true`, since NetBox runs those writes without the branch header, so they would land in main ([Change management](#change-management)), and a body over Django's 2,621,440 bytes isn't sent, since NetBox would answer it with a 500.
  - **ETags.** NetBox makes an object's ETag from its `last_updated`, or `created` when that is null, as Python's `isoformat` writes it in UTC (`ETagMixin._get_etag` in `netbox/netbox/api/viewsets/__init__.py`), but gives one only for a single object, never in a listing. The client derives it the same way from what the listing read (`ETagOf`), and refuses an object read without those fields, binding it to the very read the plan is built from, and checks its derivation against the `ETag` header of every create and update, which it asks for without compression, since a proxy that compresses an answer may change its ETag; an answer without the header can't be checked, and the client warns once. A proxy in front of NetBox must pass `If-Match` on, which the client can't check without writing. NetBox checks `If-Match` on a bulk `PATCH` too, but checks each object against every ETag sent, and its 412 doesn't say which object changed, so updates go one object at a time.
  - **Outcomes.** A write that fails is **not sent**, when it never left TrueUp, as when no connection could be made; **refused**, when NetBox answered with a 4xx carrying its `API-Version`, which it gives before it changes anything or as it rolls back, among them a 412 with the object's current ETag and netbox-branching refusing the branch; or **uncertain**, for anything else after sending: no whole answer, a 5xx, an answer a proxy gave, or a success that isn't exactly what was asked for. An uncertain write that NetBox answered gives NetBox's request ID (`X-Request-ID`), which NetBox records with every change the request made, so its changelog, filtered by `request_id`, says what was made. Bulk creates are atomic, and NetBox 4.7's per-object errors are mapped back, by index, to the objects that caused them, but only if each index names exactly one object sent; if not, the error says they were left out.
  - **Changelog messages.** The client checks each message before sending: not empty, at most the 200 characters NetBox stores, and without control characters, line breaks or bidirectional controls, which PostgreSQL refuses, have no place in one line, or would disguise a path. Applying builds them ([Linking, planning and applying](#linking-planning-and-applying-m2)).
- **Branches (M2).** Where the netbox-branching plugin (1.2.x for NetBox 4.7) is installed and branches are turned on: listing branches, reading one by its ID, and reading and writing in one with the `X-NetBox-Branch` header; where branch management is on, creating one, which `netbox branches create` waits for until it is ready. TrueUp never merges or deletes a branch ([ADR 0033](adr/0033-runs-against-main-or-a-chosen-branch.md)). It reads NetBox's installed plugins from the `/api/status/` answer it reads for NetBox's release when it connects: with branching on, netbox-branching 1.2.x must be there; with it off, it is a warning. A branch is found by its name, which `--branch` takes, through netbox-branching's list, and a client bound to it (`InBranch`) sends the branch's schema ID in the header on every request but the reads of branches themselves, which netbox-branching refuses for a branch that isn't ready. Binding first checks that the header reaches NetBox, with a request naming a branch that can't exist, which netbox-branching must refuse, since a proxy that dropped the header would have every read come from main. netbox-branching refuses a request in a branch that has gone or isn't ready with a plain-text 400, before the token is checked; the client reports it as the branch refused, and doesn't retry it ([ADR 0036](adr/0036-read-netbox-through-a-branch-named-on-the-command-line.md)). Writes through a bound client carry the header too. netbox-branching writes a model its `exempt_models` setting names to main, even in a branch, so before its first write a bound client reads netbox-branching's branchable models, and won't write a type the branch doesn't hold, nor one whose nested models it doesn't hold, such as a front port template, whose mappings to rear ports NetBox writes as `dcim.porttemplatemapping`. netbox-branching lists what NetBox recorded of each model when it last ran `manage.py migrate`, while it decides where a write goes from `exempt_models` as it is now, so a model exempted since is still listed until NetBox migrates again ([ADR 0039](adr/0039-write-to-netbox-once.md)). Reading, listing (step 18), writing (step 21) and creating branches (step 24) are done ([ADR 0042](adr/0042-follow-a-runs-branch-and-create-branches.md)).
- **Resilience.** A timeout on every request, a cap on concurrent requests, and a response size limit (`netbox.timeout`, `netbox.max_requests` and `netbox.max_response_size`). Reads are retried (`netbox.retries`) after connection failures, timeouts and 429, 500, 502, 503 and 504 answers, with backoff and jitter, honouring `Retry-After` on 429 and 503 up to a minute. Failures that would only repeat, such as a certificate that doesn't verify, aren't retried. Writes are never retried automatically: a failed or uncertain write ends its operation, and the executor decides what happens next.
- **TLS.** The system trust store, plus an optional CA bundle for private CAs (`netbox.ca_bundle`). Verification can't be turned off. Redirects are never followed, so the token goes only to `netbox.url`. Proxies come from `HTTPS_PROXY` and `NO_PROXY`, for `https` only, since a proxy would see a plain `http` request's token.

The client speaks JSON, and the object model owns the types: writes take and give raw JSON, which the specs encode and decode. Tests seed NetBox through `internal/netboxtest`, never through the client under test.

## Storage

TrueUp keeps its state in SQLite on a single node, or in PostgreSQL for high availability ([ADR 0011](adr/0011-store-state-with-sqlc-and-goose.md)). Queries are plain SQL compiled by sqlc, with one query set per engine behind a shared Go interface. Migrations are goose files embedded in the binary, applied at startup under a lock or by the `migrate` command. One test suite runs against both engines.

- **One interface, an engine per package.** The rest of TrueUp uses `store.Store` (`internal/store`). Each engine is a package below it with its own migrations, queries and sqlc output: `internal/store/sqlite` and `internal/store/postgres`. `internal/store/engine` alone knows the engines, and chooses one from `database.url`. `internal/store/storetest` holds the tests every engine must pass.
- **Migrations** go forward only, and run when a command that uses the database opens it, or by `migrate`. Each process holds a shared lock while it has the database open, and a migration needs the exclusive one, so the schema never changes under a running process; while a migration waits for it, processes that start wait for the migration: on SQLite, operating system locks on a file beside the database, and on PostgreSQL advisory locks. A release refuses a schema newer than it knows, and a database that holds another application's tables where TrueUp's belong ([ADR 0021](adr/0021-forward-only-migrations-when-opening.md)).
- **SQLite** is one file, `<data_dir>/netbox-trueup-ai.db` unless `database.url` names another, created readable by its owner only. On Windows it takes its directory's permissions for now. Connections run in WAL mode with foreign keys enforced, a 30-second busy timeout and every commit synced, and write transactions take the write lock as they begin. Times are UTC text to the microsecond, so that they sort as text and match PostgreSQL's precision.
- **PostgreSQL** keeps TrueUp's tables in a schema of their own, `netbox_trueup_ai`, marked as TrueUp's by its comment, and every connection's `search_path` names it alone. The schema and everything in it must belong to TrueUp's role, with no other role able to create objects in it, or TrueUp refuses it. The locks are advisory locks: each store holds the shared lock on a connection of its own, and each of its pooled connections holds a third lock, which a migration also takes, so that a store whose own connection drops still holds migrations off; goose holds a fourth on the connection it migrates through, and stores take it shared to read the schema's version, so that a migration whose process loses its other locks is never applied twice, nor read from before it. Poolers must pool by session. Connections are as libpq's parameters in `database.url` say, TLS included ([ADR 0022](adr/0022-postgresql-schema-and-advisory-locks.md)). Times are `timestamptz`, sorted columns use the `"C"` collation, so that they sort by bytes as in SQLite, and file lists are written with `COPY`.
- **Writes** that belong together share a transaction: recording a fetch replaces the source's snapshot and its file list together, or not at all; recording a load replaces the source's definitions and problems together, only if the source's snapshot is still the version read; and recording a run's comparisons of a source replaces them together, only if the source's snapshot is still the version compared, and its latest load the one whose definitions were compared. Fetches and loads of one source take turns, under a lock on its cache held until each is recorded, so the database and the cache agree on its latest version and its definitions. That lock is in the data directory, so fetches on different hosts that share PostgreSQL don't take turns until high availability (M6). Times record when things happened, but never decide their order.
- **Definitions** are kept so that a page never reads a source's files ([ADR 0029](adr/0029-keep-a-lookup-table-of-definitions.md)). A load writes each definition as `list --output json` prints it, after checking that it reads back exactly, with what it is searched and shown by: its manufacturer, model, slug and part number. A definition keeps its internal ID for as long as its source defines the same object in the same file, and IDs are never reused. An object's definitions in every source are found by an index on their type and identity. Each definition also keeps its unique values, the definition cut down to what matching it with NetBox reads, so that a comparison finds what NetBox has without reading every definition whole ([ADR 0030](adr/0030-compare-what-netbox-has-by-default.md)). A search looks in the manufacturer, model and part number, which TrueUp lowers itself, so that both engines match alike, with `instr` or `strpos` rather than `LIKE`. With the library loaded, a search takes 6 ms on SQLite, 60 ms across ten copies of it, and an object's definitions a fraction of a millisecond. Each load records the format and version that read it (`format.Reader`), with TrueUp's release, and a digest of the source's settings that chose the files read; a new release, a format whose version is raised, or other settings load the source again.

```mermaid
erDiagram
    SOURCE ||--o| SNAPSHOT : "latest content"
    SNAPSHOT ||--o| LOAD : "read by"
    LOAD ||--o{ DEFINITION : "holds"
    DEFINITION ||--o| COMPARISON : "compared in"
    DEFINITION |o--o{ LINK : "followed, by its file, by"
    LINK ||--o{ OVERRIDE : "adjusted by"
    SOURCE |o--o{ OVERRIDE : "supplies fields to"
    RUN ||--o{ PLAN : "holds"
    PLAN ||--o{ OPERATION : "contains"
    PLAN ||--|{ PLAN_SOURCE : "read"
    PLAN ||--o{ PLAN_FILE : "used"
    LINK |o--o{ OPERATION : "acted for by"
```

| Data | Purpose | Milestone |
| --- | --- | --- |
| Sources and snapshots | Each source's latest fetch: time and outcome, and its latest snapshot's version and file list, with the entries it skipped | M1 (exists) |
| Definitions | Each source's definitions as its format read them from the latest version loaded, with their internal IDs, their unique values, and what they are searched and shown by, the problems with its files, and its loads: what the latest read and why it failed, and what the latest that succeeded read | M1 (exists) |
| Comparisons | The latest comparison of each definition with NetBox, alone, by its ID, by its link's NetBox ID where a link claims its object, with the outcomes linked and missing too ([ADR 0038](adr/0038-compare-linked-objects-by-id.md)), in main or in each branch compared, by the branch's schema ID, with its name and ID: when, against which source version and NetBox, and the result, as `compare --output json` prints an object of that definition alone. An object across sources is built by merging its definitions' comparisons ([ADR 0032](adr/0032-compare-definitions-across-sources-as-objects.md)). A run of what NetBox has, or of everything, replaces all of a source's in its own target; a selection only those it compared; a load removes those of the definitions it removes, in every target ([ADR 0036](adr/0036-read-netbox-through-a-branch-named-on-the-command-line.md)) | M1, branches M2 (exists) |
| Links and requests | Provenance: for each managed NetBox object, by its NetBox's URL, type and ID, what it follows, its primary definition's file (source and path, or a derived definition's identity) or NetBox, and when it was linked; and the requests, links without a NetBox object, for definitions a person asked to import that NetBox doesn't have yet, which become links in place. No foreign key ties a link to a source or definition, so links outlive both, as orphaned ([ADR 0037](adr/0037-link-each-netbox-object-once-for-every-target.md)). Who linked each is in the audit log. A link to an object that only a branch holds, made by applying a plan there, names the branch ([ADR 0041](adr/0041-apply-plans-once-and-recover-by-reading-netbox.md)), until following the branch's merge, archiving or deletion makes it serve every target, if main holds its object, or gives it back ([ADR 0042](adr/0042-follow-a-runs-branch-and-create-branches.md)). When an object was last synced, and from which commit, comes from the operations of the plans applied to each target | M2 |
| Runs, plans and operations | Sync history: each run, its NetBox and target (main, or a branch by schema ID, with its ID and name), its state and times, one open per target; each plan, its state, change reference, NetBox version and TrueUp release, scope, counts and report of what it did for each object, the sources and loads it read, the digest of each file it used, and its operations in order, each with its body, its changes before and after, its ETag or the earlier operation that gives it, and the link it acts for or adds. A plan being applied, or applied whole or in part, records when its apply started and ended, why it stopped and at which operation, and keeps its operations and files as the sync history, each operation with its result, the ID it made, NetBox's request ID, its error and its times. A plan superseded, closed or abandoned before it was applied keeps its row but loses its operations and files ([ADR 0040](adr/0040-plan-in-runs-against-main-or-a-branch.md), [ADR 0041](adr/0041-apply-plans-once-and-recover-by-reading-netbox.md)). Who started and ended each run, built each plan, and approved and applied it, and each write, are in the audit log | M2 |
| Branches | Each branch of a NetBox that TrueUp has run in or created, by its schema ID, with its NetBox ID and name as last read, its state (open, merged, archived or deleted), when TrueUp created it, if it did, when and by whom NetBox says it was merged, when TrueUp saw its merge reverted, and when it recorded it archived or deleted. Runs refer to their branch's row; following updates it ([ADR 0042](adr/0042-follow-a-runs-branch-and-create-branches.md)) | M2 |
| Audit events | Every action that changes what TrueUp manages, what NetBox holds or what sources it reads: who, what, when, through what, about what, with the run, plan and change reference it belongs to, and the result, recorded in the change's own transaction. Append-only: triggers refuse to change or delete one ([ADR 0034](adr/0034-audit-what-changes-what-trueup-manages.md)) | M2 (sources', links' and runs' changes exist), with UI actions from M3 |
| Users and sessions | Local accounts, OpenID Connect, SAML and trusted-proxy identities, users and groups provisioned through SCIM, sessions shared across replicas, and each user's theme preference | M3 |
| Permissions and approval policies | Built-in and custom roles, role grants on scopes, group-to-role mappings, approval policies, and each approval or rejection | M3 (roles, scope everything), M4 (scoped permissions, policies) |
| Runtime settings and secrets | Settings edited in the UI, including secrets encrypted at rest with a master key from the environment or a file | M3 |
| SCIM providers | Each provider's name, hashed bearer token and disabled flag | M3 |
| Overrides and injection rules | Per-field choices for each object (another source, NetBox, or an edited value), and rules that set fields across many objects | M5 |
| Jobs and leases | Background jobs for fetch/load/compare/plan/apply, and later scheduled work and leader election | M3 (in-process), M6 (River, leases) |
| Event outbox, webhook endpoints and deliveries | Events waiting to be sent, where they go, and each delivery attempt | M7 |

Not stored: source files, which are read from each node's cache of the latest snapshot when it is loaded, and NetBox state, which is read live. Plans keep the before and after values of the fields they change, for history.

Inside NetBox, the only mark TrueUp leaves is a changelog message on each write ([ADR 0007](adr/0007-provenance-and-changelog-messages.md)). TrueUp's database is the record of where each object came from.

To begin with, each deployment talks to one NetBox instance. Links and locks are keyed by NetBox instance so that more can be added later.

## Configuration

Settings come in two kinds ([ADR 0012](adr/0012-layered-configuration.md)):

- **Declared settings** come from command-line flags, then environment variables with the `TRUEUP_` prefix, then a YAML config file, then defaults. `database.url` becomes `TRUEUP_DATABASE_URL`. Secrets can be read from files, which suits Docker and Kubernetes secrets. Process settings, such as the listen address, database, data directory and logging, can only be declared, and changing them needs a restart.
- **Runtime settings**, such as sources, the NetBox connection, authentication settings, schedules and sync policies, can also be edited in the UI or CLI and are stored in the database. If a runtime setting is declared, the declared value wins and the UI shows it as read-only, so a config file kept in Git stays authoritative. The full order is therefore flags, environment, file, database, defaults; the environment overrides the database.

Keys are snake_case, and each secret setting has a companion ending in `_file` that names a file to read the secret from. In the file below, `netbox.token_file` is that companion; in the environment it is `TRUEUP_NETBOX_TOKEN_FILE`. A deployment can declare everything, or edit runtime settings in the UI. For example:

```yaml
netbox:
  url: https://netbox.example.com
  token_file: /run/secrets/netbox-token
sources:
  - name: devicetype-library
    kind: git
    url: https://github.com/netbox-community/devicetype-library.git
    ref: master
    format: devicetype-library
    include: ["device-types/Juniper/**"]
```

Secrets are never logged or displayed, and `config show` redacts them. Secrets can come from declarations or from the database; those in the database are encrypted at rest with AES-GCM using a master key from `TRUEUP_SECRET_KEY` or `secret_key_file`, are write-only in the UI, and are overridden by the environment or a file (ADR 0048, to be written). Secrets never come from command-line flags ([ADR 0018](adr/0018-cli-conventions.md)).

The loader (`internal/config`) reads each layer into its own koanf instance and resolves every setting to the highest layer that sets it, so it knows where each value came from. A database layer slots in between the file and the defaults. The config file is the one `--config` or `TRUEUP_CONFIG` names, or else `/etc/netbox-trueup-ai/config.yaml` if it exists; the working directory is never searched. Unknown keys and unknown `TRUEUP_` variables are errors. [configuration.md](configuration.md) lists every setting.

The web UI's settings are `web.listen`, `web.base_url`, `web.read_timeout`, `web.write_timeout`, `web.idle_timeout`, `web.max_request_size`, `web.theme`, `web.tls.enabled`, `web.tls.cert_file`, `web.tls.key_file`, `web.tls.client_ca_file`, `web.tls.min_version` and `web.trusted_proxies`. The listen address, timeouts, request size and `web.tls.*` are process settings, declared only; `web.base_url`, `web.theme` and `web.trusted_proxies` become runtime settings in step 36. `web.base_url` is used for redirects, HSTS, Secure cookies and, later, OIDC and SAML callbacks, and is required when OIDC or SAML is configured. `web.tls.*` configures direct HTTPS and mTLS; `web.trusted_proxies` lists the reverse proxies whose forwarded headers are trusted ([ADR 0050](adr/0050-https-mtls-and-trusted-proxies.md)).

The authentication settings are `auth.local.enabled`, `auth.session.idle_timeout`, `auth.session.absolute_timeout`, `auth.session.cookie_name` and `auth.password.min_length` ([ADR 0047](adr/0047-sessions-and-openid-connect-library.md)). `auth.local.enabled` and the two session timeouts become runtime settings in step 36; the cookie name and the password minimum are process settings, declared only. The idle timeout must not exceed the absolute one.

## Linking, planning and applying (M2)

**Importing and linking.** A link records that a NetBox object (object type and ID, in one NetBox, by its URL) is managed, and what it follows: its primary definition, or NetBox. Links are created only when a person imports an object ([ADR 0006](adr/0006-manage-only-linked-objects.md)). Importing from a source makes that source's definition primary. A person can later switch the primary to another source's definition, or to NetBox, which leaves the object as it is apart from its overrides ([ADR 0013](adr/0013-compose-objects-across-sources.md)), with `follow` ([ADR 0037](adr/0037-link-each-netbox-object-once-for-every-target.md)).

- A link names its primary definition's file: its source, type and path, or for a definition the format derives, such as devicetype-library's manufacturers, its identity. It follows the file whatever the file defines, so a model renamed upstream is a rename the next plan makes. A link whose file has gone, or whose source has been removed, is orphaned, and stays until a person unlinks it.
- One link serves main and every branch: an object keeps its ID in all of them, since netbox-branching shares main's ID sequences and merges each create with its ID. So `import` compares with main, also while `netbox.protect_main` is on, since it changes what TrueUp manages rather than what NetBox holds. The only links a branch holds alone are those a run makes there to objects main hasn't got, which name the branch: every other target sees such a link as the request it was, and plans leave it out, with the objects that need it. Abandoning the branch's run gives back each its own applies made, as the request again, or removed if nothing requested it; finishing the run leaves them ([ADR 0041](adr/0041-apply-plans-once-and-recover-by-reading-netbox.md)).
- **Following branches.** With `netbox.branching` on, every command that connects to NetBox and acts on TrueUp's records (`compare`, `import`, `follow`, `plan`, `apply` after recovery, `netbox branches` and `netbox branches create`) first follows the branches TrueUp records as open or merged. For a branch NetBox says is merged or archived, or that has gone, main is read by the IDs of the links only that branch holds: each whose object main holds serves every target from then on, since main has that type's ID only if a merge brought it, and each whose object it hasn't got is given back, as abandoning gives it back. The branch's open run is finished if it was merged, as far as NetBox or main shows, and abandoned otherwise, and its comparisons are removed. A merge reverted is recorded, and moves no links: main's comparisons report the objects the revert removed as missing until the branch is merged again. A branch reverting is left until the revert ends. Following is refused while a plan of the NetBox is applying or interrupted, and anything that can't be followed is a warning, with the command going on: following late is harmless, since every other target sees a branch's links as requests until then ([ADR 0042](adr/0042-follow-a-runs-branch-and-create-branches.md)).
- `import` compares again, live, and decides each object from the links as they are when it records them, checking that every source compared still has the load it read:
  - a candidate is linked to the matching NetBox object, and the next plan updates that object;
  - an absent object is requested: a request is a link without its NetBox object, which the next plan creates, and which becomes a link in place once the create succeeds. If a matching object has appeared by the time a plan is built, the plan links to it when it is applied, instead of creating a duplicate, and `import` run again links it at once;
  - a conflict, or an object several sources define, is refused: a person resolves the clash in NetBox first, or names the source to import from;
  - an object already linked or requested is left as it is.

People import in bulk by selection, as `compare` chooses: a manufacturer and its device types, or device types by model, everything NetBox has (`--existing`), or every definition. This is how users choose what syncs. `unlink` stops management and leaves the NetBox object as it is, or withdraws a request, and `links` lists what is linked.

Once linked, the object is addressed by its NetBox ID: the planner puts the ID into the desired object. A model or slug renamed upstream therefore updates the same NetBox object instead of creating a new one.

`compare` compares each linked object with its NetBox object by ID, by the same rule for which link claims which object, so that it shows what a plan would do: a rename upstream as a difference, and linked objects whose primary has gone as orphaned, or whose NetBox object has gone as missing ([ADR 0038](adr/0038-compare-linked-objects-by-id.md)).

Prerequisites, such as the manufacturer a device type refers to, are looked up by natural key. An existing one is referred to, and left alone unless it was imported itself. A missing one is created in the same plan, so the reviewer sees it: from its request, if it has one, or else from the definition of the needing object's own source, or of the only source that defines it, and linked to that definition when the plan is applied, like any other import. If no source defines it, several do and the needing object's source isn't one of them, a link to it names an object NetBox no longer has, or it is a conflict, the plan reports the objects that need it as blocked ([ADR 0040](adr/0040-plan-in-runs-against-main-or-a-branch.md)).

**Planning.** `plan` compares the objects the links and requests claim, in the run's target, as `compare` does, and the planner (`sync.Plan`, with no I/O) builds a plan from them, their links and the ETags NetBox's listings gave ([ADR 0010](adr/0010-write-through-reviewed-plans.md), [ADR 0040](adr/0040-plan-in-runs-against-main-or-a-branch.md)):

- A plan goes in its target's open run, which `plan` starts if the target has none. A target, a NetBox's main or one of its branches, has one open run at a time, and a run one plan ready to apply: each new plan supersedes it. `run finish` and `run abandon` end a run, and its unapplied plan with it.
- Its operations are `create`, `update`, and `link`, for a request whose object NetBox has now, linked when the plan is applied. They run in dependency order, worked out from the references the specs declare: manufacturers, then device types, each object's own create or update before its templates, and each template after the templates it refers to. Rear ports come before the front ports mapped to them, power ports before the power outlets that refer to them, and an interface after its parent and bridge interfaces.
- A front port's mappings are written with it, in its `rear_ports`, which replaces the front port's set: the mappings only NetBox has are sent with the definition's, so TrueUp leaves them as they are. NetBox refuses a set that holds a mapping it already has, so a front port with mappings is updated twice: cleared with `{"rear_ports": []}`, then set, with the ETag the first update's answer gives. Its rear ports' updates come between, so that a rear port's positions can shrink while nothing maps to them.
- Creates send the fields the definition sets, and each one it leaves out whose import default differs from the API's, such as `is_full_depth`. Updates `PATCH` only the managed fields that differ. A reference to an object the plan creates is a placeholder, `{"$operation": N}`, which the executor replaces with the ID the create gave. Every value is checked as NetBox would check it first, and an object NetBox would refuse is blocked, with its reasons, as is each object that needs it.
- M2's plans delete nothing. Later, deletes appear only when a person selects an orphaned object or component for removal.
- The plan records its run, and so its target, the version of each source it used, the digest of every file it used, the load that read them, the link each operation acts for, the ETag of every NetBox object it updates, the mappings of every front port it changes, whose ETag can't show a change made from the rear port's side, and the release that built it. It is recorded only if the loads and the NetBox's links are still those it read.
- `plan --change` records a change reference with the plan, and each plan has only its own. A plan superseded, closed or abandoned can't be applied, so its operations are deleted, and its row keeps what it did for each object.

Plans are stored, and nothing reaches NetBox until the plan is approved. With approval policies off, the default, the person who applies a plan is its approver; for a branch, the person who merges it in NetBox confirms it again. With policies on, the plan needs the approvals its policy asks for ([Change management](#change-management)).

**Applying.** `apply PLAN` runs an approved plan, named by its number, which must be its run's ready plan, so that the plan written is the plan reviewed. The executor is `internal/apply` ([ADR 0041](adr/0041-apply-plans-once-and-recover-by-reading-netbox.md)):

- Only one plan applies at a time to each NetBox instance, whatever its target, since links and requests serve every target. The lock dies with its process: a session advisory lock on PostgreSQL, or an exclusive file lock beside the SQLite database. A second `apply` doesn't wait: it says which plan is being applied, by whom, from which host and since when. While a plan applies, nothing changes the NetBox's links, or its run's plans.
- Before writing, the plan must still be current: the release that built it, NetBox's version, the branch, ready, the sources' loads, the digest of every file it used, and the links its operations act for. If any differs, nothing is written, the plan stays ready, and a new plan must be built and approved. TrueUp never writes an older version of a definition. Changes to files the plan didn't use, which are common in a busy repository like devicetype-library, don't make it stale.
- Operations run strictly in order, each placeholder replaced with the ID its create gave. Consecutive creates of one template type in one device type go in one bulk create of at most 100 objects, which NetBox makes whole or not at all; everything else is written one object at a time.
- Updates send `If-Match` with the recorded ETag. If NetBox answers 412, the object changed after planning: the executor stops and marks the plan stale, and a new plan is built from fresh data. A front port's mappings, whose change from the rear port's side its ETag can't show, are read before they are cleared, and a `link` operation's object before it is linked.
- Every write carries the same `changelog_message`, `TrueUp plan 42 by alice`: the plan and the person who approved it, replacing [ADR 0007](adr/0007-provenance-and-changelog-messages.md)'s longer message. NetBox records TrueUp's service account as the user for every write, so the message is how NetBox's own history shows the person behind a change, and the plan's number leads to its record in TrueUp: its sources, their commits, each operation's file and its change reference. NetBox stores at most 200 characters (`ObjectChange.message` in `core/models/change_logging.py`), and its API doesn't check the length (`ChangeLogMessageSerializer` in `netbox/api/serializers/features.py`), so TrueUp cuts a long approver's name to fit.
- Each write is recorded as started, with its audit events, before it is sent, and its result after. A write that fails, or whose outcome is unknown, such as a `POST` that timed out, is never retried: the client says whether it wasn't sent, NetBox refused it, or its outcome is uncertain ([ADR 0039](adr/0039-write-to-netbox-once.md)). The executor stops, and settles an uncertain write by reading NetBox ten seconds later, a create by its natural keys and an update by its ETag and fields, as made, not made, or still uncertain. A person then plans again. Comparison is idempotent, so finished work shows up as in sync, a create that did go through shows up as a matching object, which the new plan links, and a prerequisite is found by its natural key.
- An apply killed during a write leaves its plan applying. Recovery, which `apply` runs first and `apply --recover` alone, settles each write left started by reading NetBox in the plan's target, or main once its branch is merged, archived or deleted, and marks the plan failed, as interrupted. Main holds what a branch wrote only if the branch was merged, which a branch deleted can't confirm: what main holds of it is uncertain.
- Each operation's result, the ID it made and NetBox's request ID are kept as the sync history, which `history` lists by source, manufacturer, model, run, plan, change reference or time, and the audit log records each write.
- A write to main that NetBox refuses as a request, rather than for a field, ends the apply with an error that says main may be protected, which TrueUp can't tell in advance, and names the settings that send runs through branches.

**Permission set.** Specs know each object type's endpoint and the operations a plan can perform. From them TrueUp generates the NetBox permissions its token needs, as a file ready to import: view on everything it reads, add and change on what it writes, and the branching plugin's permissions when branches are used.

## Change management

A single user running TrueUp against their own NetBox wants to build a plan and apply it to main. A large organization with several teams wants every change approved by the right people, tied to a change in its own process, and reviewed in NetBox before it lands, often with main protected so that every change goes through a branch. TrueUp supports both: the controls below are off by default and turned on where they are needed ([ADR 0016](adr/0016-permissions-and-approval-policies.md), [ADR 0033](adr/0033-runs-against-main-or-a-chosen-branch.md)).

```mermaid
flowchart LR
    run["Start a run:<br/>main or a branch"] --> build["Build plan"]
    build --> approve["Approval,<br/>if a policy applies"]
    approve --> target{"Target"}
    target -->|"main"| apply["Apply to main"]
    target -->|"branch"| write["Apply into the branch"]
    write --> merge["A person merges the branch in NetBox,<br/>after a change request where one is required"]
    merge --> record["TrueUp records the merge"]
```

**Change references (M2).** A plan can carry a change reference, given with `plan --change`: the ticket for the change in the organization's own process, by URL or by ticket number, of at most 100 characters, with no control characters, line breaks or bidirectional controls. Each plan has only its own, never an earlier plan's of its run. It is recorded with the plan, in every audit event and outbound event about it, in the changelog message of each write, and in the description of a branch TrueUp creates for the plan's run. An approval policy can require one, and can require it to match a pattern, such as a URL on the organization's ticketing system or `CHG` followed by digits.

**Approval policies (M4).** Off by default. When an administrator turns them on:

- A policy applies to a scope: everything, a source, an object type, or a selection such as a manufacturer. It says how many approvals a plan needs, from which groups, and whether a change reference is required.
- A plan that touches objects in several scopes must satisfy each scope's policy.
- The person who built a plan can't approve it.
- An approval is bound to the plan's exact content. A plan that is rebuilt, for example because it went stale, needs fresh approvals.
- Approvals, rejections and their comments are recorded in the audit log.
- Applying waits until the policy is satisfied, to main or into a branch. Merging a branch is NetBox's to decide.

**NetBox branches (M2).** Where the netbox-branching plugin is installed, runs can go through branches instead of main ([ADR 0033](adr/0033-runs-against-main-or-a-chosen-branch.md)):

- Three settings for the NetBox connection decide it. `netbox.branching`, off by default, sends every run to main, and nothing asks about branches. With it on, `netbox.protect_main`, on by default, keeps every run in a branch, and main isn't offered; with that off, a run may target main or a branch. `netbox.manage_branches`, off by default, is branch management: with it on, TrueUp creates branches, with `netbox branches create`, for runs to plan in. Branching and branch management are two features: with branching on and branch management off, a moderator creates branches, and workers choose them. NetBox enforces the split, since only a token whose user has `add_branch` can create one. TrueUp never deletes a branch: people do, in NetBox ([ADR 0042](adr/0042-follow-a-runs-branch-and-create-branches.md)).
- TrueUp reads NetBox's installed plugins when it connects. Branching turned on without netbox-branching is an error, and netbox-branching installed with branching off a warning that branching is available but not turned on.
- Comparing only reads, so `compare` reads main whatever `netbox.protect_main` says, and through a branch with `--branch`, by the branch's name; comparisons in main and in each branch are recorded apart ([ADR 0036](adr/0036-read-netbox-through-a-branch-named-on-the-command-line.md)).
- A run picks its branch first, from NetBox's list of ready branches, and compares, plans and writes in it, with the same `If-Match` checks as on main: a branch is a copy of main, so an object changed since planning still fails its check and the plan goes stale.
- Reviewers see the change in NetBox itself, in the branch's diff, as well as in TrueUp.
- TrueUp never merges. A person merges the branch in NetBox, and so confirms what reaches main; if NetBox finds conflicts with changes made in main since, the person resolves them there. TrueUp follows the branch's status and records the merge, and the objects it created in the branch stay managed in main, with the same IDs. An archived branch was merged, since NetBox archives only merged branches; a branch deleted without being merged abandons its run, and gives back the links to objects only it held ([ADR 0042](adr/0042-follow-a-runs-branch-and-create-branches.md)).
- TrueUp doesn't integrate with NetBox Changes, NetBox Labs' change request plugin, which open-source NetBox doesn't have: its change requests work on TrueUp's branches as on any other, as a diff against main, and the merge waits for their approval in NetBox. Whether that plugin protects main isn't visible through the API, so TrueUp doesn't guess: a write to main that NetBox refuses ends the apply with an error that says main may be protected, and names the settings. The permission set `permissions export` writes never includes the plugin's bypass right ([ADR 0043](adr/0043-export-the-permissions-trueups-token-needs.md)); an operator who gives TrueUp a superuser token and turns `netbox.protect_main` off chooses to write to main anyway.

## Identity, access and audit

Every action is attributed to someone, and recorded ([ADR 0014](adr/0014-audit-every-action.md)).

| Actor | How it is identified | From |
| --- | --- | --- |
| A person at the CLI | The operating system user running it | M2 |
| A person in the web UI | A local account, OpenID Connect, SAML, or a trusted proxy's identity headers, with the authentication method recorded | M3 |
| The scheduler | A named system actor, plus the schedule that triggered it | M6 |
| A webhook | A named system actor for each webhook endpoint, plus the delivery that triggered it | M7 |

Sign-in and provisioning ([ADR 0015](adr/0015-sign-in-and-provisioning.md)):

- **OpenID Connect (M3)** uses the authorization code flow with PKCE (S256), `state` and `nonce`. Discovery runs on the first sign-in attempt and is cached; a failure isn't cached. The state, nonce and PKCE verifier travel in a short-lived HMAC-signed cookie, so no server-side state table is needed. TrueUp checks the ID token's signature via the provider's JWKS, issuer, audience, expiry and nonce. The first successful sign-in provisions an account with no roles, deriving its username from `preferred_username`, the email's local part or the subject, suffixed on collision; a local account of the same name is never taken over. Group names from the configured claim become groups with source `oidc`, created on sight, and their role mappings grant actions; a name removed from the claim stops granting on the next sign-in. A disabled account stays refused.
- **SAML (M3)** uses SP-initiated sign-in. TrueUp requires signed assertions and checks their audience, recipient, validity window and issuer, and remembers assertion IDs to reject replays. XML signature handling is easy to get wrong, so it relies on a maintained, well-reviewed library, chosen with its own ADR.
- **SCIM (M3).** An identity provider can provision and deprovision users and groups through TrueUp's SCIM 2.0 endpoints, authenticated with a bearer token for that provider. Deprovisioning a user ends their sessions straight away.
- **Proxy authentication (M3)** is off by default and enabled only when configured. Identity headers are trusted only from configured trusted proxies, authenticated by an mTLS client certificate or a trusted CIDR, with configurable header names; untrusted headers are ignored. Users are provisioned just in time, groups map to roles, and sign-ins are audited. This amends [ADR 0015](adr/0015-sign-in-and-provisioning.md) ([ADR 0046](adr/0046-sign-in-methods-and-proxy-authentication.md)).
- **Local accounts** use argon2id password hashes. They suit small installations, and keep an administrator able to sign in when the identity provider is down. `auth.local.enabled` defaults to true; when it is false, local sign-in is disabled and local users can be deleted. `serve` refuses to start if no authentication method is enabled, and deleting the last enabled administrator is refused unless another authentication method is enabled. In milestone 3 the CLI provisions them (`user create --admin`, `passwd`, `list`, `disable`, `delete`), and `user create` and `user passwd` refuse while local sign-in is off. `user list` shows each account's kind (`local` or `oidc`), and `user passwd` refuses an OIDC account.
- **Sessions** live in TrueUp's own database: the cookie carries a random token and the store keeps only its hash, so a database read can't be replayed as a cookie. Signing in rotates the token; sessions expire when idle and absolutely, and are revoked on sign-out, disable, delete and password change, in the transaction that makes the change ([ADR 0047](adr/0047-sessions-and-openid-connect-library.md)).
- **No proxy authentication by default.** TrueUp never takes a user's identity from request headers unless proxy authentication is enabled and the request comes from a configured trusted proxy.
- **The CLI** acts as the operating system user that runs it, on a host that already holds the configuration and secrets: the user of the process's real user ID, named from the system's user database, never from `$USER`, with the host's name, and the user who ran sudo where a command runs through it ([ADR 0034](adr/0034-audit-what-changes-what-trueup-manages.md)). That is only as strong as the host's own accounts, so in a team deployment people should act through the UI.

**Permissions** ([ADR 0016](adr/0016-permissions-and-approval-policies.md)). A permission grants a role to a user or group on a scope:

- **Roles** bundle actions: view; import and choose primaries; override and edit; build plans; approve plans; apply plans; create branches, apart from using them ([ADR 0042](adr/0042-follow-a-runs-branch-and-create-branches.md)); administer sources, settings, policies, users and webhooks. Built-in roles cover the usual cases: Viewer, Operator, Approver and Administrator. Custom roles can hold any subset of actions ([ADR 0049](adr/0049-custom-roles-and-permissions.md)).
- **Scopes** are everything (M3), or a source, an object type, or a selection such as a manufacturer (M4), so different teams can own different parts of the data.
- **Groups** come from the identity provider: OpenID Connect group claims, SAML attributes, groups provisioned through SCIM, or proxy headers. Each is mapped to built-in or custom roles explicitly; nothing is granted by default.

In milestone 3 the actions are view, import, edit, plan, approve, apply, branch and administer, and every role is scoped to everything. Roles live in the store: the migration seeds the built-ins, immutable, and custom roles are names and action subsets administrators manage on the web UI's Users, Roles and Groups pages or at the command line (`role` commands and `user grant`/`user revoke`), each change audited in its own transaction ([ADR 0049](adr/0049-custom-roles-and-permissions.md)). Applying a plan is approving it in M3, so `approve` waits for milestone 4's approval policies. A user's effective actions are the union of the actions of all their role grants and their groups' mappings, in matrix order; an unknown role grants nothing, nothing is granted by default, and the store resolves the union when it loads the session, so a change shows up on the next request without revoking anything. Groups are addressed by source and name, so a local group and an OIDC group of the same name are separate namespaces. The last enabled account holding the `admin` action, through any role or group mapping, can't be disabled, deleted or stripped of it — by a revoke, a role update or a group change — while local sign-in is on. The web UI's route table names each route's action and denies anything unlisted; the navigation hides what the user can't do, and a request for more gets a 403 in the shell ([`internal/policy`](../internal/policy/policy.go)).

**Audit log.** Every action that changes what TrueUp manages, what NetBox holds, or what sources TrueUp reads records an audit event, in the same transaction as the change ([ADR 0034](adr/0034-audit-what-changes-what-trueup-manages.md)):

- who: the actor, how they were identified, and for the web UI the authentication method;
- what: the action, the objects, run and plan involved, the plan's change reference, and before and after values where they matter;
- when, and through what: UI, CLI, schedule or webhook, with the client address for UI requests and webhooks;
- the result: success, or the error.

This covers sign-ins and failed sign-ins; changes to users, roles and settings; sources added, reconfigured, moved to a new version and removed; imports, primary and override choices; runs, plans and approvals; every write to NetBox, the branches TrueUp creates among them; and what following finds became of TrueUp's branches in NetBox: merged, reverted or deleted, with the links that serve every target from then on or are given back, and the runs it ends, and branches recorded deleted that a plan finds in NetBox again. Fetches that change nothing, loads, comparisons and lists refresh TrueUp's copies of sources and NetBox, and aren't audited. Audit events are append-only: TrueUp never changes or deletes them, and triggers on both engines refuse to, apart from pruning after a configured retention period, which comes with schedules or sinks, and is itself audited. `audit` lists the latest events, filtered by time, person, action, source, run, plan or change reference, so that a ticket's whole trail is one filter away; the UI shows the audit log filtered by person, object or time, and each object's page shows its own.

**In NetBox.** NetBox records every write as made by TrueUp's service account, so each write's changelog message names the plan and the person who approved it ([ADR 0007](adr/0007-provenance-and-changelog-messages.md)).

**Writes to NetBox** can't share a database transaction with TrueUp's own records. So before each write the executor records an audit event for it as started, with the person applying the plan, and completes the event with the result afterwards. After a crash, recovery re-reads NetBox and completes any event left started, so no write goes unrecorded.

**Streaming it out (M7).** Each audit event is also written to an outbox, in the same database transaction as the TrueUp change it describes, or as its completion for a write to NetBox. From there it is delivered to the configured sinks, such as a structured log stream, an OpenTelemetry collector, or a webhook that feeds a SIEM. A sink that is down delays delivery but loses nothing. Copies kept outside TrueUp also make the record hard to tamper with, since anyone with direct database access could change TrueUp's own copy.

## Web UI (M3)

The web UI is server-rendered HTML, built with templ and htmx and served by `net/http` (tooling.md §3.5). CodeMirror 6 provides YAML editing and side-by-side diffs. There is no single-page app. The layout is Style A with a dark left side navigation, and light, dark and NetBox themes are built in; custom theming is later ([ADR 0045](adr/0045-web-ui-side-navigation-and-themes.md)).

`netbox-trueup-ai serve` runs the server (`internal/web`). It serves sign-in and sign-out, the home page, `/healthz`, the theme switcher at `/theme` and the embedded JavaScript and CSS. The middleware chain is request ID, client address and scheme resolution, structured logging, security headers, recovery, `net/http`'s cross-origin protection, a request body limit and sessions, and every route is guarded from a table that names its required action and denies by default; unauthenticated GETs are sent to `/signin` with a safe `next` to come back to, and an unsigned-in or unauthorized visit gets the 403 page in the shell. Sign-in is rate limited per address and per address-and-username, and answers the same whatever was wrong with the attempt. When OpenID Connect is configured, the sign-in page offers its link beside the local form, and `/auth/oidc/start` and `/auth/oidc/callback` run the flow, rate limited per address, with a generic failure message and the detail logged and audited. The Content Security Policy allows no inline scripts or styles; htmx runs with `allowEval` and `allowScriptTags` off. The three themes are CSS custom properties selected by `data-theme` on `<html>`, from the signed-in user's preference, the `trueup_theme` cookie or `web.theme`. Accounts holding the `admin` action also get the administration pages — users, roles and groups — which manage local and OIDC accounts, custom roles and group mappings through the same store methods and audit events as the CLI ([ADR 0049](adr/0049-custom-roles-and-permissions.md)). The rate limiter is in-process and single-node in M3; M6 moves it to shared state. On SIGINT or SIGTERM, `serve` drains HTTP for up to 15 seconds, stops the job worker (step 37), closes the store and logs each step. Data pages arrive in later steps.

`serve` listens with plain HTTP on loopback for an upstream reverse proxy by default, or with HTTPS directly when `web.tls.enabled` is on, with TLS 1.2 or later and optional mTLS (`web.tls.client_ca_file`). `X-Forwarded-For` and `X-Forwarded-Proto` are trusted only from `web.trusted_proxies`; the client address is resolved from the rightmost untrusted address, and `X-Forwarded-Host` is never trusted. HSTS, Secure cookies and the Content Security Policy's `upgrade-insecure-requests` follow `web.base_url` and the resolved scheme ([ADR 0050](adr/0050-https-mtls-and-trusted-proxies.md)).

Each page renders in under a second on a local deployment, however many sources there are: pages read the database, never a source's files, and read NetBox only for the objects they show ([ADR 0029](adr/0029-keep-a-lookup-table-of-definitions.md)); an object's page matches its definitions with NetBox by their unique values, and reads only that object's whole ([ADR 0030](adr/0030-compare-what-netbox-has-by-default.md)). Lists of objects build each from its definitions' recorded comparisons, merged as `compare` merges them; an object whose comparisons were made against different states of NetBox is compared again, or shown as such ([ADR 0032](adr/0032-compare-definitions-across-sources-as-objects.md)). Loading a source and comparing it with NetBox run as jobs, after a fetch, on a schedule or on a webhook; a source still loading says so, from the jobs' leases (M6) once several processes share the work, and a page that waits for NetBox shows what it has first. In M3 the jobs run in an in-process worker with their state in the database; M6 adds River and leases.

Main pages:

- sign-in, with local accounts, OpenID Connect, SAML and trusted-proxy sign-in when configured;
- sources, their latest fetch and load, and a search of every source's definitions by manufacturer, model or part number;
- device types and manufacturers, filtered by outcome and by the sources that define them;
- an object's page, built around the side-by-side comparison: a column for each source that defines the object, one for NetBox, one for the live edit area, and the resulting desired object. Here a person imports the object, chooses which column it follows (a source, or NetBox to leave it as it is) and, from M5, ticks Override on any field to take it from another column ([Overrides](#overrides-and-injected-values-m5)). The page also shows the object's sync history and audit trail. In M3 the Overrides navigation item and panel are present but disabled, with the tooltip "For M5";
- plans: review, approve and apply; runs: pick a target, finish or abandon; history: the writes;
- the audit log, settings, and users and roles.

Settings come from the database or the environment, with the environment overriding the database; declared settings show read-only with their origin. Secrets in the database are encrypted at rest with a master key from the environment or a file, are never displayed, and are write-only in the UI. The settings page edits sources, the NetBox connection and authentication settings, and tests connections.

Wherever a value is a colour, such as a port's or a cable's, the UI shows it as a swatch of that colour beside its hex value, so a person sees the colour as it was entered. The CLI's text and JSON keep the hex value alone.

Security controls:

- sign-in through local accounts, OpenID Connect, SAML or a configured trusted proxy, SCIM provisioning, and built-in or custom roles checked against a deny-by-default route table, as described in [Identity, access and audit](#identity-access-and-audit);
- sessions stored in the database as token hashes, so any replica can serve them and a database read can't be replayed as a cookie, with `Secure`, `HttpOnly` and `SameSite=Lax` cookies, rotation on sign-in, idle and absolute expiry, and revocation on sign-out, disable, delete and password change ([ADR 0047](adr/0047-sessions-and-openid-connect-library.md)); sign-in is rate limited per address and per address-and-username;
- OpenID Connect with PKCE S256, state and nonce in a short-lived HMAC-signed cookie, ID token signature, issuer, audience, expiry and nonce checks, lazy discovery with a bounded HTTP client, no username-based linking to local accounts, and generic failure messages;
- `net/http`'s cross-origin protection against CSRF, and a strict Content Security Policy with no inline scripts;
- templ escapes all output, and source YAML is shown as text, never as HTML;
- the live edit area is browser input: it goes through the same parsing limits and validation as source files, with limits on request size and rate;
- HTTPS directly or behind an upstream reverse proxy, mTLS between the proxy and TrueUp, and forwarded headers trusted only from configured trusted proxies;
- secrets encrypted at rest, never displayed, and write-only in the UI.

The CLI doesn't go through the web server. It runs the same engine in-process, against the same database, NetBox and source caches, and takes the same locks. A remote CLI over an HTTP API can come later if it is needed.

## Overrides and injected values (M5)

An object can be defined by several sources, and none of them may be right about every field. Say a Git source and a file source both define a Dell PowerEdge R710: the file's definition is wrong, but its comment is better. A person makes the Git definition primary, and ticks Override on the comment to take it from the file source. The desired object is composed in layers ([ADR 0013](adr/0013-compose-objects-across-sources.md)):

In milestone 3 the Overrides navigation item and the object page's Overrides panel are present but disabled, with the tooltip "For M5".

```mermaid
flowchart LR
    primary["Primary definition"] --> inj["Injected values<br/>rules"]
    inj --> ovr["Overrides<br/>per field"]
    others["Other sources'<br/>definitions"] -.->|"chosen fields"| ovr
    nb["NetBox"] -.->|"fields left as they are"| ovr
    edit["Live edit"] -.->|"edited fields"| ovr
    ovr --> des["Desired object"]
```

- **The primary** is usually one source's definition. It can also be NetBox, which means "leave it": TrueUp manages none of the object's fields except those with overrides. For example, NetBox as primary with one override taking the comment from a Git source manages only the comment.
- **Overrides** are per-object choices for single fields, addressed by field path: a field, a child (`interfaces[name=eth0]`), a child's field (`interfaces[name=eth0].mgmt_only`), or a whole child collection (`interfaces`). An override takes its value from one of three places:
  - another source's definition of the same object. The override tracks that source, so it always uses that source's latest version. If the source stops defining the object, or is removed, the override goes with it: the field falls back to the primary, and the next plan shows the change for review;
  - NetBox, which means "leave it": TrueUp stops managing that field;
  - a local edit from the live edit area, stored directly in TrueUp's database.
- **Injected values** are rules that select definitions, by source, object type, path pattern or field value, and set fields on all of them. Values can use a fixed set of variables, such as the source name, the path and the source version. There is no general template language. Overrides apply after injected values, so a choice made for one object always beats a rule.
- **Live edit.** The object's page has a YAML editor, in the format of the primary definition, that starts from the desired object. As a person types, the edit is validated like a source file and compared against every other column. Saving stores the fields that differ from the primary definition as local-edit overrides in TrueUp's database. It doesn't change any source; committing an edit back to a writable source is part of export.
- **Upstream changes stay visible.** Each override records the primary definition's value when the override was made. If the primary definition later changes that field, TrueUp flags the override for review instead of silently keeping or dropping it. That is how overrides survive the next sync without hiding upstream changes.

Overrides and injection rules are stored with who changed them and when.

## High availability (M6)

```mermaid
flowchart LR
    lb["Load balancer"] --> cluster
    subgraph cluster["Replicas: all serve the UI"]
        r1["Replica 1<br/>leader"]
        r2["Replica 2"]
        r3["Replica 3"]
    end
    cluster <-->|"shared state"| pg[("PostgreSQL")]
    cluster -->|"fetch on demand"| src[("Sources")]
    r1 -->|"scheduled fetches,<br/>comparisons, applies"| nb["NetBox"]
```

- **Shared state.** Every replica serves the UI. Replicas share all state, sessions included, through PostgreSQL, so any replica can answer any request. A SQLite deployment runs one replica.
- **Leader.** One replica is the leader and runs schedules: fetching sources, comparing, and applying plans for sources where automatic apply is turned on. Automatic apply is off by default, and never applies to a plan that an approval policy covers. Background work goes through a job queue in the database, so a job runs once wherever it was queued. River is the preferred queue and leader election on both engines. Whether its SQLite driver is good enough is a spike, with PostgreSQL advisory locks and an in-process scheduler as the fallback (tooling.md §3.4).
- **Apply lock.** Applying a plan holds the per-NetBox apply lock: a lease with an epoch that the executor checks before each write. A replica that has lost the lease stops writing. If a write slips through anyway, `If-Match` stops a stale update, and NetBox's uniqueness rules stop a duplicate create. Where those rules have gaps, a duplicate is possible, and the next comparison reports it as a conflict for a person to resolve.
- **Source caches** are per replica. The database records each source's latest version, and a replica whose cache is older fetches before it reads.
- **Shutdown** is graceful: stop taking jobs, finish the current operation, release the lease. TrueUp reports readiness and watchdog status to systemd, and serves probes for Kubernetes.

## Observability

- **Logs (M1).** `log/slog`, as text for terminals or JSON for log pipelines, on stderr so that stdout carries only a command's result. Secrets and tokens are never logged: their type logs as `[redacted]`.
- **Metrics (M6).** Counts and durations of fetches, comparisons, plans and applies; objects in each outcome; NetBox request latency and errors; webhook deliveries. Exposed for Prometheus at `/metrics`, and exported over OTLP to an OpenTelemetry collector. Either can be turned off.
- **Traces (M6).** OpenTelemetry traces follow fetching, comparing, planning and applying down to each NetBox request, and are exported over OTLP.

## Events and integrations (M7)

TrueUp records events as things happen: a source has a new version, an object's comparison changed, a plan was approved or applied, an object was synced, an override was flagged. Events go into an outbox in the database, which feeds outbound webhooks and the audit log's other sinks.

```mermaid
flowchart LR
    gh(["Git host"]) -->|"push webhook"| inbound["Inbound webhooks"]
    nbw(["NetBox"]) -->|"change webhook"| inbound
    inbound -->|"fetch or compare job"| core["TrueUp"]
    core -->|"events"| outbox[("Event outbox")]
    outbox --> hooks["Outbound webhooks"]
    outbox --> logs["Log stream, OTLP"]
```

**Inbound webhooks** tell TrueUp that something it follows has changed, and how:

- A push webhook from a Git host, such as GitHub, GitLab or Gitea, makes TrueUp fetch that source now instead of at the next scheduled fetch. The list of changed files narrows which objects are compared again.
- A NetBox webhook, from an event rule on the object types TrueUp manages, says a linked object changed. TrueUp compares that object again, so drift shows up straight away. The before and after snapshots in the payload say which fields changed.
- A webhook is a trigger, never data. TrueUp always re-reads the source or NetBox itself, and uses the payload only to narrow what it re-reads. A webhook can start a fetch, a comparison or a plan, but never writes to NetBox on its own: that still takes an approved plan, or automatic apply turned on for the source.
- Each endpoint has its own secret, and TrueUp checks it with the sender's own scheme, such as the HMAC signatures GitHub and NetBox send. Delivery IDs are de-duplicated, and requests are limited in size and rate.

**Outbound webhooks** tell other systems what TrueUp did, so they can update themselves after a sync. Administrators subscribe an endpoint to event types, such as "object synced" or "plan applied". Payloads are JSON, signed with HMAC-SHA256 using the endpoint's secret, sent over HTTPS, and retried with backoff from the outbox. Every delivery attempt is recorded, and payloads never contain secrets.

## Trust boundaries

```mermaid
flowchart LR
    subgraph outside["Untrusted"]
        src[("Sources")]
        browser(["Browsers"])
        senders(["Webhook senders"])
    end
    subgraph identity["Identity provider"]
        idp(["OIDC, SAML, SCIM"])
    end
    subgraph deployment["TrueUp deployment"]
        app["TrueUp replicas and CLI"]
        db[("Database")]
        cfg["Config, environment, secret files"]
    end
    subgraph sinkgroup["Event sinks"]
        sinks(["Webhook receivers,<br/>log pipelines"])
    end
    subgraph target["Target system"]
        nb["NetBox"]
    end

    src -- "B1 source content" --> app
    app -- "B7 export commits" --> src
    browser -- "B4 requests" --> app
    senders -- "B9 inbound webhooks" --> app
    idp -- "B8 sign-in and provisioning" --> app
    cfg -- "B5 settings and secrets" --> app
    app <-->|"B6 state"| db
    app --->|"B10 events, audit log"| sinks
    nb -- "B2 API responses" --> app
    app -- "B3 writes, limited by the token" --> nb
```

| | Boundary | What crosses it | Main threats | Controls |
| --- | --- | --- | --- | --- |
| B1 | Source to TrueUp | Content and metadata from Git repositories, URLs or directories, written by people TrueUp doesn't control | Oversized files, YAML bombs and deep nesting; archive bombs, and archive entries that escape their directory; symlinks and path tricks; hostile JSON schemas; values that become XSS in the UI or junk in NetBox; credentials leaking through source URLs | For every kind: only administrators add sources; limits on size, count, depth and nodes, with sizes and counts checked from a snapshot's list before a file is read, since Git stores a file once however many names list it; paths confined to the snapshot; strict YAML, read as PyYAML reads it, with aliases, tags and duplicate keys refused; JSON Schema with every reference outside the source's own schemas refused, and the validator's input kept to numbers it can hold; spec validation; values quoted, cut short and escaped in errors and output; templ escaping; credentials by reference, with user info stripped from logged URLs. Git: read from Git objects, never a checkout; `https` and `ssh` URLs only, and `https` alone until credentials are supported; TLS verification and no redirects; limits on fetch time, disk written and objects fetched. HTTP: TLS verification, few redirects, limits on response size and decompression. Local files: only under directories the configuration allows |
| B2 | NetBox to TrueUp | API responses | A compromised or impersonated NetBox sending hostile values or huge responses, or leading the token elsewhere | TLS verification, with a custom CA allowed but no way to turn it off; redirects never followed; version check, and the API version checked on every answer, so that a proxy's 403 isn't taken for NetBox's; response size limits; JSON only; listings checked for rising IDs and the parents asked for; NetBox's text quoted, cut short and stripped of the token in errors; decoding through specs, with an answer that doesn't decode failing the command rather than leaving an object out; two objects that break NetBox's own uniqueness rules reported as a conflict; escaping in the CLI and the UI |
| B3 | TrueUp to NetBox | Writes made with TrueUp's API token, to main or into a branch | Wrong writes from a bug, a bad upstream change or a stale plan; a write made twice; a write to main where every change should go through a branch | A least-privilege token from the permissions `permissions export` writes ([ADR 0043](adr/0043-export-the-permissions-trueups-token-needs.md)); a client that writes only when made to, which only applying a plan does; writes only to linked objects, from approved plans; only changed fields sent; `If-Match`, with ETags from the plan's own reads; writes never retried, and one whose outcome is uncertain read back instead; no type written in a branch that netbox-branching's `exempt_models` sends to main; no deletes unless a person selects them; approval policies and branches where teams need them, with main kept out of runs where it is protected; TrueUp never merges or deletes a branch, so a person confirms what reaches main through one, and only a person drops a branch's history; creating branches only with branch management on, and a token whose user has `add_branch`, the create recorded before it is sent and never retried; changelog messages for audit |
| B4 | Browser to TrueUp | Logins, form posts, override choices, live YAML edits | Credential stuffing, CSRF, XSS, privilege escalation; hostile or oversized YAML, and floods of live-edit requests | argon2id hashes and login rate limits per address and per address-and-username, with a generic answer whatever was wrong; hardened session cookies (`HttpOnly`, `SameSite=Lax`, `Secure` over HTTPS, path-scoped) holding only a random token, stored as a hash and rotated on sign-in; `next` redirects kept to local paths under the base path; cross-origin protection; Content Security Policy; role checks against a deny-by-default route table, the navigation hiding what the user can't do; identity never taken from proxy-set headers unless proxy authentication is enabled and the request comes from a configured trusted proxy (mTLS or trusted CIDR); forwarded headers trusted only from `web.trusted_proxies`; HSTS and Secure cookies when HTTPS; live edits parsed and validated like source files, with limits on request size and rate; audit log with the client address |
| B5 | Operator to TrueUp | Config file, environment, secret files, database settings | Secrets leaking through logs, `config show`, error messages or the UI | Secrets from the environment, files or the database (encrypted at rest with a master key from the environment or a file), never from command-line flags; redaction everywhere, error messages included; a warning when a file holding secrets is readable by every user; no config file read from the working directory |
| B6 | TrueUp and its database | All of TrueUp's state | Leaked database credentials; tampering by anyone with database access | The database is inside the trust boundary; its credentials are secrets, never printed, and neither is the URL; TLS to PostgreSQL as `sslmode` sets it, by default libpq's `prefer`, which verifies nothing, so `verify-full` is recommended; TrueUp's PostgreSQL tables in a schema of their own, with `search_path` pinned to it, which only TrueUp's role may own or create objects in, checked with `search_path` set to `pg_catalog` alone before anything trusts it; the SQLite file is created readable by its owner only (on Windows, for now, it takes its directory's permissions) |
| B7 | TrueUp to a writable Git source (export, M10) | Commits containing NetBox data | Pushing to the wrong place; leaked write credentials | Separate write credentials; commits go to a branch, never straight to a protected branch; designed in detail with the feature |
| B8 | Identity provider and trusted proxy to TrueUp (M3) | OpenID Connect ID tokens, SAML assertions, SCIM provisioning requests, and proxy identity headers | Forged or replayed tokens and assertions, including XML signature wrapping; sign-in CSRF; roles granted too widely by loose group mapping; a leaked SCIM token used to create accounts; forged proxy headers | OpenID Connect: authorization code flow with PKCE, `state` and `nonce`, and signature, issuer, audience and expiry checks. SAML: signed assertions required, audience, recipient and validity checked, assertion IDs remembered against replay, a maintained library. SCIM: a bearer token per provider that only reaches the SCIM endpoints; deprovisioning ends sessions. Proxy authentication: off by default, identity headers trusted only from configured trusted proxies authenticated by mTLS client certificate or trusted CIDR, configurable header names, untrusted headers ignored. Forwarded headers (`X-Forwarded-For`, `X-Forwarded-Proto`) trusted only from `web.trusted_proxies`; `X-Forwarded-Host` never trusted; mTLS client CA (`web.tls.client_ca_file`) for proxy-to-TrueUp connections. Roles only from explicitly mapped groups; local administrator sign-ins audited |
| B9 | Webhook senders to TrueUp (M7) | Notifications from Git hosts and NetBox that something changed | Forged or replayed notifications; floods; payloads trusted as data | A secret per endpoint, checked with the sender's scheme; delivery IDs de-duplicated; size and rate limits; a notification only triggers a fetch or a comparison, TrueUp re-reads the real source, and nothing is written to NetBox without a plan |
| B10 | TrueUp to event sinks (M7) | Audit events and change notifications | Sending data to the wrong place; requests to internal services through receiver URLs; lost events | Only administrators configure sinks; HTTPS and signed payloads; redirects to other hosts not followed; no secrets in events; delivery from a database outbox with retries |

The CLI runs with the privileges of whoever runs it, and reads the same configuration and secrets as the server, so it sits inside the deployment boundary.

Accepted for milestone 1 at B1: a hostile JSON schema in a source can make validation slow, since the JSON Schema library can't be stopped mid-check. See [Open questions and risks](#open-questions-and-risks).

## Package layout

Planned; packages are created when the code that needs them is written.

```text
cmd/netbox-trueup-ai/     entry point and cobra commands
internal/
  config/                 declared and runtime settings, including encrypted secrets (declared settings exist)
  telemetry/              logging, metrics and tracing setup (logging exists)
  glob/                   include and exclude patterns, with ** (exists)
  filelock/               operating system file locks (exists)
  source/                 source kind interface, snapshots (exists)
  source/git/             Git source kind (exists; HTTP and file kinds join in M9)
  format/                 definitions, problems, the YAML reader and JSON Schema validation (exists)
  format/devicetypelib/   devicetype-library format adapter (device types exist)
  model/                  generic objects, values and specs, read from and written as NetBox's API takes them (exists)
  model/openapi/          reads NetBox's OpenAPI schema, for checking and generating specs (exists)
  model/spectest/         the tests every spec package runs (exists)
  model/dcim/             specs for dcim object types (manufacturers and device types exist)
  compare/                grouping, matching, normalization, side-by-side diffs (matching and diffs exist)
  netbox/                 REST client (reads and writes exist)
  store/                  storage interface (exists)
  store/storetest/        the tests every engine passes (exists)
  store/engine/           chooses the engine from database.url (exists)
  store/sqlite/           SQLite migrations, queries and store (exists)
  store/postgres/         PostgreSQL migrations, queries and store (exists)
  sync/                   what import, follow and unlink do to links, and the planner (exist)
  apply/                  the executor and recovery (exist)
  audit/                  audit events: actors, actions, times (exists)
  auth/                   password hashes and session tokens (exists; sign-in methods and SCIM provisioning join in M3)
  policy/                 actions and the built-in roles' action sets (exists; approval policies in M4)
  web/                    handlers, templ templates, themes and embedded assets (exists: shell, themes, sign-in, middleware and the admin pages; data pages from step 38)
  jobs/                   background jobs and the in-process worker (M3; River and leases in M6)
  override/               composing desired objects: overrides, injected values (M5)
  cluster/                schedules, leader election (M6)
  events/                 event outbox and sinks (M7)
  webhook/                inbound and outbound webhooks (M7)
  version/                build version (exists)
```

Dependencies point inward. `model`, `compare` and `sync`'s decisions do no I/O. `source`, `netbox` and `store` don't import each other. `apply`, `web` and `cmd` wire them together.

## Decisions

ADRs that record this design:

| ADR | Decision |
| --- | --- |
| [0006](adr/0006-manage-only-linked-objects.md) | Manage only objects a person has imported |
| [0007](adr/0007-provenance-and-changelog-messages.md) | Keep provenance in TrueUp, and mark NetBox writes with changelog messages only |
| [0008](adr/0008-describe-object-types-with-specs.md) | Describe NetBox object types with declarative specs |
| [0009](adr/0009-source-kinds-and-format-adapters.md) | Read sources through source kinds and format adapters, starting with Git and devicetype-library |
| [0010](adr/0010-write-through-reviewed-plans.md) | Write to NetBox only through reviewed plans |
| [0011](adr/0011-store-state-with-sqlc-and-goose.md) | Store state in SQLite or PostgreSQL through sqlc and goose |
| [0012](adr/0012-layered-configuration.md) | Layer configuration from flags, environment, file and database |
| [0013](adr/0013-compose-objects-across-sources.md) | Compare objects across sources side by side, and compose them field by field |
| [0014](adr/0014-audit-every-action.md) | Record every action in an append-only audit log, and stream it out |
| [0015](adr/0015-sign-in-and-provisioning.md) | Sign in with OpenID Connect, SAML or local accounts, provision with SCIM, and never trust proxy headers; amended by [0046](adr/0046-sign-in-methods-and-proxy-authentication.md) for opt-in proxy authentication from trusted proxies |
| [0016](adr/0016-permissions-and-approval-policies.md) | Scoped permissions, and approval policies and change references that can be turned on |
| [0017](adr/0017-netbox-branches.md) | Write plans through NetBox branches where teams want them (superseded by 0033) |
| [0018](adr/0018-cli-conventions.md) | CLI conventions: command names, exit codes and machine-readable output |
| [0019](adr/0019-own-netbox-rest-client.md) | Read and write NetBox through our own REST client on net/http |
| [0020](adr/0020-git-sources-with-go-git.md) | Fetch Git sources with go-git v6, leaving out files larger than the limit |
| [0021](adr/0021-forward-only-migrations-when-opening.md) | Migrate the database forward only, when a command opens it |
| [0022](adr/0022-postgresql-schema-and-advisory-locks.md) | Keep TrueUp's PostgreSQL tables in a schema of their own, and order processes with advisory locks |
| [0023](adr/0023-check-specs-against-the-schema-with-plain-json.md) | Check specs against a snapshot of NetBox's OpenAPI schema, read with plain JSON decoding |
| [0024](adr/0024-read-source-files-as-pyyaml-does.md) | Read source files as PyYAML does, within fixed limits, and validate them with santhosh-tekuri/jsonschema |
| [0025](adr/0025-match-by-netbox-uniqueness-rules.md) | Match definitions to NetBox by its uniqueness rules, compare them side by side, and record each comparison as compare prints it |
| [0026](adr/0026-compare-children-by-their-key.md) | Compare a device type's component templates by their key, with a row for each child, and leave children only NetBox has unmanaged |
| [0027](adr/0027-nest-port-mappings-in-their-front-port.md) | Compare port mappings as children of their front port, keyed by position |
| [0028](adr/0028-no-inventory-item-templates.md) | Don't support inventory item templates |
| [0029](adr/0029-keep-a-lookup-table-of-definitions.md) | Keep each source's definitions in the database, and read them from there |
| [0030](adr/0030-compare-what-netbox-has-by-default.md) | Compare what NetBox has by default, matching definitions by their unique values first |
| [0032](adr/0032-compare-definitions-across-sources-as-objects.md) | Compare definitions across sources as objects, merged from each definition's own comparison |
| [0033](adr/0033-runs-against-main-or-a-chosen-branch.md) | Sync against main or a chosen NetBox branch, with branches turned on by settings, and leave merging to people |
| [0034](adr/0034-audit-what-changes-what-trueup-manages.md) | Audit what changes what TrueUp manages, as the operating system user at the command line, in the change's own transaction |
| [0035](adr/0035-test-against-netbox-with-and-without-branching.md) | Test against NetBox with and without netbox-branching, from one Compose file, with the plugin pinned by hash into an image built locally |
| [0036](adr/0036-read-netbox-through-a-branch-named-on-the-command-line.md) | Read NetBox through a branch named on the command line, and keep a comparison for each target |
| [0037](adr/0037-link-each-netbox-object-once-for-every-target.md) | Link each NetBox object once, for every target, to the file its primary definition is in |
| [0038](adr/0038-compare-linked-objects-by-id.md) | Compare linked objects with their NetBox objects by ID, as their links claim them |
| [0043](adr/0043-export-the-permissions-trueups-token-needs.md) | Export the permissions TrueUp's token needs |
| [0045](adr/0045-web-ui-side-navigation-and-themes.md) | Serve a NetBox-native web UI with a side navigation and built-in themes |
| [0046](adr/0046-sign-in-methods-and-proxy-authentication.md) | Sign in with local accounts, OpenID Connect, SAML, trusted proxy headers or SCIM |
| [0047](adr/0047-sessions-and-openid-connect-library.md) | Store sessions in our own table and sign in with OpenID Connect using go-oidc and oauth2 |
| [0049](adr/0049-custom-roles-and-permissions.md) | Keep roles in the store: seeded built-ins, custom action subsets, grants to users and groups |

ADRs still to write, with the work that needs each one:

| Decision | When |
| --- | --- |
| The OpenID Connect sign-in flow | M3 (step 32) |
| Runtime settings and secrets in the database | M3 (step 36) |
| YAML editor and diff view (closes the CodeMirror spike) | M3 (step 41) |
| The SAML library | M3 (step 33) |
| SCIM implementation | M3 (step 35) |
| Storing overrides and injection rules, and the field path syntax | M5 |
| Job queue and leader election (closes the River spike) | M6 |
| Metrics and traces with OpenTelemetry alongside Prometheus | M6 |
| Inbound and outbound webhooks, and audit sinks | M7 |
| Device type and module images | M8 |
| HTTP and local file sources | M9 |
| Exporting NetBox objects to a writable Git source | M10 |
| Carrying device type changes to existing devices and modules | Further out |
| Writing to NetBox with each user's own token | Further out |
| Checking change references against a change management system | Further out |

## Further out

Ideas that shape today's design but aren't planned yet. Each needs its own ADR when it is designed.

### Updating existing devices

NetBox copies a device type's component templates onto a device only when the device is created. Later changes to the device type, such as a new interface template, never reach devices that already exist, and the same is true of module types and installed modules. Further in the future, TrueUp could carry those changes to existing devices and modules:

- turned on per device type, never by default;
- only through reviewed plans, like every other write;
- adding components the templates gained, and updating components that match a template by name, while reporting, never deleting, components that exist only on the device;
- with specs for device components, and plans split into batches, since one device type can have thousands of devices.

This extends "manage only what you are told to" to objects created from a managed one.

### Writing with each user's own NetBox token

Today every write uses TrueUp's own token, so NetBox attributes every change to TrueUp's service account, and the changelog message names the person behind it. Instead, each user could give TrueUp their own NetBox token with write access. TrueUp would then apply a plan with the token of the person applying it, so NetBox attributes the change to that person and enforces that person's own NetBox permissions. Questions to settle then:

- storing tokens encrypted at rest, or asking for one at apply time and never storing it;
- what writes for schedules and automatic apply, where no person is present;
- deleting a user's stored token when they are deprovisioned through SCIM.

### Checking change references

A change reference is recorded but not checked today. TrueUp could ask the organization's change management system whether the change is open and approved before applying or merging, and update it afterwards.

## Open questions and risks

- **Git repository size.** See [Git sources](#git-sources-m1). Resolved by [ADR 0020](adr/0020-git-sources-with-go-git.md): a partial-clone filter at each source's `max_file_size`.
- **Two sets of defaults.** NetBox's YAML import fills a component's omitted fields from the import form's initial values (`_save_object` in `netbox/views/generic/bulk_views.py`), and a device type's from a form that takes a missing checkbox as false, while the REST API applies model defaults. Where the two differ, a device type created by TrueUp could differ from one created by NetBox's import. Specs record both (`Field.ImportDefault` and `Field.ImportRequired`): for device types, `is_full_depth` and `u_height`. Resolved by roadmap step 26: the creation parity test (`TestCreateParity`) creates the same files both ways, through NetBox's own import and through TrueUp's import, plan and apply, matches each object by NetBox's uniqueness rules, and compares every field the specs describe, defaults included.
- **Manufacturer slugs.** Resolved in roadmap step 9: NetBox's UI rule, `slugify` in `reslug.ts`, cut to 50 characters, which `model.Slugify` follows and tests against NetBox's own function. Four pairs of the library's manufacturers would get the same slug; they are reported.
- **Hostile JSON schemas.** A source's schemas can make validation slow, with references that fan out at every level, and the JSON Schema library takes no context to stop it. File limits bound the work but don't remove it. Accepted for milestone 1, since only administrators add sources; worth revisiting before the server runs fetches on a schedule (M6).
- **Library changes.** A key the library adds before TrueUp supports it is reported as a warning and ignored ([ADR 0009](adr/0009-source-kinds-and-format-adapters.md)). Such warnings are the signal to update the format adapter.
