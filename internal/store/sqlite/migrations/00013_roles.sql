-- Roles as named action subsets, their grants, and local groups with their
-- role mappings (docs/adr/0049-custom-roles-and-permissions.md). The
-- built-in roles are seeded here, so the store answers for every role from
-- one place; policy keeps the seeding oracle.

-- +goose Up
-- Roles, built-in and custom. Name rules mirror usernames. is_system
-- roles are the seeded built-ins: immutable, so no code path renames,
-- re-actions or deletes them.
CREATE TABLE roles (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT NOT NULL CHECK (
        length(name) BETWEEN 1 AND 64
        AND name = lower(name)
        AND name GLOB '[a-z0-9]*'
        AND name NOT GLOB '*[^a-z0-9._-]*'
    ),
    description TEXT NOT NULL DEFAULT '' CHECK (length(description) <= 500),
    is_system INTEGER NOT NULL CHECK (is_system IN (0, 1)),
    created_at TEXT NOT NULL CHECK (
        created_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9][0-9][0-9][0-9]Z'
    ),
    updated_at TEXT NOT NULL CHECK (
        updated_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9][0-9][0-9][0-9]Z'
    ),
    UNIQUE (name)
) STRICT;

-- The actions each role grants, one row per action, so a user's effective
-- actions are a join. action carries the same names as policy.AllActions();
-- a new action needs a migration to widen this CHECK, as the users' theme
-- CHECK does for a new theme.
CREATE TABLE role_actions (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    role_id INTEGER NOT NULL REFERENCES roles (id) ON DELETE CASCADE,
    action TEXT NOT NULL CHECK (
        action IN ('view', 'import', 'edit', 'plan', 'approve', 'apply', 'branch', 'admin')
    ),
    UNIQUE (role_id, action)
) STRICT;

-- Groups, as sign-in methods know them. Only local groups exist in step
-- 31; steps 32 to 35 add their sources and the memberships.
CREATE TABLE groups (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT NOT NULL CHECK (
        length(name) BETWEEN 1 AND 64
        AND name = lower(name)
        AND name GLOB '[a-z0-9]*'
        AND name NOT GLOB '*[^a-z0-9._-]*'
    ),
    source TEXT NOT NULL CHECK (source IN ('local')),
    created_at TEXT NOT NULL CHECK (
        created_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9][0-9][0-9][0-9]Z'
    ),
    UNIQUE (name, source)
) STRICT;

-- The roles mapped to each group, mirroring role_grants' shape. Mappings
-- grant nothing until a sign-in method makes users members of a group.
CREATE TABLE group_role_mappings (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    group_id INTEGER NOT NULL REFERENCES groups (id) ON DELETE CASCADE,
    role TEXT NOT NULL CHECK (role != ''),
    scope TEXT NOT NULL CHECK (scope = 'everything'),
    UNIQUE (group_id, role, scope)
) STRICT;

-- The built-in roles and their action sets, from policy's built-in map;
-- storetest asserts the two agree. Timestamps are the epoch: the roles
-- exist as long as the store does, so no migration-time clock is recorded.
INSERT INTO roles (name, description, is_system, created_at, updated_at) VALUES
    ('viewer', 'Look at TrueUp without changing anything.', 1, '1970-01-01T00:00:00.000000Z', '1970-01-01T00:00:00.000000Z'),
    ('operator', 'Fetch, import, plan and apply changes.', 1, '1970-01-01T00:00:00.000000Z', '1970-01-01T00:00:00.000000Z'),
    ('approver', 'Review plans, approve and apply them.', 1, '1970-01-01T00:00:00.000000Z', '1970-01-01T00:00:00.000000Z'),
    ('administrator', 'Everything, including administration.', 1, '1970-01-01T00:00:00.000000Z', '1970-01-01T00:00:00.000000Z');

INSERT INTO role_actions (role_id, action) VALUES
    ((SELECT id FROM roles WHERE name = 'viewer'), 'view'),
    ((SELECT id FROM roles WHERE name = 'operator'), 'view'),
    ((SELECT id FROM roles WHERE name = 'operator'), 'import'),
    ((SELECT id FROM roles WHERE name = 'operator'), 'edit'),
    ((SELECT id FROM roles WHERE name = 'operator'), 'plan'),
    ((SELECT id FROM roles WHERE name = 'operator'), 'apply'),
    ((SELECT id FROM roles WHERE name = 'approver'), 'view'),
    ((SELECT id FROM roles WHERE name = 'approver'), 'approve'),
    ((SELECT id FROM roles WHERE name = 'approver'), 'apply'),
    ((SELECT id FROM roles WHERE name = 'administrator'), 'view'),
    ((SELECT id FROM roles WHERE name = 'administrator'), 'import'),
    ((SELECT id FROM roles WHERE name = 'administrator'), 'edit'),
    ((SELECT id FROM roles WHERE name = 'administrator'), 'plan'),
    ((SELECT id FROM roles WHERE name = 'administrator'), 'approve'),
    ((SELECT id FROM roles WHERE name = 'administrator'), 'apply'),
    ((SELECT id FROM roles WHERE name = 'administrator'), 'branch'),
    ((SELECT id FROM roles WHERE name = 'administrator'), 'admin');
