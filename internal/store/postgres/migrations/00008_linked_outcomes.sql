-- The outcomes of a definition compared with the NetBox object that the link
-- claiming its object names, by its ID: linked, and missing where NetBox
-- hasn't got that object (docs/architecture.md, "Comparison engine";
-- docs/adr/0038-compare-linked-objects-by-id.md).

-- +goose Up
-- A comparison's outcome may now be linked or missing as well. A missing
-- comparison's netbox_id is the linked object's, which NetBox hasn't got.
--
-- 00004 added the CHECK without a name, so PostgreSQL named it after the
-- table and its column; a database that names it otherwise fails here,
-- rather than keep the old CHECK beside the new one.
ALTER TABLE comparisons
DROP CONSTRAINT comparisons_outcome_check,
ADD CONSTRAINT comparisons_outcome_check
CHECK (outcome IN ('candidate', 'absent', 'conflict', 'linked', 'missing'));
