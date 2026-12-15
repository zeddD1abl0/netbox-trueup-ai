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

-- name: ListRunBranchLinks :many
-- Returns a NetBox's links to objects only a branch holds that a run's
-- applies made: each to an object a write of one of its plans created, or
-- linked, in the branch. Another run of the branch made the rest.
SELECT
    l.id, l.netbox_url, l.object_type, l.netbox_id, l.follows, l.source, l.path, l.identity,
    l.object, l.requested_at, l.linked_at, l.branch_schema_id
FROM links AS l
WHERE l.netbox_url = ? AND l.branch_schema_id = ? AND EXISTS (
    SELECT 1
    FROM plan_operations AS o
    INNER JOIN plans AS p ON o.plan_id = p.id
    WHERE p.run_id = ? AND o.result = 'succeeded' AND o.object_type = l.object_type
        AND l.netbox_id = CASE o.kind WHEN 'create' THEN o.written_id WHEN 'link' THEN o.netbox_id END
)
ORDER BY l.id;
