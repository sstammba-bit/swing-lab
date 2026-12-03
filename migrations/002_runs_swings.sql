-- Phase 2 (TASK-003): reusable analysis configurations, immutable runs
-- with a full config snapshot, and the swings each run found.

CREATE TABLE analysis_configs (
    id          BIGSERIAL PRIMARY KEY,
    name        TEXT NOT NULL UNIQUE,
    config      JSONB NOT NULL,
    created_by  TEXT NOT NULL REFERENCES users(username),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE runs (
    id           BIGSERIAL PRIMARY KEY,
    mode         TEXT NOT NULL CHECK (mode IN ('analysis', 'backtest')),
    dataset_id   BIGINT NOT NULL REFERENCES datasets(id) ON DELETE CASCADE,
    name         TEXT NOT NULL DEFAULT '',
    config       JSONB NOT NULL,          -- full snapshot: dataset identity, period, swing config …
    config_hash  TEXT NOT NULL,
    status       TEXT NOT NULL CHECK (status IN ('running', 'finished', 'failed')),
    error        TEXT NOT NULL DEFAULT '',
    candle_count INTEGER NOT NULL DEFAULT 0,
    first_start  TIMESTAMPTZ,
    last_start   TIMESTAMPTZ,
    swing_lows   INTEGER NOT NULL DEFAULT 0,
    swing_highs  INTEGER NOT NULL DEFAULT 0,
    created_by   TEXT NOT NULL REFERENCES users(username),
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    finished_at  TIMESTAMPTZ
);
CREATE INDEX runs_dataset ON runs (dataset_id, created_at DESC);

CREATE TABLE swings (
    run_id        BIGINT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
    swing_id      TEXT NOT NULL,          -- deterministic (swing.Detector.id)
    type          TEXT NOT NULL CHECK (type IN ('low', 'high')),
    price         NUMERIC NOT NULL,
    swing_time    TIMESTAMPTZ NOT NULL,   -- start of the centre candle
    confirm_time  TIMESTAMPTZ NOT NULL,   -- end of the last confirming candle
    centre_index  INTEGER NOT NULL,
    confirm_index INTEGER NOT NULL,
    PRIMARY KEY (run_id, swing_id),
    CHECK (confirm_time > swing_time)
);
CREATE INDEX swings_run_time ON swings (run_id, swing_time);

-- A finished run and its results never change (rerun = new run).
CREATE FUNCTION forbid_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION '% rows are immutable', TG_TABLE_NAME;
END $$;

CREATE FUNCTION runs_immutable() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.status IN ('finished', 'failed') THEN
        RAISE EXCEPTION 'run % is finished and immutable', OLD.id;
    END IF;
    RETURN NEW;
END $$;

CREATE TRIGGER runs_immutable BEFORE UPDATE ON runs FOR EACH ROW EXECUTE FUNCTION runs_immutable();
CREATE TRIGGER swings_immutable BEFORE UPDATE ON swings FOR EACH ROW EXECUTE FUNCTION forbid_change();
