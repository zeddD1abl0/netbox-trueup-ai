-- name: GetOpenRun :one
-- Reads a target's open run: of a NetBox, in main for '', or in the branch
-- with the schema ID given.
SELECT id, netbox_url, branch_schema_id, branch_id, branch_name, state, started_at, ended_at
FROM runs
WHERE netbox_url = ? AND coalesce(branch_schema_id, '') = ? AND state = 'open';

-- name: InsertRun :one
INSERT INTO runs (netbox_url, branch_schema_id, branch_id, branch_name, state, started_at)
VALUES (?, ?, ?, ?, 'open', ?)
RETURNING id;

-- name: RenameRunBranch :exec
-- Records a run's branch's NetBox ID and name as a plan read them.
UPDATE runs SET branch_id = ?, branch_name = ? WHERE id = ?;

-- name: EndRun :execrows
-- Finishes or abandons a run, if it is open.
UPDATE runs SET state = ?, ended_at = ? WHERE id = ? AND state = 'open';

-- name: GetRun :one
SELECT id, netbox_url, branch_schema_id, branch_id, branch_name, state, started_at, ended_at
FROM runs
WHERE id = ?;

-- name: ListRuns :many
-- Lists runs, open ones first, then the latest.
SELECT id, netbox_url, branch_schema_id, branch_id, branch_name, state, started_at, ended_at
FROM runs
ORDER BY state = 'open' DESC, id DESC;

-- name: ListOpenRunsByBranchName :many
-- Lists a NetBox's open runs in branches of a name, as their latest plans
-- read it.
SELECT id, netbox_url, branch_schema_id, branch_id, branch_name, state, started_at, ended_at
FROM runs
WHERE netbox_url = ? AND branch_name = ? AND state = 'open'
ORDER BY id;

-- name: InsertPlan :one
INSERT INTO plans (run_id, state, change_ref, built_at, netbox_version, release, scope, counts, report)
VALUES (?, 'ready', ?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: EndReadyPlan :many
-- Ends a run's ready plan, if it has one: superseded, closed or abandoned.
UPDATE plans SET state = ? WHERE run_id = ? AND state = 'ready'
RETURNING id;

-- name: GetPlan :one
SELECT
    id, run_id, state, change_ref, built_at, netbox_version, release, scope, counts, report,
    apply_started_at, apply_event_id, apply_ended_at, stop_reason, stopped_at, stop_error
FROM plans
WHERE id = ?;

-- name: ListPlans :many
-- Lists every plan, by run, without what each holds.
SELECT id, run_id, state, change_ref, built_at
FROM plans
ORDER BY run_id, id;

-- name: DeletePlanOperations :exec
DELETE FROM plan_operations WHERE plan_id = ?;

-- name: DeletePlanFiles :exec
DELETE FROM plan_files WHERE plan_id = ?;

-- name: InsertPlanSource :exec
INSERT INTO plan_sources (plan_id, source, version, load_version, reader, settings, loaded_at)
VALUES (?, ?, ?, ?, ?, ?, ?);

-- name: ListPlanSources :many
SELECT source, version, load_version, reader, settings, loaded_at
FROM plan_sources
WHERE plan_id = ?
ORDER BY source;

-- name: ListPlanFiles :many
SELECT source, path, digest
FROM plan_files
WHERE plan_id = ?
ORDER BY source, path;

-- name: ListPlanOperations :many
SELECT
    plan_id, seq, kind, object_type, object, path, netbox_id, link_id, new_link, etag, etag_from, body, changes, source, file,
    result, event_id, started_at, done_at, written_id, request_id, error
FROM plan_operations
WHERE plan_id = ?
ORDER BY seq;

-- name: InsertPlanFile :exec
INSERT INTO plan_files (plan_id, source, path, digest) VALUES (?, ?, ?, ?);

-- name: InsertPlanOperation :exec
INSERT INTO plan_operations (
    plan_id, seq, kind, object_type, object, path, netbox_id, link_id,
    new_link, etag, etag_from, body, changes, source, file
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: ListApplyingPlans :many
-- Lists a NetBox's plans being applied, or whose apply was interrupted.
SELECT p.id, p.run_id
FROM plans AS p
JOIN runs AS r ON r.id = p.run_id
WHERE r.netbox_url = ? AND p.state = 'applying'
ORDER BY p.id;

-- name: StartApply :execrows
-- Marks a ready plan as being applied.
UPDATE plans SET state = 'applying', apply_started_at = ?, apply_event_id = ?
WHERE id = ? AND state = 'ready';

-- name: EndApply :execrows
-- Ends a plan's apply.
UPDATE plans SET
    state = ?, apply_ended_at = ?, stop_reason = ?, stopped_at = ?, stop_error = ?
WHERE id = ? AND state = 'applying';

-- name: GetPlanOperation :one
SELECT
    plan_id, seq, kind, object_type, object, path, netbox_id, link_id, new_link, etag, etag_from, body, changes, source, file,
    result, event_id, started_at, done_at, written_id, request_id, error
FROM plan_operations
WHERE plan_id = ? AND seq = ?;

-- name: StartOperation :execrows
-- Records an operation's write as started, if it wasn't reached.
UPDATE plan_operations SET result = 'started', event_id = ?, started_at = ?
WHERE plan_id = ? AND seq = ? AND result IS NULL;

-- name: FinishOperation :execrows
-- Records an operation's result, if it was started or not reached.
UPDATE plan_operations SET result = ?, done_at = ?, written_id = ?, request_id = ?, error = ?
WHERE plan_id = ? AND seq = ? AND (result IS NULL OR result = 'started');

-- name: ListWrites :many
-- Lists the operations reached of every plan applied, with their plans and
-- runs, the latest first, up to max of them, or all for -1. A null filter
-- matches any.
SELECT
    o.plan_id, o.seq, o.kind, o.object_type, o.object, o.path, o.netbox_id, o.link_id,
    o.new_link, o.etag, o.etag_from, o.changes, o.source, o.file,
    o.result, o.event_id, o.started_at, o.done_at, o.written_id, o.request_id, o.error,
    p.state AS plan_state, p.change_ref,
    r.id AS run_id, r.netbox_url, r.branch_schema_id, r.branch_id, r.branch_name, r.state AS run_state,
    r.started_at AS run_started_at, r.ended_at AS run_ended_at
FROM plan_operations AS o
JOIN plans AS p ON p.id = o.plan_id
JOIN runs AS r ON r.id = p.run_id
WHERE
    o.result IS NOT NULL
    AND (sqlc.narg(run_id) IS NULL OR r.id = sqlc.narg(run_id))
    AND (sqlc.narg(plan_id) IS NULL OR p.id = sqlc.narg(plan_id))
    AND (sqlc.narg(change_ref) IS NULL OR p.change_ref = sqlc.narg(change_ref))
    AND (sqlc.narg(since) IS NULL OR coalesce(o.started_at, o.done_at) >= sqlc.narg(since))
    AND (sqlc.narg(until) IS NULL OR coalesce(o.started_at, o.done_at) < sqlc.narg(until))
ORDER BY coalesce(o.started_at, o.done_at) DESC, o.plan_id DESC, o.seq DESC
LIMIT sqlc.arg(max);

-- name: CountStartedOperations :one
-- Counts a plan's operations whose writes were started, and whose results
-- aren't recorded.
SELECT count(*) FROM plan_operations WHERE plan_id = ? AND result = 'started';
