-- TASK-005: dataset sharing. A dataset is either private to its creator or
-- visible to all users. Connector configurations become private to their
-- creator, so "active connector" is now one per user.

ALTER TABLE datasets ADD COLUMN visibility TEXT NOT NULL DEFAULT 'private'
    CHECK (visibility IN ('private', 'all'));

-- Datasets that exist before sharing was introduced (RTY) were visible to
-- everyone; keep it that way (Sam, 2026-12-04, Q2.3).
UPDATE datasets SET visibility = 'all';

DROP INDEX connector_configs_one_active;
CREATE UNIQUE INDEX connector_configs_one_active ON connector_configs (created_by) WHERE active;
