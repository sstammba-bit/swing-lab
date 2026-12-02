-- swing-lab phase 1 (TASK-002): users, connector configurations, uploads,
-- datasets of common-format candles and their import history.

CREATE TABLE users (
    username     TEXT PRIMARY KEY,
    display_name TEXT NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE connector_configs (
    id          BIGSERIAL PRIMARY KEY,
    type        TEXT NOT NULL,
    name        TEXT NOT NULL UNIQUE,
    settings    JSONB NOT NULL DEFAULT '{}',
    secret      BYTEA,                       -- AES-GCM, see internal/secret
    enabled     BOOLEAN NOT NULL DEFAULT true,
    active      BOOLEAN NOT NULL DEFAULT false,
    created_by  TEXT NOT NULL REFERENCES users(username),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- At most one active connector.
CREATE UNIQUE INDEX connector_configs_one_active ON connector_configs (active) WHERE active;

-- Uploaded files between preview and save; purged after a day.
CREATE TABLE uploads (
    id          BIGSERIAL PRIMARY KEY,
    filename    TEXT NOT NULL,
    content     BYTEA NOT NULL,
    created_by  TEXT NOT NULL REFERENCES users(username),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE datasets (
    id                  BIGSERIAL PRIMARY KEY,
    name                TEXT NOT NULL,
    connector_config_id BIGINT REFERENCES connector_configs(id) ON DELETE RESTRICT,
    source_id           TEXT NOT NULL,       -- e.g. file:3, postgres:5
    source_name         TEXT NOT NULL,       -- connector config name at import time
    instrument          TEXT NOT NULL,
    asset_type          TEXT NOT NULL,
    interval            TEXT NOT NULL,
    source_tz           TEXT NOT NULL,
    first_start         TIMESTAMPTZ,
    last_start          TIMESTAMPTZ,
    candle_count        INTEGER NOT NULL DEFAULT 0,
    created_by          TEXT NOT NULL REFERENCES users(username),
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE dataset_imports (
    id          BIGSERIAL PRIMARY KEY,
    dataset_id  BIGINT NOT NULL REFERENCES datasets(id) ON DELETE CASCADE,
    mode        TEXT NOT NULL,               -- complete, append
    params      JSONB NOT NULL,              -- connector settings used + load parameters
    report      JSONB NOT NULL,              -- validation report
    rows_added  INTEGER NOT NULL,
    created_by  TEXT NOT NULL REFERENCES users(username),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE candles (
    dataset_id  BIGINT NOT NULL REFERENCES datasets(id) ON DELETE CASCADE,
    start_time  TIMESTAMPTZ NOT NULL,
    end_time    TIMESTAMPTZ NOT NULL,
    open        NUMERIC NOT NULL,
    high        NUMERIC NOT NULL,
    low         NUMERIC NOT NULL,
    close       NUMERIC NOT NULL,
    volume      NUMERIC,
    PRIMARY KEY (dataset_id, start_time),
    CHECK (high >= low AND open BETWEEN low AND high AND close BETWEEN low AND high),
    CHECK (end_time > start_time)
);
