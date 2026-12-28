# Roadmap

How the [architecture](architecture.md) gets built. Each milestone is a slice that works end to end, and each step is one pull request. Update this file in the PR that completes a step or changes the plan.

## Milestone 1: list and compare manufacturers and device types

From the command line, point TrueUp at devicetype-library and a disposable local NetBox 4.7.2. List and search the manufacturers and device types the library defines, and see, for those NetBox has or that you choose, how NetBox's differ, field by field and component by component. When more than one source defines a device type, see every source's definition and NetBox's object side by side. TrueUp writes nothing to NetBox. Sources, snapshots, their definitions and comparisons are recorded in a database, on SQLite or PostgreSQL, where commands, and later the web UI, read definitions without reading the sources' files.

### Scope

- **In:** one or more Git sources, with definitions of the same object grouped across them. Manufacturers, as objects in their own right derived from the library, and device types with every component template the library uses: console port, console server port, power port, power outlet, interface, front port, rear port (with port mappings), module bay and device bay templates.
- **Out:** any write to NetBox, importing and linking, the web UI, overrides, schedules, high availability, source kinds other than Git, module types, module type profiles, rack types and images. Inventory item templates are out for good: NetBox has deprecated them in favour of modules ([ADR 0028](adr/0028-no-inventory-item-templates.md)).

### Done when

- `netbox-trueup-ai list` prints the definitions in a source, from the database, finds them by manufacturer, model or part number with `--search`, and reports files that fail validation with their path, line and reason.
- `netbox-trueup-ai compare` compares what NetBox has, or the manufacturers and device types named: each one's outcome (candidate, absent or conflict) and, for candidates, every field and component difference, as text or JSON.
- With two sources that define the same device type, `compare` shows both definitions and NetBox's object side by side, field by field.
- A parity test imports a sample of library files through NetBox's own YAML import and then compares them, with no differences. Changing a field or a component in NetBox makes exactly that difference appear.
- No code path writes to NetBox. The client has no write methods, and tests seed NetBox through a separate helper.
- Each source's definitions are loaded into the database once per version, and the latest comparison of each definition compared is recorded. The storage tests pass on both SQLite and PostgreSQL.
- `make check` and the integration tests pass in CI.

### Steps

```mermaid
flowchart LR
    s2["2 CLI and config"] --> s4["4 NetBox client"]
    s2 --> s5["5 Git sources"]
    s3["3 NetBox for tests"] --> s4
    s3 --> s8["8 Object model"]
    s5 --> s6["6 SQLite store"]
    s6 --> s7["7 PostgreSQL"]
    s5 --> s9["9 Library format"]
    s8 --> s9
    s4 --> s10["10 Compare manufacturers<br/>and device types"]
    s6 --> s10
    s9 --> s10
    s10 --> s11["11 Console, power,<br/>interface, bay templates"]
    s10 --> s12["12 Front and rear ports,<br/>port mappings"]
    s10 --> s13["13 Definitions<br/>in the database"]
    s6 --> s13
    s13 --> s14["14 Compare what<br/>NetBox has"]
    s14 --> s15["15 Compare across sources"]
```

Steps not connected in the graph can run in parallel. Each step updates the docs it affects, and adds dependencies to [tooling.md](tooling.md) with the reason in its PR description.

1. **`docs: add architecture, roadmap and ADRs 0006-0017`.** Done in #2. This plan, the architecture, and the ADRs it rests on.

2. **`feat(cli): add command tree, configuration and logging`.** Done in #3.
   - A cobra root command with `version`, and `config show`, which prints the effective settings with where each came from and secrets redacted.
   - koanf layering as in [ADR 0012](adr/0012-layered-configuration.md): flags, `TRUEUP_` environment variables, a YAML file and defaults, with `_file` companions for secrets.
   - slog output as text or JSON.
   - ADR: CLI conventions (command names, exit codes, `--output json`).
   - New dependencies: cobra, koanf.
   - Fits here from the backlog: the Claude Code hook that formats Go after edits.

3. **`test: run a disposable NetBox 4.7.2 for integration tests`.** Done in #4.
   - testcontainers-go starts NetBox 4.7.2 from netbox-docker's image, with PostgreSQL and Valkey (netbox-docker's Redis), all pinned by digest, and provisions a v2 token through NetBox's token provisioning endpoint.
   - `make netbox-up` and `make netbox-down` start the same stack with Docker Compose for manual testing. One Compose file, `internal/netboxtest/compose.yaml`, defines it for both.
   - Integration tests carry the `integration` build tag, stay out of `make test`, and run with `make test-integration` in the "Integration tests" CI job. Making that job a required check is a ruleset change for the maintainer.
   - New test-only dependency: testcontainers-go.

4. **`feat(netbox): add a read-only REST client`.** Done in #7.
   - `internal/netbox`, on `net/http` alone: a version check that accepts NetBox 4.7.x only, v2 token authentication with a warning for v1 tokens, cursor pagination, filtered listings across many parents, timeouts, a cap on concurrent requests, retries for reads, response size limits and a custom CA bundle. No write methods.
   - `netbox-trueup-ai netbox check` connects, checks the version, and confirms the token can read every object type milestone 1 needs, exiting with 4 if it can't.
   - New settings: `netbox.ca_bundle`, `netbox.timeout`, `netbox.max_requests`, `netbox.retries` and `netbox.max_response_size`.
   - Integration tests against the NetBox from step 3, seeded through `netboxtest.Post`, with a restricted user's token for the permission check. Packages with integration tests now run one at a time.
   - [ADR 0019](adr/0019-own-netbox-rest-client.md): our own NetBox REST client, closing the spike in tooling.md §3.1.

5. **`feat(source): fetch Git sources and read files at a commit`.** Done in #8.
   - `internal/source`, the source kind interface that later kinds implement: snapshots of a version, listing each file's path, size and SHA-256, with names checked and paths confined, include and exclude patterns, and limits on file size and count, applied before anything is parsed. `internal/glob` matches patterns with `**`.
   - `internal/source/git`, the Git kind on go-git v6: the ref resolved to a commit, then a shallow, single-branch, bare clone into `<data_dir>/cache/sources/<name>/`, filtered to leave out files larger than `max_file_size`, made afresh when the commit changes and skipped when it doesn't. The commit's tree is read from the object store, never checked out. `https` only, with TLS verified, no redirects, and limits on fetch time, disk and objects.
   - `netbox-trueup-ai source fetch`, which reports each source's version, file count and skipped files, and exits 4 when some sources fail.
   - Fetching devicetype-library measured: 871 MB unfiltered, 489 MB at the default 1 MiB limit, 64 MB at 128 KiB, in 70 MiB of memory with v6 against 298 MiB with v5.
   - New source fields: `max_file_size`, `max_files`, `fetch_timeout` and `max_fetch_size`.
   - [ADR 0020](adr/0020-git-sources-with-go-git.md): Git sources with go-git v6, leaving out files larger than the limit.
   - New dependency: go-git v6.0.0-beta.1, with go-billy v6.

