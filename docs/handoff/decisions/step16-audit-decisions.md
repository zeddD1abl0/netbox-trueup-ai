# step16-audit-decisions

> Maintainer accepted step 16's audit log design (2026-11-23): what's audited, CLI actor by UID, append-only audit_events, same transaction, audit command, ADR 0034

Accepted 2026-11-23 for roadmap step 16 `feat(audit): keep an append-only audit log`, without changes.
Full draft: `.cache/m2/decisions.md`, "Decision 3".

1. Audited: what changes what TrueUp manages, what NetBox holds, or what sources it reads. Step 16:
   source added, reconfigured (kind, URL, ref), new version, removed. Later: imports, links, unlinks,
   primaries (19); runs and plans (22); applies, writes started/completed, recoveries (23); branches
   created, merged as seen, deleted (24). Not: same-version or failed fetches, loads, compares, lists,
   migrations; refused actions that changed nothing.
2. Actor: OS user by the process's real UID via `user.LookupId`, never `$USER` (release builds are
   CGO_ENABLED=0, where `user.Current()` falls back to `$USER`); UID alone if no entry; Windows account and
   SID; host name; under sudo as root, `SUDO_USER` recorded as "via sudo from". `through` = cli.
3. Migration 00005, `audit_events`: id (order), occurred_at, actor_kind/actor/actor_id/host/sudo_user,
   through/client_address, action, result (succeeded/failed/started), completes, error, source,
   object_type, object, netbox_url, netbox_id, details JSON; plus the branch a NetBox event is in (added
   since the plan put branches at the core). No FKs; triggers refuse UPDATE and DELETE on both engines;
   start and result of a write are two rows; plan columns come with step 22; indexes occurred_at,
   (actor,id), (source,id), (object_type,netbox_id,id); no retention in M2.
4. Same transaction: RecordFetch and RemoveSources take the actor and write their events in their own
   tx; RecordEvents for events with no TrueUp change. `internal/audit` holds actor, action names, text
   rendering; store imports it.
5. `audit [--since T] [--until T] [--actor] [--action]... [--source] [--limit N] [-o json]`; T = RFC 3339
   or duration back (`7d` allowed); latest 100 by default, oldest first, `--limit 0` all; JSON
   `{"events": [...], "more": bool}`; exit 0/1/2/3; not itself audited.
6. No NetBox parity work in this step.
7. Tests: storage suite both engines (filters, order, triggers, rollback, concurrency, migration,
   TestMigratePostgreSQL lists), actor unit tests, cmd tests per source event, fuzz TIME parser and
   escaping, mutations (`mutate16.py`).
8. Cost: `audit` < 1 s at 1,000,000 events on both engines; bytes per event measured.
9. Docs: ADR 0034 (0033 is the planning PR's), architecture, usage.md, AGENTS.md layout, roadmap.

**Later answers (2026-11-25):** the maintainer chose to have `CommandLineActor` take the command's context, its
lookups on a goroutine abandoned when ctx ends (one Ctrl-C stops a command), rather than an AGENTS.md exception.
Further deviations taken in review and flagged in PR #36: actor fails closed on unreadable user database or
host name; nine indexes; schema CHECKs on details (JSON object) and finite times; times after year 9999 refused;
`source.added` records `resolved_ref`.

**State (2026-11-26):** done. PR #36 merged 2026-11-25 01:30 UTC as 6e3256e (seven review rounds, 72
mutations killed); the SQLite checkOwner race fix, PR #35, merged just before it (94d0d46).

**How to apply:** follow these; flag deviations in the PR and `.cache/m2/state.md`. Related:
[[m2-plan-decisions]], [[agent-environment-gotchas]].
