-- Roles, their action sets, their grants, and groups with their role
-- mappings (docs/adr/0049-custom-roles-and-permissions.md).
-- The engine's tests run through storetest, which every engine implements.

-- name: ListRoles :many
SELECT id, name, description, is_system, created_at, updated_at
FROM roles
ORDER BY name;

-- name: GetRoleByName :one
SELECT id, name, description, is_system, created_at, updated_at
FROM roles
WHERE name = ?;

-- name: InsertRole :one
-- Records a custom role; the built-ins arrive with the migration.
INSERT INTO roles (name, description, is_system, created_at, updated_at)
VALUES (?, ?, 0, ?, ?)
RETURNING id;

-- name: UpdateRole :execrows
-- Updates a custom role; an is_system role never matches.
UPDATE roles SET description = ?, updated_at = ?
WHERE id = ? AND is_system = 0;

-- name: DeleteRole :execrows
-- Deletes a custom role; its actions go with it, and an is_system role
-- never matches.
DELETE FROM roles WHERE id = ? AND is_system = 0;

-- name: ListRoleActions :many
SELECT action FROM role_actions WHERE role_id = ? ORDER BY action;

-- name: DeleteRoleActions :exec
DELETE FROM role_actions WHERE role_id = ?;

-- name: InsertRoleAction :exec
INSERT INTO role_actions (role_id, action) VALUES (?, ?);

-- name: CountRoleUserGrants :one
SELECT count(*) FROM role_grants WHERE role = ? AND scope = 'everything';

-- name: CountRoleGroupMappings :one
SELECT count(*) FROM group_role_mappings WHERE role = ? AND scope = 'everything';

-- name: DeleteRoleGrant :execrows
DELETE FROM role_grants WHERE user_id = ? AND role = ? AND scope = 'everything';

-- name: ListUserActions :many
-- A user's effective actions: the union of the action sets of the roles
-- granted to them directly and through their groups.
SELECT DISTINCT ra.action
FROM role_grants AS g
JOIN roles AS r ON r.name = g.role
JOIN role_actions AS ra ON ra.role_id = r.id
WHERE g.user_id = sqlc.arg(user_id) AND g.scope = 'everything'
UNION
SELECT DISTINCT ra.action
FROM user_groups AS ug
JOIN groups AS grp ON grp.id = ug.group_id
JOIN group_role_mappings AS m ON m.group_id = grp.id
JOIN roles AS r ON r.name = m.role
JOIN role_actions AS ra ON ra.role_id = r.id
WHERE ug.user_id = sqlc.arg(user_id) AND m.scope = 'everything';

-- name: UserHoldsAdminAction :one
-- Whether a user holds the admin action through any of their roles, direct
-- or through a group, for the last-administrator guard.
SELECT count(*) FROM (
    SELECT 1
    FROM role_grants AS g
    JOIN roles AS r ON r.name = g.role
    JOIN role_actions AS ra ON ra.role_id = r.id
    WHERE g.user_id = sqlc.arg(user_id) AND g.scope = 'everything' AND ra.action = 'admin'
    UNION ALL
    SELECT 1
    FROM user_groups AS ug
    JOIN groups AS grp ON grp.id = ug.group_id
    JOIN group_role_mappings AS m ON m.group_id = grp.id
    JOIN roles AS r ON r.name = m.role
    JOIN role_actions AS ra ON ra.role_id = r.id
    WHERE ug.user_id = sqlc.arg(user_id) AND m.scope = 'everything' AND ra.action = 'admin'
);

-- name: CountEnabledAdminsExcept :one
-- How many enabled users other than this one hold the admin action
-- through any role, direct or through a group, for the last-administrator
-- guard.
SELECT count(DISTINCT u.id)
FROM users AS u
WHERE u.disabled_at IS NULL AND u.id != sqlc.arg(user_id)
    AND (
        EXISTS (
            SELECT 1
            FROM role_grants AS g
            JOIN roles AS r ON r.name = g.role
            JOIN role_actions AS ra ON ra.role_id = r.id
            WHERE g.user_id = u.id AND g.scope = 'everything' AND ra.action = 'admin'
        )
        OR EXISTS (
            SELECT 1
            FROM user_groups AS ug
            JOIN groups AS grp ON grp.id = ug.group_id
            JOIN group_role_mappings AS m ON m.group_id = grp.id
            JOIN roles AS r ON r.name = m.role
            JOIN role_actions AS ra ON ra.role_id = r.id
            WHERE ug.user_id = u.id AND m.scope = 'everything' AND ra.action = 'admin'
        )
    );