6. **`feat(store): set up SQLite with migrations and generated queries`.** Done in #9.
   - `internal/store`, the storage interface that each engine implements in a package of its own, with `internal/store/engine` choosing one from `database.url` and `internal/store/storetest` holding the tests every engine runs.
   - `internal/store/sqlite` on modernc.org/sqlite: one file, `<data_dir>/netbox-trueup-ai.db` unless a `sqlite:` URL names another, created readable by its owner only, in WAL mode with foreign keys enforced, a busy timeout and every commit synced, and times in UTC.
   - goose migrations embedded in the binary, forward only, applied when a command that uses the database opens it. Each process holds a shared operating system lock on a file beside the database while it has it open, and a migration needs the exclusive one. A schema newer than the binary knows is refused, and so is another application's database. sqlc compiles the queries, and `make generate-check`, a step in CI's "Lint and scan" job, fails when the committed code differs.
   - First tables: sources and their latest snapshots. `source fetch` records each fetch, failed ones included, with its time, version, file list and skipped entries, one transaction each, and removes the records of sources no longer configured. Fetches of one source take turns, under a lock held until the fetch is recorded. A PostgreSQL URL is a configuration error until step 7.
   - `netbox-trueup-ai migrate`, which reports the schema's version before and after and the migrations applied.
   - The Claude Code hook that blocks edits to generated files, and the `db-change` project skill.
   - [ADR 0021](adr/0021-forward-only-migrations-when-opening.md): migrate the database forward only, when a command opens it.
   - New dependencies: modernc.org/sqlite v1.60.1, goose v3.29.0 and golang.org/x/sys for file locks, plus sqlc 1.31.1 as a pinned tool.

7. **`feat(store): add PostgreSQL`.** Done in #10.
   - `internal/store/postgres` on pgx: a `postgres` or `postgresql` URL in `database.url` opens it, with libpq's parameters and environment variables, TLS included (`sslmode`, by default libpq's `prefer`). TrueUp's tables live in a schema of their own, `netbox_trueup_ai`, which TrueUp creates or a database administrator does, marked as TrueUp's by its comment, with every connection's `search_path` pinned to it. A database that isn't UTF-8, or a schema of that name that holds another application's tables, or that another role owns or can put objects in, is refused before anything changes.
   - Migrations with SQLite's numbers and names, in `timestamptz`, `bigint`, `bytea` and `text COLLATE "C"` for sorted columns; queries compiled by sqlc for pgx's own interface, with file lists written by `COPY`.
   - The locks of ADR 0021 as advisory locks: the shared lock held on a connection of the store's own for as long as it is open, the exclusive one to migrate, the gate, a third lock that each pooled connection holds, so that a store whose own connection drops still holds migrations off, and goose's own lock on the connection it migrates through. Poolers must pool by session.
   - The storage suite runs on both engines, PostgreSQL 16 through testcontainers (`internal/store/postgres/pgtest`), in databases that sort by ICU's English rules, so that byte order is proved. Two new shared tests: snapshots read while fetches are recorded, and removing sources while they are recorded. PostgreSQL 15 and later are supported; other releases join the tests once there is a working system.
   - `migrate` reports a PostgreSQL database's location as its hosts, ports and database name, never the user name or password.
   - The `db-change` skill's PostgreSQL steps are required now.
   - [ADR 0022](adr/0022-postgresql-schema-and-advisory-locks.md): a schema of its own, advisory locks, and libpq's connection parameters.
   - New dependency: pgx v5.11.0.

8. **`feat(model): add the object model and device type specs`.** Done in #14.
   - `internal/model`: generic objects, values and specs ([ADR 0008](adr/0008-describe-object-types-with-specs.md)). A decimal is exact, in fixed point, so `1` equals `1.0`; a date has no time zone; and null differs from blank and from a field that isn't set. Specs declare each field's semantics, which `Normalize` and `Validate` apply as NetBox does, trimming with Python's white space and refusing rather than rounding a decimal, and `Check` holds specs to consistency.
   - `internal/model/dcim`: specs for manufacturers and every writable device type field, citing NetBox 4.7.2's source, with both sets of defaults where NetBox's import differs from its REST API (`is_full_depth`, `u_height`), and choice sets an administrator can change through `FIELD_CHOICES` marked. Test-only prototypes of port and inventory item templates show what steps 11 and 12 need: children, port mappings nested in their front port and keyed by position, inventory items as a tree with the gap in their top-level uniqueness, and a generic component reference.
   - A contract test against the OpenAPI schema of the NetBox from step 3: each spec package commits a trimmed snapshot of the schema, which `make test` checks specs against, and the integration tests check it against the live schema byte for byte, along with NetBox's defaults, trimming and validation. `make schema` refreshes snapshots, and choice values are generated from them by `make generate`. Citations are checked against NetBox's source when `make reference` has fetched it.
   - [ADR 0023](adr/0023-check-specs-against-the-schema-with-plain-json.md): the schema is read with plain JSON decoding, closing the kin-openapi spike.
   - The `netbox-parity` project skill.
   - No new dependency.

