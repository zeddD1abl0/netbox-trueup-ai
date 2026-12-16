-- name: GetBranch :one
SELECT netbox_url, schema_id, netbox_id, name, state, created_at, merged_at, merged_by, reverted_at, ended_at
FROM branches
WHERE netbox_url = $1 AND schema_id = $2;

-- name: ListBranches :many
-- Lists a NetBox's branches, by schema ID.
SELECT netbox_url, schema_id, netbox_id, name, state, created_at, merged_at, merged_by, reverted_at, ended_at
FROM branches
WHERE netbox_url = $1
ORDER BY schema_id;

-- name: ListAllBranches :many
-- Lists every NetBox's branches.
SELECT netbox_url, schema_id, netbox_id, name, state, created_at, merged_at, merged_by, reverted_at, ended_at
FROM branches
ORDER BY netbox_url, schema_id;

-- name: InsertBranch :exec
INSERT INTO branches (netbox_url, schema_id, netbox_id, name, state, created_at, merged_at, merged_by, reverted_at, ended_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10);

-- name: UpdateBranch :execrows
-- Records a branch as TrueUp now knows it. When TrueUp created it stays.
UPDATE branches SET
    netbox_id = $3, name = $4, state = $5, merged_at = $6, merged_by = $7, reverted_at = $8, ended_at = $9
WHERE netbox_url = $1 AND schema_id = $2;

-- name: SetBranchCreated :execrows
-- Records that TrueUp created a branch already recorded.
UPDATE branches SET created_at = $3 WHERE netbox_url = $1 AND schema_id = $2 AND created_at IS NULL;

-- name: ListComparedBranches :many
-- Lists the branches a NetBox's comparisons were made in, with their NetBox
-- IDs and names as each comparison recorded them.
SELECT branch, branch_netbox_id, branch_name
FROM comparisons
WHERE netbox_url = $1 AND branch != ''
GROUP BY branch, branch_netbox_id, branch_name
ORDER BY branch, branch_netbox_id, branch_name COLLATE "C";

-- name: CountBranchLinks :many
-- Counts a NetBox's links to objects only a branch holds, by branch.
SELECT branch_schema_id, count(*) AS links
FROM links
WHERE netbox_url = $1 AND branch_schema_id IS NOT NULL
GROUP BY branch_schema_id
ORDER BY branch_schema_id;

-- name: ListBranchLinks :many
-- Returns a NetBox's links to objects only a branch holds.
SELECT
    id, netbox_url, object_type, netbox_id, follows, source, path, identity,
    object, requested_at, linked_at, branch_schema_id
FROM links
WHERE netbox_url = $1 AND branch_schema_id = $2
ORDER BY id;

-- name: ListBranchWrites :many
-- Lists the operations of runs in a branch that made links, in plan order:
-- creates that succeeded, with the objects they created, and links.
SELECT
    o.plan_id, p.run_id, p.change_ref, o.object_type,
    CAST(CASE o.kind WHEN 'create' THEN o.written_id ELSE o.netbox_id END AS bigint) AS made_id
FROM plan_operations AS o
INNER JOIN plans AS p ON p.id = o.plan_id
INNER JOIN runs AS r ON r.id = p.run_id
WHERE r.netbox_url = $1 AND r.branch_schema_id = $2 AND o.result = 'succeeded' AND o.kind IN ('create', 'link')
ORDER BY o.plan_id, o.seq;

-- name: DeleteBranchComparisons :execrows
-- Deletes the comparisons made in a branch of a NetBox.
DELETE FROM comparisons WHERE netbox_url = $1 AND branch = $2;