-- name: CountEnabledAdmins :one
-- How many enabled users hold the admin action through any role, direct or
-- through a group, for the guard after a change that can strip it.
SELECT count(DISTINCT u.id)
FROM users AS u
WHERE u.disabled_at IS NULL
    AND (
        EXISTS (
            SELECT 1
            FROM role_grants AS g
            JOIN roles AS r ON r.name = g.role
            JOIN role_actions AS ra ON ra.role_id = r.id
            WHERE g.user_id = u.id AND g.scope = 'everything' AND ra.action = 'admin'
        )
        OR EXISTS (
            SELECT 1
            FROM user_groups AS ug
            JOIN groups AS grp ON grp.id = ug.group_id
            JOIN group_role_mappings AS m ON m.group_id = grp.id
            JOIN roles AS r ON r.name = m.role
            JOIN role_actions AS ra ON ra.role_id = r.id
            WHERE ug.user_id = u.id AND m.scope = 'everything' AND ra.action = 'admin'
        )
    );

-- name: RoleGrantsAdmin :one
-- Whether a named role grants the admin action.
SELECT count(*)
FROM roles AS r
JOIN role_actions AS ra ON ra.role_id = r.id
WHERE r.name = ? AND ra.action = 'admin';

-- name: CountUserAdminGrantsExceptRole :one
-- How many of a user's grants other than one role's grant the admin
-- action, direct or through a group, for guarding that role's revocation.
SELECT count(*) FROM (
    SELECT 1
    FROM role_grants AS g
    JOIN roles AS r ON r.name = g.role
    JOIN role_actions AS ra ON ra.role_id = r.id
    WHERE g.user_id = sqlc.arg(user_id) AND g.scope = 'everything'
        AND ra.action = 'admin' AND r.name != sqlc.arg(role)
    UNION ALL
    SELECT 1
    FROM user_groups AS ug
    JOIN groups AS grp ON grp.id = ug.group_id
    JOIN group_role_mappings AS m ON m.group_id = grp.id
    JOIN roles AS r ON r.name = m.role
    JOIN role_actions AS ra ON ra.role_id = r.id
    WHERE ug.user_id = sqlc.arg(user_id) AND m.scope = 'everything' AND ra.action = 'admin'
);

-- name: InsertGroup :one
INSERT INTO groups (name, source, created_at)
VALUES (?, 'local', ?)
RETURNING id;

-- name: InsertOIDCGroup :one
INSERT INTO groups (name, source, created_at)
VALUES (?, 'oidc', ?)
RETURNING id;

-- name: GetGroupByNameAndSource :one
SELECT id, name, source, created_at FROM groups WHERE name = ? AND source = ?;

-- name: ListGroups :many
SELECT id, name, source, created_at FROM groups ORDER BY name;

-- name: DeleteGroup :execrows
DELETE FROM groups WHERE id = ?;

-- name: ListGroupRoleMappings :many
SELECT role FROM group_role_mappings WHERE group_id = ? ORDER BY role;

-- name: InsertGroupRoleMapping :exec
INSERT INTO group_role_mappings (group_id, role, scope)
VALUES (?, ?, 'everything');

-- name: DeleteGroupRoleMapping :execrows
DELETE FROM group_role_mappings
WHERE group_id = ? AND role = ? AND scope = 'everything';

-- name: ListUserGroups :many
SELECT grp.name
FROM user_groups AS ug
JOIN groups AS grp ON grp.id = ug.group_id
WHERE ug.user_id = ?
ORDER BY grp.name;

-- name: DeleteUserGroupsBySource :exec
DELETE FROM user_groups
WHERE user_id = ? AND group_id IN (SELECT id FROM groups WHERE source = ?);

-- name: InsertUserGroup :exec
INSERT INTO user_groups (user_id, group_id) VALUES (?, ?);
