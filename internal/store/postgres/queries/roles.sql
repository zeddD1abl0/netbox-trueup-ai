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
WHERE name = $1;

-- name: InsertRole :one
-- Records a custom role; the built-ins arrive with the migration.
INSERT INTO roles (name, description, is_system, created_at, updated_at)
VALUES ($1, $2, false, $3, $4)
RETURNING id;

-- name: UpdateRole :execrows
-- Updates a custom role; an is_system role never matches.
UPDATE roles SET description = $2, updated_at = $3
WHERE id = $1 AND is_system = false;

-- name: DeleteRole :execrows
-- Deletes a custom role; its actions go with it, and an is_system role
-- never matches.
DELETE FROM roles WHERE id = $1 AND is_system = false;

-- name: ListRoleActions :many
SELECT action FROM role_actions WHERE role_id = $1 ORDER BY action;

-- name: DeleteRoleActions :exec
DELETE FROM role_actions WHERE role_id = $1;

-- name: InsertRoleAction :exec
INSERT INTO role_actions (role_id, action) VALUES ($1, $2);

-- name: CountRoleUserGrants :one
SELECT count(*) FROM role_grants WHERE role = $1 AND scope = 'everything';

-- name: CountRoleGroupMappings :one
SELECT count(*) FROM group_role_mappings WHERE role = $1 AND scope = 'everything';

-- name: DeleteRoleGrant :execrows
DELETE FROM role_grants WHERE user_id = $1 AND role = $2 AND scope = 'everything';

-- name: ListUserActions :many
-- A user's effective actions: the union of the action sets of the roles
-- granted to them. Group mappings join in when memberships arrive.
SELECT DISTINCT ra.action
FROM role_grants AS g
JOIN roles AS r ON r.name = g.role
JOIN role_actions AS ra ON ra.role_id = r.id
WHERE g.user_id = $1 AND g.scope = 'everything';

-- name: UserHoldsAdminAction :one
-- Whether a user holds the admin action through any of their roles, for
-- the last-administrator guard.
SELECT count(*)
FROM role_grants AS g
JOIN roles AS r ON r.name = g.role
JOIN role_actions AS ra ON ra.role_id = r.id
WHERE g.user_id = $1 AND g.scope = 'everything' AND ra.action = 'admin';

-- name: CountEnabledAdminsExcept :one
-- How many enabled users other than this one hold the admin action
-- through any role, for the last-administrator guard.
SELECT count(DISTINCT u.id)
FROM users AS u
JOIN role_grants AS g ON g.user_id = u.id
JOIN roles AS r ON r.name = g.role
JOIN role_actions AS ra ON ra.role_id = r.id
WHERE ra.action = 'admin' AND g.scope = 'everything'
    AND u.disabled_at IS NULL AND u.id <> $1;

-- name: RoleGrantsAdmin :one
-- Whether a named role grants the admin action.
SELECT count(*)
FROM roles AS r
JOIN role_actions AS ra ON ra.role_id = r.id
WHERE r.name = $1 AND ra.action = 'admin';

-- name: CountUserAdminGrantsExceptRole :one
-- How many of a user's grants other than one role's grant the admin
-- action, for guarding that role's revocation.
SELECT count(*)
FROM role_grants AS g
JOIN roles AS r ON r.name = g.role
JOIN role_actions AS ra ON ra.role_id = r.id
WHERE g.user_id = $1 AND g.scope = 'everything'
    AND ra.action = 'admin' AND r.name <> $2;

-- name: InsertGroup :one
INSERT INTO groups (name, source, created_at)
VALUES ($1, 'local', $2)
RETURNING id;

-- name: GetGroupByName :one
SELECT id, name, source, created_at FROM groups WHERE name = $1;

-- name: ListGroups :many
SELECT id, name, source, created_at FROM groups ORDER BY name;

-- name: DeleteGroup :execrows
DELETE FROM groups WHERE id = $1;

-- name: ListGroupRoleMappings :many
SELECT role FROM group_role_mappings WHERE group_id = $1 ORDER BY role;

-- name: InsertGroupRoleMapping :exec
INSERT INTO group_role_mappings (group_id, role, scope)
VALUES ($1, $2, 'everything');

-- name: DeleteGroupRoleMapping :execrows
DELETE FROM group_role_mappings
WHERE group_id = $1 AND role = $2 AND scope = 'everything';
