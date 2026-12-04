-- name: GetOpenRun :one
-- Reads a target's open run: of a NetBox, in main for '', or in the branch
-- with the schema ID given.
SELECT id, netbox_url, branch_schema_id, branch_id, branch_name, state, started_at, ended_at
FROM runs
WHERE netbox_url = $1 AND coalesce(branch_schema_id, '') = $2 AND state = 'open';

-- name: InsertRun :one
INSERT INTO runs (netbox_url, branch_schema_id, branch_id, branch_name, state, started_at)
VALUES ($1, $2, $3, $4, 'open', $5)
RETURNING id;

-- name: RenameRunBranch :exec
-- Records a run's branch's NetBox ID and name as a plan read them.
UPDATE runs SET branch_id = $1, branch_name = $2 WHERE id = $3;

-- name: EndRun :execrows
-- Finishes or abandons a run, if it is open.
UPDATE runs SET state = $1, ended_at = $2 WHERE id = $3 AND state = 'open';

-- name: GetRun :one
SELECT id, netbox_url, branch_schema_id, branch_id, branch_name, state, started_at, ended_at
FROM runs
WHERE id = $1;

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
WHERE netbox_url = $1 AND branch_name = $2 AND state = 'open'
ORDER BY id;

-- name: InsertPlan :one
INSERT INTO plans (run_id, state, change_ref, built_at, netbox_version, release, scope, counts, report)
VALUES ($1, 'ready', $2, $3, $4, $5, $6, $7, $8)
RETURNING id;

-- name: EndReadyPlan :many
-- Ends a run's ready plan, if it has one: superseded, closed or abandoned.
UPDATE plans SET state = $1 WHERE run_id = $2 AND state = 'ready'
RETURNING id;

-- name: GetPlan :one
SELECT id, run_id, state, change_ref, built_at, netbox_version, release, scope, counts, report
FROM plans
WHERE id = $1;

-- name: ListPlans :many
-- Lists every plan, by run, without what each holds.
SELECT id, run_id, state, change_ref, built_at
FROM plans
ORDER BY run_id, id;

-- name: DeletePlanOperations :exec
DELETE FROM plan_operations WHERE plan_id = $1;

-- name: DeletePlanFiles :exec
DELETE FROM plan_files WHERE plan_id = $1;

-- name: InsertPlanSource :exec
INSERT INTO plan_sources (plan_id, source, version, load_version, reader, settings, loaded_at)
VALUES ($1, $2, $3, $4, $5, $6, $7);

-- name: ListPlanSources :many
SELECT source, version, load_version, reader, settings, loaded_at
FROM plan_sources
WHERE plan_id = $1
ORDER BY source;

-- name: ListPlanFiles :many
SELECT source, path, digest
FROM plan_files
WHERE plan_id = $1
ORDER BY source, path;

-- name: ListPlanOperations :many
SELECT plan_id, seq, kind, object_type, object, path, netbox_id, link_id, new_link, etag, etag_from, body, changes, source, file
FROM plan_operations
WHERE plan_id = $1
ORDER BY seq;

-- name: CopyPlanFiles :copyfrom
INSERT INTO plan_files (plan_id, source, path, digest) VALUES ($1, $2, $3, $4);

-- name: CopyPlanOperations :copyfrom
INSERT INTO plan_operations (
    plan_id, seq, kind, object_type, object, path, netbox_id, link_id,
    new_link, etag, etag_from, body, changes, source, file
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15);
