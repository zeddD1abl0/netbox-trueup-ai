-- Runs and the plans made in them: a person's work to true-up one target,
-- main or a branch, and what each plan would write to NetBox
-- (docs/architecture.md, "Linking, planning and applying";
-- docs/adr/0040-plan-in-runs-against-main-or-a-branch.md).

-- +goose Up
-- One row for each run. Who started and ended it is in the audit log.
CREATE TABLE runs (
    -- Never reused.
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    -- The NetBox, by its URL, as links key it.
    netbox_url text COLLATE "C" NOT NULL CHECK (netbox_url != ''),
    -- The branch, by its schema ID, which never changes, with its NetBox ID
    -- and its name as the run's latest plan read it; all NULL for main.
    branch_schema_id text COLLATE "C" CHECK (branch_schema_id ~ '^[a-z0-9]{8}$'),
    branch_id bigint CHECK (branch_id > 0),
    branch_name text COLLATE "C" CHECK (branch_name != ''),
    state text NOT NULL CHECK (state IN ('open', 'finished', 'abandoned')),
    started_at timestamptz NOT NULL CHECK (pg_catalog.isfinite(started_at)),
    -- When it was finished or abandoned, or NULL while it is open.
    ended_at timestamptz CHECK (pg_catalog.isfinite(ended_at)),
    CHECK ((branch_schema_id IS NULL) = (branch_id IS NULL) AND (branch_id IS NULL) = (branch_name IS NULL)),
    CHECK ((state = 'open') = (ended_at IS NULL))
);

-- One open run for each target.
CREATE UNIQUE INDEX runs_open_by_target ON runs (netbox_url, coalesce(branch_schema_id, ''))
WHERE state = 'open';
CREATE INDEX runs_by_state ON runs (state, id);

-- One row for each plan: its number, as changelog messages name it, is its
-- ID, never reused.
CREATE TABLE plans (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    run_id bigint NOT NULL REFERENCES runs (id),
    -- Ready to apply, or superseded by a later plan of its run, closed when
    -- its run finished, or abandoned with it.
    state text NOT NULL CHECK (state IN ('ready', 'superseded', 'closed', 'abandoned')),
    -- The change reference its plan command was given, such as a ticket's
    -- number or URL, or NULL.
    change_ref text COLLATE "C" CHECK (change_ref != ''),
    built_at timestamptz NOT NULL CHECK (pg_catalog.isfinite(built_at)),
    -- NetBox's version as it was read, and TrueUp's release that built it.
    netbox_version text NOT NULL,
    release text NOT NULL CHECK (release != ''),
    -- What it covered, what it counts, and what it blocked and reported,
    -- with the reasons, each as a JSON object.
    scope text NOT NULL CHECK (pg_catalog.json_typeof(scope::pg_catalog.json) = 'object'),
    counts text NOT NULL CHECK (pg_catalog.json_typeof(counts::pg_catalog.json) = 'object'),
    report text NOT NULL CHECK (pg_catalog.json_typeof(report::pg_catalog.json) = 'object')
);

CREATE INDEX plans_by_run ON plans (run_id, id);
-- One plan ready to apply in each run: a new one supersedes it.
CREATE UNIQUE INDEX plans_ready_by_run ON plans (run_id) WHERE state = 'ready';

-- The sources a plan read: each one's snapshot and load, which applying it
-- checks.
CREATE TABLE plan_sources (
    plan_id bigint NOT NULL REFERENCES plans (id),
    source text COLLATE "C" NOT NULL CHECK (source != ''),
    version text NOT NULL,
    load_version text NOT NULL,
    reader text NOT NULL,
    settings text NOT NULL,
    loaded_at timestamptz NOT NULL CHECK (pg_catalog.isfinite(loaded_at)),
    PRIMARY KEY (plan_id, source)
);

-- The files a plan's definitions came from, each with its digest, which
-- applying it checks. Deleted, with the operations, once the plan can't be
-- applied.
CREATE TABLE plan_files (
    plan_id bigint NOT NULL REFERENCES plans (id),
    source text COLLATE "C" NOT NULL CHECK (source != ''),
    path text COLLATE "C" NOT NULL CHECK (path != ''),
    digest text NOT NULL CHECK (digest != ''),
    PRIMARY KEY (plan_id, source, path)
);

-- A plan's operations, in the order to apply them.
CREATE TABLE plan_operations (
    plan_id bigint NOT NULL REFERENCES plans (id),
    -- Its number in the plan, from 1, which placeholders name.
    seq bigint NOT NULL CHECK (seq > 0),
    kind text NOT NULL CHECK (kind IN ('create', 'update', 'link')),
    -- The type of the object written, the identity of the object it is
    -- for, as JSON, and the path of the template written in it, or ''.
    object_type text COLLATE "C" NOT NULL CHECK (object_type != ''),
    object text NOT NULL CHECK (pg_catalog.json_typeof(object::pg_catalog.json) = 'object'),
    path text NOT NULL,
    -- The object updated or linked.
    netbox_id bigint CHECK (netbox_id > 0),
    -- The link or request it acts for, as it was read: no key, since links
    -- can go. A prerequisite's create carries instead, as JSON, what the
    -- link it adds follows.
    link_id bigint CHECK (link_id > 0),
    new_link text CHECK (pg_catalog.json_typeof(new_link::pg_catalog.json) = 'object'),
    -- The object's ETag as it was read, or the number of the earlier
    -- operation whose answer gives it.
    etag text CHECK (etag != ''),
    etag_from bigint CHECK (etag_from > 0 AND etag_from < seq),
    -- What is sent, with placeholders, and what an update changes.
    body text CHECK (pg_catalog.json_typeof(body::pg_catalog.json) = 'object'),
    changes text NOT NULL CHECK (pg_catalog.json_typeof(changes::pg_catalog.json) = 'array'),
    -- The definition it comes from.
    source text COLLATE "C",
    file text COLLATE "C",
    PRIMARY KEY (plan_id, seq),
    CHECK ((kind = 'create') = (netbox_id IS NULL)),
    CHECK ((kind = 'link') = (body IS NULL)),
    CHECK (kind != 'update' OR (etag IS NULL) != (etag_from IS NULL)),
    CHECK (kind != 'link' OR etag IS NOT NULL),
    CHECK (kind != 'create' OR (etag IS NULL AND etag_from IS NULL)),
    CHECK (kind = 'create' OR new_link IS NULL),
    CHECK (link_id IS NULL OR new_link IS NULL)
);

-- Every event about a run, a plan, or later what applying it writes, names
-- them, and the plan's change reference. The triggers that keep events from
-- changing cover the new columns too.
ALTER TABLE audit_events ADD COLUMN run_id bigint CHECK (run_id > 0);
ALTER TABLE audit_events ADD COLUMN plan_id bigint CHECK (plan_id > 0);
ALTER TABLE audit_events ADD COLUMN change_ref text COLLATE "C";
CREATE INDEX audit_events_by_run ON audit_events (run_id, id);
CREATE INDEX audit_events_by_plan ON audit_events (plan_id, id);
CREATE INDEX audit_events_by_change ON audit_events (change_ref, id);