9. **`feat(format): read device types from devicetype-library`.** Done in #16.
   - `internal/format`: definitions, problems, and a YAML reader that resolves every unquoted value as PyYAML's `SafeLoader` does, since NetBox's own import and the library's tests read files that way, held to PyYAML's answers for 1,954 values. A file is at most 256 KiB, 16 levels deep and 50,000 nodes, in one document; anchors, aliases, merge keys, tags, keys that aren't text and keys given twice are refused. JSON schemas from the source are compiled with every reference outside them refused.
   - `internal/format/devicetypelib`: each device type validated against the library's schemas from the same snapshot, which the format adds to a source's include patterns, then mapped to the device type's spec and validated against it. Device type fields and the manufacturer, by exact name; `is_powered`, `front_image` and `rear_image` kept as metadata; component lists counted, for steps 11 and 12. A manufacturer derived from each name, with the slug NetBox's UI would make (`model.Slugify`, tested against NetBox's own `slugify`), and warnings where two would share a slug, as four pairs in the library do, and where two device types would collide. The whole library, 13,187 files, reads in about 2 seconds with none invalid.
   - `netbox-trueup-ai list`, from the version last fetched or with `--fetch`, as text or JSON, exiting with 4 when a source can't be read or a file is invalid. Definitions aren't stored.
   - 20 device types and the schemas copied from the library (CC0), a golden file of what is read from them, and fuzz tests of the reader and the adapter.
   - [ADR 0024](adr/0024-read-source-files-as-pyyaml-does.md): read source files as PyYAML does, within fixed limits, and validate them with santhosh-tekuri/jsonschema.
   - New dependency: santhosh-tekuri/jsonschema v6.0.3. go.yaml.in/yaml/v3 was already in use.

10. **`feat(compare): compare manufacturers and device types with NetBox`.** Done in #17.
    - `internal/compare`, the comparison engine, with no I/O: each definition is matched to NetBox's objects by every uniqueness rule NetBox enforces, exactly, case included (candidate, absent or conflict), with a derived value, a manufacturer's slug, counting only where TrueUp would create the object, and two NetBox objects that break NetBox's own rules reported as a conflict. The side-by-side result has a column for each version and a row for each field any version sets, with structured paths, cells that tell unset from null, and which rows are managed, derived and differ. Input that isn't as its spec describes it is refused, and the engine is fuzzed against a plain reading of the rules.
    - `model.Spec.DecodeAPI` reads NetBox's answers through the specs, checking every value's shape: choices as `{value, label}`, decimals as numbers, references.
    - `netbox-trueup-ai compare`, with `--manufacturer`, `--fetch` and `--exit-code` (exit 5), as text or JSON. It reads every manufacturer, and the device types of the manufacturers the definitions refer to, asking NetBox for the specs' fields alone.
    - The latest comparison of each definition is recorded, as `compare --output json` prints it, in the new `comparisons` table on both engines, only against the version of the source the database holds.
    - A parity test imports the test library through NetBox's own YAML import, signed in to the disposable NetBox's web UI (`netboxtest.Import`), finds every definition in step, and finds exactly the difference each change in NetBox makes. Run by hand on 400 device types sampled from the whole library, it finds all 527 definitions in step.
    - [docs/usage.md](usage.md), the guide to `list` and `compare`.
    - [ADR 0025](adr/0025-match-by-netbox-uniqueness-rules.md): match by NetBox's uniqueness rules, compare side by side, and record each comparison as `compare` prints it.
    - No new dependency.

11. **`feat(compare): compare console, power, interface and bay templates`.** Done in #24.
    - `internal/model/dcim`: specs of the console port, console server port, power port, power outlet, interface, module bay and device bay templates, as the device type's collections, keyed by name, with a power outlet's power port and an interface's parent and bridge as references within the device type. NetBox's own import fills each field a component leaves out from its form's initial value, which for these templates is the REST API's default, as `TestImportDefaults` checks. The contract test learns that NetBox's schema rebuilds choice fields and nested serializers from the model for requests.
    - `internal/format`: a float such as `maximum_draw: 2.0` reads as a whole number, as Django's `IntegerField` reads it. devicetype-library's lists map to the collections, with the keys NetBox's import form takes; an interface's `bridge` and a console port's `_is_power_source`, which NetBox's import ignores, are read and dropped. A name given twice, or an outlet whose power port the file hasn't got, makes the file invalid, as NetBox's import refuses it. The whole library, 13,187 files, still reads with none invalid.
    - `internal/compare`: children matched by their key within the parent, exactly. A row for each child, its path ending at its key, with NetBox's ID; rows for the fields the definition sets or NetBox holds at other than their defaults. A child NetBox lacks is one difference; one only NetBox has is reported, not managed. Two NetBox children with one key make the device type a conflict. `Matched` lists the device types whose children to read. Fuzzed against a plain reading of the rules, children included.
    - `compare` reads the templates of the device types matched, a collection at a time, all at once, lists templates only NetBox has apart, and streams `--output json`. The whole library against an almost empty NetBox writes 205 MB of JSON, peaking at 634 MB of memory.
    - The parity test also changes an interface's type, an outlet's power port, adds an interface and deletes a console port, each making exactly its difference. Run by hand on 400 device types sampled from the whole library, it finds all 527 definitions in step, templates included.
    - `netboxtest.Get`, for tests that check what NetBox itself made.
    - [ADR 0026](adr/0026-compare-children-by-their-key.md): compare children by their key, with a row for each child, and leave children only NetBox has unmanaged.
    - No new dependency.

12. **`feat(compare): compare front and rear ports and port mappings`.** Done in #25.
    - `internal/model/dcim`: specs of the rear and front port templates, keyed by name, and of port mappings, a front port's nested `rear_ports`, keyed by the front port's position, with the rear port as a reference within the device type by ID. NetBox's import fills a port's or mapping's omitted fields as its REST API does, as `TestImportDefaults` and `TestNestedDefaults` check. A mapping's position is bounded only by NetBox's model and import, since its API runs none of a mapping's checks, so the bound cites `TighterBounds`, which `TestMappingPositionsAgainstNetBox` checks. The step 8 prototypes go, and inventory item templates with them: NetBox has deprecated them, and TrueUp won't support them. The model keeps generic references, shared fields and trees, with their tests, for later object types; `spectest` tests generic references against a schema of its own.
    - `internal/model`: `DecodeAPI` reads a parent's nested collections, as the spec says.
    - `internal/format`: devicetype-library's `front-ports` and `rear-ports` map to their collections, and each item of `port-mappings` folds into its front port, by name. A mapping to a port the file hasn't got, to a rear port position beyond the rear port's, or to a front or rear port position another mapping takes, makes the file invalid, as NetBox's import refuses it; a front port position beyond the front port's, which the import takes, doesn't. A rear port's `_is_power_source` is read and dropped, and `inventory-items` gets a warning, or makes the file invalid where NetBox's import refuses it for not being a list of mappings. Nothing is left unmapped. The whole library, 13,187 files, still reads with none invalid.
    - `internal/compare`: nested collections compared within their parent, their paths going on from it, such as `front_ports["FP1"].rear_ports[1].rear_port`, with no NetBox IDs. A front port NetBox lacks is one difference, its mappings' NetBox cells unset; mappings only NetBox has are reported, not managed. A nested child's reference names a child of any object above it. Fuzzed with mappings.
    - `compare` asks for each front port template's `rear_ports`, and `netbox check` takes its object types from the specs, so `netbox.ReadTypes` goes. The whole library against an almost empty NetBox writes 220 MB of JSON, peaking at 648 MB of memory, against 205 MB and 619 MB before.
    - The parity test also raises a rear port's positions, points a mapping at another rear port, adds a front port and deletes one, each making exactly its difference. Run by hand on 400 device types sampled from the whole library, it finds all 527 definitions in step, and on all 179 files with ports, all 209.
    - The `add-netbox-object` project skill.
    - [ADR 0027](adr/0027-nest-port-mappings-in-their-front-port.md): compare port mappings as children of their front port, keyed by position. [ADR 0028](adr/0028-no-inventory-item-templates.md): don't support inventory item templates.
    - No new dependency.

13. **`feat(source): load each source's definitions into the database`.** Done in #26.
    - Comparing every definition of every source on each run took seconds and gigabytes, and showed thousands of device types NetBox has never had. The web UI needs a search across every source, and an object's comparison across sources and NetBox, each in under a second on a local deployment however many sources there are. So the plan for the end of milestone 1 became three steps: definitions in the database (this one), comparing what NetBox has by default (14), and comparing across sources (15).
    - `internal/store`: `definitions`, `definition_problems` and `definition_loads` tables on both engines ([ADR 0029](adr/0029-keep-a-lookup-table-of-definitions.md)). A load records each definition of a source's latest version as `list --output json` prints it, with its manufacturer, model, slug, part number and file digest, and replaces the last load in one transaction, only if the source's snapshot is still the version read. A definition keeps its internal ID while its source defines the same object in the same file, and IDs are never reused. A search looks in the manufacturer, model and part number, ignoring case, alike on both engines. A failed load is recorded, and keeps what the last load held; a load in progress isn't recorded. The migration is tested to keep what the database held.
    - `internal/model`: `Spec.UnmarshalFields` reads fields back from the JSON TrueUp writes, through the spec. `internal/format`: `MarshalDefinition`, `UnmarshalDefinition` and `EncodeDefinition`, which checks that a definition reads back exactly before it is kept; fuzzing devicetype-library's format checks the same of every file it takes. Formats have a version, recorded as each load's reader, and `TestVersion` fails when what devicetype-library's format makes of its test files changes and its version doesn't.
    - `source fetch` loads each version it fetches, under the source's fetch lock, and reports how many definitions and invalid files it found, or why its files couldn't be read. `list` and `compare` read definitions from the database alone, and load a version the database holds nothing of, or what another version of the format or other settings of the source read, or definitions it can't read back. A version whose load failed is reported as it failed until a fetch, or other settings, try again. `list --search` finds definitions by manufacturer, model or part number.
    - Measured against the whole library: `list` takes 1 second from the database instead of 3 from the files, a search 0.04 seconds, and `compare` 3.8 seconds instead of 6.7 to 12.8, at the same memory and with the same output; two copies of the library take 7.5 seconds instead of 13 to 14. A load takes about 5 seconds and 580 MB, and the database grows by about 32 MB for each copy of the library.
    - No new dependency.

14. **`feat(compare): compare what NetBox has, or what a selection names`.** Done in #27.
    - By default `compare` compares what NetBox has: the definitions that match a NetBox object, or would collide with one, candidates and conflicts. Those NetBox hasn't got are counted, not compared, listed or recorded, and `--exit-code` counts only what was compared ([ADR 0030](adr/0030-compare-what-netbox-has-by-default.md)).
    - A selection compares what it names, absent included: `--manufacturer`, and `--model`, repeatable, which `--manufacturer` narrows, with the manufacturers of the device types it names. Names match as NetBox would store them, and one nothing defines exits 4. `--all` compares everything, and is a usage error beside a selection. JSON output gains a top-level `scope`. Linked objects join the default scope in milestone 2.
    - `internal/compare`: `UniqueValues` cuts a definition down to what matching reads, which a load stores beside it, so that `compare` matches every definition by its unique values, then reads whole only those it compares. `FuzzCompare` holds the cut-down to the whole's match and outcome.
    - `internal/store`: migration 00004 on both engines adds the unique values, and keys comparisons by their definition's ID. A whole run replaces a source's comparisons, a selection only its own, and a load removes those of the definitions it removes; recording checks the load compared as well as the snapshot.
    - The parity test's source holds more than NetBox imports: the default scope compares what was imported, all in step, and only conflicts besides.
    - Measured against the whole library: by default 0.4 seconds and 100 MB with an empty NetBox, 0.5 seconds with 15 manufacturers and 33 device types, and 1.3 seconds with 400 device types, against 3.7 to 4.7 seconds and 680 to 700 MB for comparing everything, which `--all` still takes.
    - No new dependency.

15. **`feat(compare): compare definitions across sources`.** Done in #33.
    - Definitions from every source compared are grouped into objects by type and identity as NetBox would store them, from their unique values; by default an object is compared if any of its definitions matches or collides with NetBox, with all of its definitions ([ADR 0032](adr/0032-compare-definitions-across-sources-as-objects.md)).
    - Each definition keeps its outcome against NetBox; an object is a conflict if one of its definitions is, if a source defines it more than once, or if it clashes with another object, which two do when importing both would leave NetBox holding the same name or slug; otherwise it has its definitions' outcome, and is in step when NetBox and every definition agree. `--exit-code` counts objects.
    - `compare` shows each object with a column for each definition, plus NetBox, in text and JSON, which gains `counts`, `duplicated_in`, `clashes`, and each definition's own outcome in its column. Each definition's comparison is recorded alone, as before, and an object is built by merging them (`compare.Objects`), so the web UI can build it from records.
    - Tests with two Git sources that agree on some fields and disagree on others, a source defining a device type twice, a clash between sources, and a source loaded again mid-run; `FuzzCompare` with up to three sources, held to plain oracles for grouping, clashes, outcomes and merged rows; and a second source in the parity test, whose changed slug and added console port are exactly the differences.
    - Measured against the whole library: with one copy, as step 14 within 10%; with two copies, by default 0.7 seconds against an empty NetBox and 0.9 with 15 manufacturers and 33 device types, and `--all` 9 to 9.7 seconds and 1.5 GB, against 7.3 to 8.7 seconds and 1.3 GB, its JSON 265 MB instead of 439 MB. The library beside a source of the 33 device types a NetBox has takes 0.55 seconds.
    - No new dependency.

## Milestone 2: import and sync manufacturers and device types

From the command line, import a selection of definitions and sync them to a local NetBox 4.7.2: straight to main, or, where NetBox has netbox-branching and TrueUp is set to use it, through a branch that a person merges in NetBox ([ADR 0033](adr/0033-runs-against-main-or-a-chosen-branch.md)). Every import, plan and write is recorded with the operating system user who ran it.

### Scope

- **In:** importing and linking manufacturers and device types, with their component templates; runs against main or a branch chosen from NetBox's own list; plans and applying them; change references; the audit log; the permission set TrueUp's token needs; parity of the device types TrueUp creates with those NetBox's own import creates.
- **Out:** deletes, since orphaned objects and components are reported, not removed; overrides (M5), so a link whose primary is NetBox manages nothing yet; approval policies (M4); pruning the audit log; merging and deleting branches, which people do in NetBox ([ADR 0042](adr/0042-follow-a-runs-branch-and-create-branches.md)); NetBox Changes' change requests, which TrueUp doesn't integrate with, though they work on its branches as on any other (ADR 0033).

### Done when

- Starting from a fresh local NetBox, you can import a selection of library device types where some already exist and some don't, plan, apply, and then `compare` shows everything in sync. Planning again produces an empty plan.
- The audit log shows who imported, approved and applied each change.
- Editing a linked object in NetBox, or a new version of the source, between planning and applying makes the plan stale instead of writing anything.
- With branching off, the default, everything goes to main and nothing asks about branches.
- With branching on and main protected, a run picks a branch from NetBox's list, compares in it and writes into it, never into main. Once a person merges the branch in NetBox, TrueUp records the merge, and `compare` against main shows everything in sync. A run abandoned at any stage leaves main as it was.
- Device types TrueUp creates match those NetBox's own import creates from the same files.
- `make check` and the integration tests pass in CI, against a NetBox with netbox-branching as well as one without.

### Steps

```mermaid
flowchart LR
    s16["16 Audit log"] --> s19["19 Import and links"]
    s17["17 NetBox with<br/>netbox-branching"] --> s18["18 NetBox's branches"]
    s18 --> s19
    s19 --> s20["20 Compare<br/>linked objects"]
    s20 --> s22["22 Runs and plans"]
    s21["21 Writes in<br/>the client"] --> s23["23 Apply"]
    s22 --> s23
    s23 --> s24["24 A run's branch"]
    s24 --> s25["25 Permission set"]
    s23 --> s26["26 Parity of created<br/>device types"]
```

Steps 16, 17 and 21 can start at once. Every step works with branching off, the default, and its tests cover both.

- **16. `feat(audit): keep an append-only audit log`.** Done in #36.
  - `internal/audit`, and an `audit_events` table on both engines that triggers keep append-only. Each event says who acted (at the command line, the operating system user found by the process's user ID, never `$USER`, with the host, and sudo's user under sudo), what, when, through what, about what, and with what result, and is recorded in the same transaction as the change it describes.
  - `source fetch` records sources added, reconfigured, moved to a new version and removed.
  - `netbox-trueup-ai audit`, filtered by time, actor, action and source, as text or JSON.
  - ADR 0034: what is audited, and how.

- **17. `test: run a disposable NetBox with netbox-branching`.** Done in #37.
  - An image built on the pinned netbox-docker image, with netbox-branching 1.2.x pinned by hash and configured as the plugin requires, and a worker; a `branching` profile for `make netbox-up` and `netboxtest`, which creates branches and works in them for tests, and the integration tests run against it in CI as well as against the stock NetBox ([ADR 0035](adr/0035-test-against-netbox-with-and-without-branching.md)).
  - No stand-in for a refused merge, since merging is a person's act in NetBox, nor for a protected main, until it is known how deployments protect it (backlog).

- **18. `feat(netbox): find and read NetBox's branches`.** Done in #41.
  - Settings `netbox.branching`, off by default, and `netbox.protect_main`, on by default. The client reads NetBox's installed plugins when it connects: branching on without netbox-branching 1.2.x is an error, and netbox-branching with branching off a warning.
  - `netbox-trueup-ai netbox branches` lists what a run can target: NetBox's ready branches, and main where it is allowed. `netbox check --branch` and `compare --branch` read through a branch named on the command line, with the `X-NetBox-Branch` header on every request but the reads of branches, once the client has checked that the header reaches NetBox. Comparisons are kept for main and each branch apart ([ADR 0036](adr/0036-read-netbox-through-a-branch-named-on-the-command-line.md)).

- **19. `feat(sync): import definitions and link them to NetBox`.** Done in #42.
  - Links, one per NetBox object, serving main and every branch, since an object keeps its ID in all of them, to the file of the primary definition it follows, or NetBox; requests as links without a NetBox object, which become links in place; migration 00007 on both engines ([ADR 0037](adr/0037-link-each-netbox-object-once-for-every-target.md)).
  - `import` takes `compare`'s selection, with `--existing` or `--all`, and compares with main: a candidate is linked, an absent object requested, and a conflict, or an object several sources define, refused with its reasons. `follow` switches the primary to another source's definition, or to NetBox, `unlink` stops management, and `links` lists what is linked. Each change is audited.

- **20. `feat(compare): compare linked objects`.** Done in #43.
  - A linked object is compared with its NetBox object by ID, by the rule `import` claims objects by, with the outcomes linked and missing for definitions, and requested and orphaned too for objects; only the definition a link follows manages its fields. Linked objects join the default scope, and linked device types that NetBox's listings miss are read by ID; migration 00008 on both engines ([ADR 0038](adr/0038-compare-linked-objects-by-id.md)).

- **21. `feat(netbox): write through the REST client`.** Done in #44.
  - A write path apart from reads, used only by a client made to write: `POST` of one object or a bulk create, and `PATCH` with `If-Match`, one object at a time, since a bulk `PATCH` checks each object against every ETag sent, each with a `changelog_message` within NetBox's 200 characters. ETags derived from what listings read, as NetBox makes them. Writes are never retried, and each failure says whether it wasn't sent, was refused, with 412 answers and NetBox 4.7's per-object bulk errors, or may have been made; `?background=true` is never used, and in a branch, a type netbox-branching doesn't branch isn't written. `netbox check` asks with `OPTIONS` whether the token may add and change what TrueUp writes, and exits with 5 if not ([ADR 0039](adr/0039-write-to-netbox-once.md)).

- **22. `feat(sync): plan runs against main or a branch`.** Done in #49.
  - Runs: a person's work to true-up one target of the NetBox, one open at a time for each target, from the first `plan` against it until the person finishes or abandons it with `run finish` or `run abandon`. Neither touches NetBox; `run list` and `run show` list runs and show a plan again ([ADR 0040](adr/0040-plan-in-runs-against-main-or-a-branch.md)).
  - The planner, in `internal/sync`: creates for import requests, sending the definition's fields and NetBox's import defaults where they differ from its API's, with `{"$operation": N}` placeholders for what the plan creates; `PATCH` of the managed fields that differ, a front port's mappings cleared and then set, since NetBox refuses a set that holds a mapping it has; dependency order; missing manufacturers created in the same plan and linked when applied, and objects NetBox would refuse, or that need what no source defines, blocked; a request whose object has appeared in NetBox linked when the plan is applied. `Spec.EncodeAPI` writes bodies as NetBox's API takes them.
  - Plans stored with their run, one ready per run, superseding the one before, with the source versions, file digests and loads they used, the links read, the ETag of every object they update, and the release; a plan superseded, closed or abandoned loses its operations. `plan`, and `plan --change` for each plan's own change reference. Runs started and ended and plans built are audited, and `audit` filters by run, plan and change reference; migration 00009 on both engines.

- **23. `feat(sync): apply plans`.** Done in #54.
  - `apply PLAN` writes the plan with that number, its run's ready plan, into its run's target, one apply at a time for each NetBox, since links serve every target, under a lock that dies with its process; whoever runs it approves it. Every write's changelog message is `TrueUp plan N by APPROVER`, the plan's number leading to the rest in TrueUp ([ADR 0041](adr/0041-apply-plans-once-and-recover-by-reading-netbox.md)).
  - Before writing, the plan is checked current from what it recorded: the release, NetBox's version, the run's branch being ready, each source's latest load's reader and settings, each file's digest, and the links each operation acts for; if not, nothing is written. Operations run in order, placeholders replaced with the IDs the creates gave, consecutive template creates batched, updates with `If-Match`, a front port's mappings read again before they are cleared and a `link` operation's object before it is linked. A 412 or a read that differs stops the plan stale.
  - Each write is recorded and audited as started before it is sent and completed after. A refused, unsent or uncertain write stops the apply, never retried; an uncertain one is settled by reading NetBox. Recovery settles the writes of an interrupted apply the same way, before the next apply or with `apply --recover`. A write to main that NetBox refuses as a request gets a hint that main may be protected, naming the settings.
  - Requests and prerequisites are linked as their creates succeed; links to objects only a branch holds name the branch, and abandoning its run gives them back; migration 00010 on both engines. `history` lists the writes, and `run show` each operation's result.

- **24. `feat(sync): follow a run's branch, and create branches`.** Done in #55.
  - With `netbox.branching` on, every command that connects to NetBox and acts on TrueUp's records first follows the branches TrueUp ran in or created, recorded in a table of their own; migration 00011 on both engines. A branch merged, archived (which only a merged branch can be) or gone has each link only it held decided by main, read by the links' IDs: one whose object main holds serves every target, so the objects created in the branch stay managed in main with the same IDs, and the rest are given back, as abandoning its run gives them back. Its open run is finished if it was merged, and abandoned otherwise, and its comparisons removed. A revert is recorded, and moves no links. A branch recorded deleted that a plan finds in NetBox again is open again, since NetBox hides a branch the token can't view as if it were deleted. What can't be followed is a warning, and `netbox branches` exits 5 for it ([ADR 0042](adr/0042-follow-a-runs-branch-and-create-branches.md)).
  - Branching and branch management are two features: `netbox.manage_branches`, off by default, lets `netbox branches create NAME` create a branch and wait until it is ready, so that a moderator creates branches and workers use them. The create is recorded before it is sent, never retried, and settled by the branch's name and owner. TrueUp never deletes a branch: people do, in NetBox (maintainer, 2026-12-15). Audited.

- **25. `feat(netbox): export the permissions TrueUp's token needs`.** Done in #56.
  - `permissions export` writes the NetBox permissions TrueUp's token needs, from the specs and the settings, as a file NetBox imports: view on what TrueUp reads, add and change on what it writes, netbox-branching's view where branches are used, and its add where branch management is on, never its delete nor NetBox Changes' bypass. A user with only those passes `netbox check` and applies a plan.

- **26. `test(sync): create device types as NetBox's own import does`.** Done in #59.
  - `TestCreateParity` imports the test library (or a sample of the whole library) through NetBox's own YAML import into one NetBox, and imports, plans and applies the same files with TrueUp into a second NetBox. It matches each device type and manufacturer by NetBox's uniqueness rules, compares every field the specs describe, defaults included, and reports each difference; differences on an explicit allowlist pass, any other fails. A change to a default field in TrueUp's object is reported.
  - The test library passes (20 device types, 18 manufacturers, 160 component templates, 4 port mappings), and the 400-device-type sample passes (400 device types, 127 manufacturers, 4,812 component templates, 113 port mappings).
  - No new dependency.

## Milestone 3: web UI

From the browser, browse and search sources and objects, each page in under a second, reading the database. Each object's page compares every source's definition and NetBox's object side by side, with a live edit area compared against them as you type, showing each colour as a swatch beside its value. Import, choose the primary definition, pick a run's branch from NetBox's list, and review and apply plans. Sign in with local accounts, OpenID Connect, SAML, trusted proxy headers or SCIM; built-in and custom roles; light, dark and NetBox themes; settings from the database or the environment; HTTPS, mTLS and trusted proxies. The audit log is in the UI.

### Scope

- **In:** a server-rendered web UI on `net/http`, templ, htmx and CodeMirror 6, with a dark left side navigation, built-in light, dark and NetBox themes, embedded assets, security headers, CSRF protection, request limits, rate limits and graceful shutdown; HTTPS directly or behind an upstream reverse proxy (the default), mTLS between the proxy and TrueUp, and trusted-proxy handling for forwarded headers and client addresses; local accounts with argon2id, sessions in the database, OpenID Connect, SAML, opt-in proxy authentication from trusted proxies, and SCIM 2.0 provisioning; built-in roles (Viewer, Operator, Approver, Administrator) and custom roles, role grants to users and groups, group-to-role mappings, local sign-in enable/disable, and user deletion; runtime settings in the database or the environment, with the environment overriding the database, encrypted secrets in the database with a master key from the environment or a file, a settings page, and source, NetBox and authentication settings editable in the UI; background jobs for fetch/load/compare/plan/apply with job state in the database and an in-process worker; pages for sign-in, sources, find, device types, manufacturers, an object, plans, runs, history, activity, settings, and users and roles; UI actions for fetch now, add/edit/remove source, import (single and bulk), choose primary, unlink, start/finish/abandon run, pick a branch, create a branch when `netbox.manage_branches` is on, build plan, review/approve/apply plan, recover an interrupted apply, and manage users, roles, group mappings and SCIM providers; audit events for UI actions with actor kind `web_user`, through `web`, the authentication method and the client address, audit log filters by person, object, time, action, source, run, plan and change reference, and each object's page showing its own events; a live edit area with CodeMirror 6, htmx debounced validation and comparison as you type, the same parsing limits and validation as source files, rate limited, ephemeral in M3; tests with `httptest`, both store engines, fake OIDC, SAML, proxy and SCIM providers, Playwright end-to-end tests, and performance tests with the whole library loaded; and docs for the UI, configuration, architecture, ADRs, README, AGENTS.md and roadmap.
- **Out:** overrides functionality and saving live edits (M5), though the Overrides navigation item and panel are present but disabled with the tooltip "For M5"; scoped permissions (source, object type, selection), approval policies and separation of duties (M4); custom theming (later); schedules, webhooks, job leases and high availability (M6, M7); export YAML to a writable source (M10); earlier snapshots, since TrueUp keeps only the latest snapshot, so the mockup's "Earlier snapshots" link is not supported; inventory item templates ([ADR 0028](adr/0028-no-inventory-item-templates.md)); and deletes of orphaned objects or components.

### Done when

- `netbox-trueup-ai serve` starts, serves the side-navigation UI with light, dark and NetBox themes, and every page renders in under a second with the whole devicetype-library loaded, measured.
- Local account, OIDC, SAML and trusted-proxy sign-in work; SCIM provisions and deprovisions users and groups; roles (built-in and custom) are enforced in every handler; failed sign-ins are audited; proxy headers are trusted only from configured trusted proxies.
- Settings can come from the database or the environment, with the environment overriding the database; secrets are encrypted at rest, never displayed and write-only in the UI; sources, NetBox and authentication settings are editable in the UI.
- HTTPS works directly and behind a reverse proxy; mTLS between the proxy and TrueUp works; trusted-proxy client addresses are resolved correctly.
- Sources page shows fetch and load state, problems and can fetch now; Find and object lists search and filter across sources; the object page shows side-by-side columns, a lazy NetBox column and the disabled Overrides placeholder; live edit validates and compares as you type; import, primary choice and unlink work; runs, plans and apply work against the disposable NetBox with stock and branching profiles; the audit log shows UI actions with the client address.
- Security: strict CSP with no inline scripts, CSRF protection, `Secure`, `HttpOnly` and `SameSite` cookies, rate limits, request size limits, YAML limits, secrets never displayed, role checks and audit.
- `make check`, `make test-integration` with `NETBOX_PROFILE=stock` and `NETBOX_PROFILE=branching`, the Playwright suite and the performance tests pass in CI.
- Docs updated: usage, configuration, architecture, ADRs, README, AGENTS.md and roadmap.

### Steps

```mermaid
flowchart LR
    s27[27 Plan M3] --> s28[28 Web shell and themes]
    s28 --> s29[29 HTTPS, mTLS, trusted proxies]
    s28 --> s30[30 Local accounts, sessions, built-in roles]
    s30 --> s31[31 Custom roles and user management]
    s30 --> s32[32 OIDC sign-in]
    s30 --> s33[33 SAML sign-in]
    s30 --> s34[34 Proxy authentication]
    s30 --> s35[35 SCIM provisioning]
    s30 --> s36[36 Runtime settings and secrets]
    s31 --> s36
    s29 --> s34
    s36 --> s37[37 Jobs]
    s36 --> s38[38 Sources page]
    s37 --> s38
    s38 --> s39[39 Search and object lists]
    s39 --> s40[40 Object page]
    s40 --> s41[41 Live edit]
    s40 --> s42[42 Import, primary, unlink]
    s37 --> s43[43 Runs, plans, apply, history]
    s42 --> s43
    s30 --> s44[44 Audit log page]
    s43 --> s44
    s41 --> s45[45 E2E, performance, docs]
    s43 --> s45
    s44 --> s45
```

Steps not connected in the graph can run in parallel. Each step updates the docs it affects, and adds dependencies to [tooling.md](tooling.md) with the reason in its PR description.

- **27. `docs(roadmap): plan milestone 3`.** Done in #64.
  - This plan, the architecture and tooling updates, [ADR 0045](adr/0045-web-ui-side-navigation-and-themes.md) for the Style A side-navigation UI and built-in themes, and [ADR 0046](adr/0046-sign-in-methods-and-proxy-authentication.md) for local, OIDC, SAML, proxy and SCIM sign-in, amending ADR 0015 for opt-in proxy authentication.
  - The maintainer's answers are recorded in [docs/handoff/decisions/m3-plan-decisions.md](handoff/decisions/m3-plan-decisions.md).

- **28. `feat(web): serve the UI shell with side navigation and built-in themes`.** Done in #65.
  - `serve` command, configuration (`web.listen`, `web.base_url`, timeouts, `web.max_request_size`, `web.theme`), embedded assets, templ and esbuild generation, the dark left sidebar, subhead and container, and the light, dark and NetBox themes with a theme switcher.
  - Security headers with a strict Content Security Policy and no inline scripts, `net/http` cross-origin protection, request size limits, rate limits, `/healthz`, a setup page and graceful shutdown.
  - The shell serves `/`, `/healthz`, `/theme` and the embedded assets; `web.base_url` supports a path prefix; the rate limiter is in-process (M6 moves it to shared state); `serve` drains HTTP for 15 seconds, stops the job worker (step 37) and closes the store. No data routes before step 30.

- **29. `feat(web): support HTTPS, mTLS and trusted proxies`.** Done in #68.
  - `web.tls.enabled` (default false, upstream reverse proxy), `web.tls.cert_file`, `web.tls.key_file`, `web.tls.client_ca_file` for mTLS, `web.tls.min_version` and `web.trusted_proxies`.
  - `X-Forwarded-For` and `X-Forwarded-Proto` are trusted only from configured trusted proxies; the client address is resolved from the rightmost untrusted address; HSTS and Secure cookies follow `web.base_url` and the resolved scheme.
  - [ADR 0050](adr/0050-https-mtls-and-trusted-proxies.md): HTTPS, mTLS and trusted proxies.

- **30. `feat(auth): local accounts, sessions and built-in roles`.** Done in #69.
  - `internal/auth` and `internal/policy`: argon2id local accounts, our own session table by default, built-in roles (Viewer, Operator, Approver, Administrator), role grants with scope "everything", and authorization checks in every handler.
  - Sign-in and sign-out pages, session rotation, idle and absolute expiry, revocation, `Secure`, `HttpOnly` and `SameSite=Lax` cookies, and safe local redirects.
  - CLI `user create --admin`, `user passwd`, `user list`, `user disable` and `user delete`; `auth.local.enabled` (default true); `serve` refuses to start if no authentication method is enabled; deleting the last enabled administrator is refused unless another authentication method is enabled.
  - Audit actor kind `web_user`, through `web`, the authentication method and the client address; sign-ins, failed sign-ins, sign-outs, user changes and role changes are audited.
  - ADR 0047 (to be written): sessions and the OpenID Connect library, closing the scs spike.

- **31. `feat(auth): add custom roles and user and role management`.**
  - `roles`, `role_grants` and `group_role_mappings` tables on both engines; built-in roles seeded; custom roles with any subset of actions; role grants to users and groups; group mappings to any role.
  - Users and Roles page: users (local and external), status, roles and last sign-in; create a local user when local sign-in is enabled; disable and delete users; roles list and editor; group mappings; SCIM providers and tokens.
  - ADR 0049 (to be written): custom roles and permissions.

- **32. `feat(auth): sign in with OpenID Connect`.** Done in #73.
  - `auth.oidc.*` settings; authorization code flow with PKCE, state and nonce, ID token signature, issuer, audience, expiry and nonce checks; group claims mapped to built-in and custom roles; just-in-time provisioning; local fallback; audit.
  - Migration 00014 adds OIDC identity columns on `users`, widens `groups.source` to `oidc` and adds `user_groups`; the last-administrator guard follows group mappings through revokes, group changes and role updates.
  - Tests with a fake OIDC provider in `internal/auth/oidctest`; 45 mutations, all killed.

- **33. `feat(auth): sign in with SAML`.**
  - Spike and ADR 0052 (to be written): compare maintained SAML libraries, check XML signature wrapping defenses, replay protection and test support.
  - `auth.saml.*` settings; SP-initiated sign-in; signed assertions required; audience, recipient, validity window and issuer checked; assertion IDs remembered against replay; metadata endpoint; attribute and group mapping; just-in-time provisioning; audit.
  - Tests with a fake SAML identity provider.

- **34. `feat(auth): authenticate through a trusted proxy`.**
  - `auth.proxy.enabled` (default false), configurable user, email, name and groups headers; identity headers trusted only from configured trusted proxies, authenticated by mTLS client certificate or trusted CIDR; refuse to enable proxy authentication when neither is configured.
  - Just-in-time provisioning, group mapping, session creation, audit, and tests for trusted and untrusted sources.

- **35. `feat(auth): provision users and groups with SCIM`.**
  - Spike and ADR 0053 (to be written): compare a SCIM library with a small implementation of our own.
  - SCIM 2.0 Users, Groups, ServiceProviderConfig, Schemas and ResourceTypes endpoints; a bearer token per provider that only reaches the SCIM endpoints; create, update, patch, delete, list and filter; deprovisioning ends sessions immediately; group mapping; audit.

- **36. `feat(config): store runtime settings and secrets in the database`.**
  - `runtime_settings` and encrypted secrets on both engines; the database layer between the file and defaults, keeping ADR 0012's order so the environment overrides the database; `config show` shows the origin and marks overridden settings read-only.
  - Secrets encrypted at rest with AES-GCM using a master key from `TRUEUP_SECRET_KEY` or `secret_key_file`; without a master key, secrets come only from the environment or a file; secrets are never displayed and are write-only in the UI.
  - Settings page with sections for general, NetBox, sources, authentication (local, OIDC, SAML, proxy, SCIM), web/TLS/trusted proxies and theme; test buttons; sources, NetBox and authentication settings editable; declared settings read-only with their origin.
  - ADR 0048 (to be written): runtime settings and secrets in the database.

- **37. `feat(web): run fetches, loads, comparisons, plans and applies as jobs`.**
  - `jobs` table on both engines and an in-process worker in `serve`; job kinds `source.fetch`, `compare`, `plan`, `apply` and `branch.create`; jobs run with the actor who enqueued them; apply uses the apply lock and recovery; jobs left running on restart are marked failed, apart from apply recovery.
  - Job status partial with htmx polling; source loading state; Fetch now, Compare now, Build plan and Apply enqueue jobs. CLI commands stay synchronous. M6 replaces this with River and leases.

- **38. `feat(web): browse sources`.**
  - Sources list and detail pages with latest fetch and load, health, version, definition count, problems, skipped files, connection and limits; Fetch now, Add/Edit/Remove source, Test NetBox connection, and a link to Find filtered by source.
  - Store queries for source summaries, snapshot files and problems on both engines; source list and detail under a second with the whole library.

- **39. `feat(web): search definitions and list objects`.**
  - Find page searching manufacturer, model and part number across enabled sources, with source filters, source chips and NetBox state.
  - Device Types and Manufacturers pages built from definitions grouped by type and identity and merged comparisons via `compare.Objects`, with outcome and source filters, pagination and counts; stale comparisons shown as stale and re-compared with a job.
  - Home page with counts of sources, objects by outcome, open runs and recent activity; cross-source search and object list queries on both engines; search and lists under a second with the whole library.

- **40. `feat(web): show an object side by side`.**
  - Object page with header, outcome badge, link and primary, actions, side-by-side columns for each source definition, NetBox (lazy-loaded live read), live edit and desired object (primary in M3), component groups, and difference, match and unmanaged styling.
  - Colour swatches beside colour values; sync history; the Overrides navigation item and panel disabled with the tooltip "For M5"; page under a second before the NetBox column loads.

- **41. `feat(web): edit YAML live and compare as you type`.**
  - CodeMirror 6 YAML editor bundled with esbuild and embedded, with the editor theme following the selected theme; htmx debounced POST to the live-edit endpoint; the same parsing limits and validation as source files; comparison against the columns; rate limits and request size limits; no saving in M3.
  - ADR 0051 (to be written): YAML editor and diff view, closing the CodeMirror spike.

- **42. `feat(web): import objects and choose primaries`.**
  - Import (single and bulk, including manufacturer and model selections and the `--existing` and `--all` equivalents), Choose primary (another source's definition or NetBox) and Unlink, calling the existing `internal/sync` logic with the web actor.
  - Role checks, CSRF, confirmation for unlink, audit, and tests against the disposable NetBox.

- **43. `feat(web): review and apply plans`.**
  - Runs page: list runs, target (main or branch), state and plans; start a run by picking a target from NetBox's list; finish or abandon; create a branch when `netbox.manage_branches` is on.
  - Plans page: list plans, review operations, before and after values, change reference, sources and versions, warnings and blocked objects; build plan with an optional change reference; approve and apply; apply progress and results; recover an interrupted apply; stale plan handling.
  - History page: writes with plan, object, result, request ID and times; role checks and audit; tests against the disposable NetBox with stock and branching profiles.

- **44. `feat(web): show the audit log`.**
  - Activity page with filters by person, object type and identity, time range, action, source, run, plan and change reference, pagination and newest first; object, run and plan pages show their own events.
  - Audit model gains `web_user`, through `web`, the authentication method and the client address; object filters and pagination on both engines.

- **45. `test(web): end-to-end and performance tests, and docs`.**
  - Playwright suite for sign-in (local, fake OIDC, fake SAML, proxy), search, object page, live edit, import, plan, apply, audit, users and roles, settings and themes, run in CI.
  - Performance tests and benchmarks with the whole library loaded; basic accessibility checks; final docs updates, including the web UI guide, configuration, architecture, README, AGENTS.md, roadmap and the M4 handoff.

## Later milestones

Proposed order, to be refined as each milestone is planned.

- **M4, access and change management.** Permissions scoped to sources, object types and selections; approval policies, off by default, with separation of duties and required change references; custom theming ([ADR 0016](adr/0016-permissions-and-approval-policies.md)).
- **M5, overrides and injected values.** Tick Override on any field to take it from another source, from NetBox, or from the live edit, and save live edits as overrides. Rules that inject values across many objects.
- **M6, server operations.** Schedules, high availability with leader election, metrics for Prometheus and OpenTelemetry, traces, and running as a systemd unit or Windows service.
- **M7, events and integrations.** Inbound webhooks from Git hosts and NetBox that trigger fetches and comparisons, outbound webhooks when something syncs, and streaming the audit log to log pipelines, OpenTelemetry or a SIEM.
- **M8, more object types.** Module types and module type profiles, module bay types, rack types, and device type and module images, all from devicetype-library.
- **M9, more source kinds.** HTTP and local file sources, then other kinds as they are needed.
- **M10, beyond the library.** A format for other NetBox objects, and exporting NetBox objects to a writable Git source.
- **Further out.** Carrying device type and module type changes to devices and modules that already exist, which NetBox itself never does. Writing to NetBox with each user's own token, so NetBox attributes changes to them. Checking change references against the organization's change management system.

Release and packaging (release-please, GoReleaser, container image, Helm chart, dev container) is a separate track, done before the first release. When to make that release is the maintainer's call.

## Backlog outside the milestones

- Report upstream, if the maintainer chooses, that NetBox 4.7.2 refuses a front port's `PATCH` whose `rear_ports` holds a mapping the port already has, since DRF's `UniqueTogetherValidator` checks every stored mapping ([ADR 0040](adr/0040-plan-in-runs-against-main-or-a-branch.md)). If NetBox fixes it, plans can set mappings in one update.
- Report upstream, if the maintainer chooses, two findings of step 23 against NetBox 4.7.2 ([ADR 0041](adr/0041-apply-plans-once-and-recover-by-reading-netbox.md)): a front port's mapping changes are recorded in the changelog without the request's `changelog_message`, since `reconcile_port_mappings` creates and deletes the mappings directly, and a `PATCH` of `rear_ports` alone leaves no entry for the front port at all; and `GET /api/core/object-changes/` answers 500 (`SerializerNotFound` for `dcim.PortTemplateMapping`) for a page that holds a change to a mapping that still exists.
- Rules that span fields, in the specs: NetBox refuses a child device type with a height, a device type that stops being a parent while it has device bay templates, and a device bay template on one that isn't a parent (`DeviceType.clean`, `DeviceBayTemplate.clean`). The format would make such files invalid, since NetBox's own import refuses them, and `plan` would block such writes, rather than NetBox refusing them when a plan is applied.
- A protected main in the test NetBox. Find out how deployments refuse writes to main made outside a branch (NetBox Changes, an edition's netbox-branching, or something else, since public netbox-branching 1.2.4 has no such setting) and what NetBox answers, then refuse such writes in the `branching` profile for tests that ask for it, and test step 23's error for a write to main that NetBox refuses against it ([ADR 0035](adr/0035-test-against-netbox-with-and-without-branching.md)).

- Repository settings: turn off the Wiki and Projects tabs, and restrict which Actions may run.
