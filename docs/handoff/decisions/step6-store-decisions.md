# step6-store-decisions

> Maintainer's answers for roadmap step 6 (SQLite store, PR on feat/sqlite-store), given 2026-10-26

Answers the maintainer gave on 2026-10-26 for roadmap step 6 (`feat(store): set up SQLite with migrations and generated queries`, branch `feat/sqlite-store`):

1. Default SQLite file `<data_dir>/netbox-trueup-ai.db` (not trueup.db). A `sqlite:` URL must name an absolute path (`sqlite:///srv/x.db`, `sqlite:/srv/x.db`); host, user, query or fragment is a config error.
2. Commands that use the database open it and apply pending migrations under the lock; `migrate` does it explicitly. version, config show, netbox check never touch it. Newer schema refused everywhere (exit 1).
3. Failed fetches recorded (attempt time + error on the source row, previous snapshot kept). `source fetch` deletes rows of sources no longer configured, like the cache prune.
4. `migrate` is up only: no down migrations, no dry run. Exit 0/1/3. JSON {engine, location, version_before, version, applied:[{version,name}]}.
5. PostgreSQL URL before step 7: configuration error, exit 3, for commands that need the DB only.
6. Generated-code check: `make generate` + `make generate-check` (in `make check`), as a new step in the existing "Lint and scan" CI job.
7. Layout: engines as subpackages. `internal/store` (interface, records), `internal/store/storetest` (shared suite), `internal/store/engine` (Open/Migrate by URL), `internal/store/sqlite` (migrations/, queries/, sqlitedb/ generated). cmd imports store and store/engine only.
8. SQLite migration lock: OS file lock on `<db file>-lock` (flock / LockFileEx via golang.org/x/sys, now direct), wait up to 2 minutes.

9. After silent-failure-hunter review: fetches of one source are serialized by a per-source file lock held from fetch to DB record (second waits up to fetch_timeout); the start-time guard on records is dropped.
10. Every process holds a shared lock on `<db>-lock` while the database is open; migrations take it exclusively (wait 2 min, then fail "another TrueUp process is using the database").

Versions chosen: modernc.org/sqlite v1.60.1 (v1.61.0 too new), goose v3.29.0, sqlc 1.31.1 via mise aqua. goose raises test-only modules via MVS (moby client 0.5.0→0.6.2, otel 1.47, compress 1.20.1, ...), all ≥15 days old; run `make test-integration` once because of that.

Related: [[project-ground-rules]], [[agent-environment-gotchas]].
