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
WHERE netbox_url = ?
ORDER BY id;

-- name: InsertLink :one
INSERT INTO links (
    netbox_url, object_type, netbox_id, follows, source, path, identity,
    object, requested_at, linked_at, branch_schema_id
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: UpdateLink :execrows
-- Changes a link: a request linked, or given back, or what it follows. Its
-- NetBox, type and request time stay.
UPDATE links SET
    netbox_id = ?, follows = ?, source = ?, path = ?, identity = ?,
    object = ?, linked_at = ?, branch_schema_id = ?
WHERE id = ?;

-- name: DeleteLink :execrows
DELETE FROM links WHERE id = ?;

-- name: ListBranchLinks :many
-- Returns a NetBox's links to objects only a branch holds.
SELECT
    id, netbox_url, object_type, netbox_id, follows, source, path, identity,
    object, requested_at, linked_at, branch_schema_id
FROM links
WHERE netbox_url = ? AND branch_schema_id = ?
ORDER BY id;
