# step7-postgres-decisions

> Maintainer's answers for roadmap step 7 (PostgreSQL store, branch feat/postgres-store), given 2026-10-26

Answers the maintainer gave on 2026-10-26 for roadmap step 7 (`feat(store): add PostgreSQL`, branch `feat/postgres-store`, PR probably #10):

1. **TLS:** libpq's default, `sslmode=prefer` (pgx's default), chosen over my recommended verify-full. No `database.ca_bundle` setting; the URL's libpq parameters (sslmode, sslrootcert, ...) decide. Document that prefer verifies nothing and recommend verify-full.
2. **Ownership:** a schema of its own, `netbox_trueup_ai`, fixed name. TrueUp creates it if missing (or a DBA creates it AUTHORIZATION TrueUp's role); search_path pinned to it on every connection; migration 00001 marks it with a COMMENT; a schema of that name with tables but no mark is refused before changing anything.
3. **Locks:** two-int advisory keys (1414681936 = "TRUP", 1) shared/exclusive lock and (1414681936, 2) gate, documented. Held on a dedicated connection for the store's lifetime. Follow-up answer: each pooled connection holds a THIRD key (1414681936, 3) shared (try, never waits) and checks the schema version when it connects; a migration takes key 3 exclusively only after key 1. (Key 1 for pooled connections broke: PostgreSQL queues a new shared request behind a waiting exclusive one, so a try fails while a migration waits.) PgBouncer session mode only; transaction/statement mode documented as unsupported, no detection.
4. **Versions:** support PostgreSQL 15 and later; test 16 only for now (image 16.14-alpine3.24, since 16.15 was too new). More versions once a working system exists.
5. **Settings:** none new. pgxpool defaults, tunable by pgx URL params (pool_max_conns, ...). TrueUp pins search_path and defaults connect_timeout to 10 s unless the URL sets it.
6. **CI:** PostgreSQL storage tests run in the existing "Integration tests" job via `make test-integration`; no new job.

7. **Deployment model** (2026-10-28): self-hosted, not SaaS (see [[deployment-model]]). The /security-review schema-squatting finding (7/10) had to be fixed before merge: TrueUp's role must own the schema and every object in it, no other role may hold CREATE on it, and it's checked from a `search_path=pg_catalog` lock connection.

State at 2026-10-28: PR #10 is open with 5 signed commits (eabc5e0 feat, 42186ba, 8b596bc, 24897ad, 0eba9b7 fixes). The third /code-review round's fixes (0eba9b7) haven't had a review round of their own. Goose key 4 has a custom `gooseLocker` that checks the lock connection's backend PID.

Versions: pgx v5.11.0 (2026-09-07), the floor goose v3.29.0 sets; new indirect pgpassfile v1.0.0, pgservicefile 2024-06-06, puddle v2.2.3 (2026-10-05), x/text v0.43.0 (2026-10-09); nothing raised.

Related: [[step6-store-decisions]], [[agent-environment-gotchas]], [[project-ground-rules]].
