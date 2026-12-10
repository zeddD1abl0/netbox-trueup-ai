-- Applying plans: what each apply did, each write it sent with its result,
-- and links to objects a run created in its branch, which only that branch
-- holds (docs/architecture.md, "Linking, planning and applying";
-- docs/adr/0041-apply-plans-once-and-recover-by-reading-netbox.md).

-- +goose Up
-- A plan may now be applying, which it stays if its apply is interrupted,
-- and then applied, stale or failed, which it stays: an applied plan keeps
-- its operations and their results for good.
ALTER TABLE plans DROP CONSTRAINT plans_state_check;
ALTER TABLE plans ADD CONSTRAINT plans_state_check CHECK (
    state IN ('ready', 'superseded', 'closed', 'abandoned', 'applying', 'applied', 'stale', 'failed')
);
-- When its apply started, with the plan.applied event recorded as started,
-- and when it ended; NULL for a plan never applied. Why it stopped, the
-- operation it stopped at, if it stopped at one, and what went wrong.
ALTER TABLE plans
    ADD COLUMN apply_started_at timestamptz CHECK (pg_catalog.isfinite(apply_started_at)),
    ADD COLUMN apply_event_id bigint CHECK (apply_event_id > 0),
    ADD COLUMN apply_ended_at timestamptz CHECK (pg_catalog.isfinite(apply_ended_at)),
    ADD COLUMN stop_reason text CHECK (
        stop_reason IN ('stale', 'refused', 'not_sent', 'uncertain', 'interrupted', 'stopped')
    ),
    ADD COLUMN stopped_at bigint CHECK (stopped_at > 0),
    ADD COLUMN stop_error text CHECK (stop_error != ''),
    ADD CHECK ((apply_started_at IS NOT NULL) = (state IN ('applying', 'applied', 'stale', 'failed'))),
    ADD CHECK ((apply_event_id IS NULL) = (apply_started_at IS NULL)),
    ADD CHECK ((apply_ended_at IS NOT NULL) = (state IN ('applied', 'stale', 'failed'))),
    ADD CHECK ((stop_reason IS NOT NULL) = (state IN ('stale', 'failed'))),
    ADD CHECK ((state = 'stale') = (stop_reason IS NOT NULL AND stop_reason = 'stale')),
    ADD CHECK ((stop_error IS NULL) = (stop_reason IS NULL)),
    ADD CHECK (stopped_at IS NULL OR stop_reason IS NOT NULL);
-- The plans being applied, or whose apply was interrupted, which recovery
-- looks for.
CREATE INDEX plans_applying ON plans (id) WHERE state = 'applying';

-- What became of each operation when its plan was applied: NULL if it
-- wasn't reached, started while its write may be in flight, and then its
-- result; its write's object.created or object.updated event recorded as
-- started, and when, NULL for an operation that sent nothing; when its
-- result was recorded; the object a create made, NetBox's request ID, and
-- what went wrong.
ALTER TABLE plan_operations
    ADD COLUMN result text CHECK (
        result IN ('started', 'succeeded', 'stale', 'refused', 'not_sent', 'uncertain', 'not_made')
    ),
    ADD COLUMN event_id bigint CHECK (event_id > 0),
    ADD COLUMN started_at timestamptz CHECK (pg_catalog.isfinite(started_at)),
    ADD COLUMN done_at timestamptz CHECK (pg_catalog.isfinite(done_at)),
    ADD COLUMN written_id bigint CHECK (written_id > 0),
    ADD COLUMN request_id text CHECK (request_id != ''),
    ADD COLUMN error text CHECK (error != ''),
    ADD CHECK ((event_id IS NULL) = (started_at IS NULL)),
    ADD CHECK (result IS NOT NULL OR (event_id IS NULL AND done_at IS NULL AND request_id IS NULL)),
    ADD CHECK (result IS NULL OR (result = 'started') = (done_at IS NULL)),
    ADD CHECK (result IS NULL OR result != 'started' OR event_id IS NOT NULL),
    ADD CHECK (kind != 'link' OR event_id IS NULL),
    ADD CHECK (written_id IS NULL OR (kind = 'create' AND result = 'succeeded')),
    ADD CHECK ((error IS NOT NULL) = (result IS NOT NULL AND result NOT IN ('started', 'succeeded')));

-- The branch, by its schema ID, that alone holds a linked object a run
-- created in it, or NULL for a link that serves main and every branch.
ALTER TABLE links ADD COLUMN branch_schema_id text COLLATE "C" CHECK (
    branch_schema_id IS NULL
    OR (branch_schema_id ~ '^[a-z0-9]{8}$' AND netbox_id IS NOT NULL)
);
CREATE INDEX links_by_branch ON links (branch_schema_id) WHERE branch_schema_id IS NOT NULL;
