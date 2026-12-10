-- name: LockLinks :exec
-- Locks the links until the transaction ends, so that commands changing them
-- take turns, each deciding from the links as they are, while reads go on.
LOCK TABLE links IN SHARE ROW EXCLUSIVE MODE;

-- name: ListLinks :many
-- Returns every link and request, of every NetBox.
SELECT
    id, netbox_url, object_type, netbox_id, follows, source, path, identity,
    object, requested_at, linked_at, branch_schema_id
FROM links
ORDER BY netbox_url, id;

-- name: ListNetBoxLinks :many
-- Returns a NetBox's links and requests.
SELECT
    id, netbox_url, object_type, netbox_id, follows, source, path, identity,
    object, requested_at, linked_at, branch_schema_id
FROM links
WHERE netbox_url = $1
ORDER BY id;

-- name: InsertLink :one
INSERT INTO links (
    netbox_url, object_type, netbox_id, follows, source, path, identity,
    object, requested_at, linked_at, branch_schema_id
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
RETURNING id;

-- name: UpdateLink :execrows
-- Changes a link: a request linked, or given back, or what it follows. Its
-- NetBox, type and request time stay.
UPDATE links SET
    netbox_id = $2, follows = $3, source = $4, path = $5, identity = $6,
    object = $7, linked_at = $8, branch_schema_id = $9
WHERE id = $1;

-- name: DeleteLink :execrows
DELETE FROM links WHERE id = $1;

-- name: ListBranchLinks :many
-- Returns a NetBox's links to objects only a branch holds.
SELECT
    id, netbox_url, object_type, netbox_id, follows, source, path, identity,
    object, requested_at, linked_at, branch_schema_id
FROM links
WHERE netbox_url = $1 AND branch_schema_id = $2
ORDER BY id;
