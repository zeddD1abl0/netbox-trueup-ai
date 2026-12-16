-- The branches of each NetBox that TrueUp has run in or created, and what
-- became of each in NetBox, as following found it: merged, archived or
-- deleted by people in NetBox (docs/architecture.md, "Branches";
-- docs/adr/0042-follow-a-runs-branch-and-create-branches.md).

-- +goose Up
CREATE TABLE branches (
    -- The NetBox, by its URL, as runs and links key it, and the branch, by
    -- its schema ID, which never changes.
    netbox_url text COLLATE "C" NOT NULL CHECK (netbox_url != ''),
    schema_id text COLLATE "C" NOT NULL CHECK (schema_id ~ '^[a-z0-9]{8}$'),
    -- Its NetBox ID and name, as TrueUp last read them.
    netbox_id bigint NOT NULL CHECK (netbox_id > 0),
    name text COLLATE "C" NOT NULL CHECK (name != ''),
    -- Open, until NetBox says it was merged, archived (which NetBox does to
    -- a merged branch only), or no longer has it; open again if its merge
    -- is reverted.
    state text NOT NULL CHECK (state IN ('open', 'merged', 'archived', 'deleted')),
    -- When TrueUp created it, or NULL for a branch someone else created.
    created_at timestamptz CHECK (pg_catalog.isfinite(created_at)),
    -- When NetBox says it was merged, and by whom, if it said; NULL while
    -- TrueUp doesn't know it merged.
    merged_at timestamptz CHECK (pg_catalog.isfinite(merged_at)),
    merged_by text CHECK (merged_by != ''),
    -- When TrueUp found its merge reverted, until it is merged again.
    reverted_at timestamptz CHECK (pg_catalog.isfinite(reverted_at)),
    -- When TrueUp found it archived or deleted.
    ended_at timestamptz CHECK (pg_catalog.isfinite(ended_at)),
    PRIMARY KEY (netbox_url, schema_id),
    CHECK (state NOT IN ('merged', 'archived') OR merged_at IS NOT NULL),
    CHECK (state != 'open' OR (merged_at IS NULL AND merged_by IS NULL)),
    CHECK (merged_by IS NULL OR merged_at IS NOT NULL),
    CHECK (reverted_at IS NULL OR state IN ('open', 'deleted')),
    CHECK ((state IN ('archived', 'deleted')) = (ended_at IS NOT NULL))
);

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
