-- The branches of each NetBox that TrueUp has run in or created, and what
-- became of each in NetBox, as following found it: merged, archived or
-- deleted by people in NetBox (docs/architecture.md, "Branches";
-- docs/adr/0042-follow-a-runs-branch-and-create-branches.md).

-- +goose Up
CREATE TABLE branches (
    -- The NetBox, by its URL, as runs and links key it, and the branch, by
    -- its schema ID, which never changes.
    netbox_url TEXT NOT NULL CHECK (netbox_url != ''),
    schema_id TEXT NOT NULL CHECK (length(schema_id) = 8 AND schema_id NOT GLOB '*[^a-z0-9]*'),
    -- Its NetBox ID and name, as TrueUp last read them.
    netbox_id INTEGER NOT NULL CHECK (netbox_id > 0),
    name TEXT NOT NULL CHECK (name != ''),
    -- Open, until NetBox says it was merged, archived (which NetBox does to
    -- a merged branch only), or no longer has it; open again if its merge
    -- is reverted.
    state TEXT NOT NULL CHECK (state IN ('open', 'merged', 'archived', 'deleted')),
    -- When TrueUp created it, or NULL for a branch someone else created.
    created_at TEXT CHECK (created_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9][0-9][0-9][0-9]Z'),
    -- When NetBox says it was merged, and by whom, if it said; NULL while
    -- TrueUp doesn't know it merged.
    merged_at TEXT CHECK (merged_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9][0-9][0-9][0-9]Z'),
    merged_by TEXT CHECK (merged_by != ''),
    -- When TrueUp found its merge reverted, until it is merged again.
    reverted_at TEXT CHECK (reverted_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9][0-9][0-9][0-9]Z'),
    -- When TrueUp found it archived or deleted.
    ended_at TEXT CHECK (ended_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9][0-9][0-9][0-9]Z'),
    PRIMARY KEY (netbox_url, schema_id),
    CHECK (state NOT IN ('merged', 'archived') OR merged_at IS NOT NULL),
    CHECK (state != 'open' OR (merged_at IS NULL AND merged_by IS NULL)),
    CHECK (merged_by IS NULL OR merged_at IS NOT NULL),
    CHECK (reverted_at IS NULL OR state IN ('open', 'deleted')),
    CHECK ((state IN ('archived', 'deleted')) = (ended_at IS NOT NULL))
) STRICT;

-- Every branch a run was in, open, with its NetBox ID and name as its latest
-- run read them.
INSERT INTO branches (netbox_url, schema_id, netbox_id, name, state)
SELECT r.netbox_url, r.branch_schema_id, r.branch_id, r.branch_name, 'open'
FROM runs AS r
WHERE r.branch_schema_id IS NOT NULL AND r.id = (
    SELECT max(l.id) FROM runs AS l WHERE l.netbox_url = r.netbox_url AND l.branch_schema_id = r.branch_schema_id
);

-- Following reads which branches a NetBox's comparisons were made in, and
-- removes those of a branch merged, archived or deleted.
CREATE INDEX comparisons_by_netbox_branch ON comparisons (netbox_url, branch);
