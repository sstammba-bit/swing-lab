-- Phase 3 (TASK-004): strategy signals, simulated trades and backtest
-- metrics per run.

ALTER TABLE runs ADD COLUMN signal_count INTEGER NOT NULL DEFAULT 0;
ALTER TABLE runs ADD COLUMN trade_count  INTEGER NOT NULL DEFAULT 0;
ALTER TABLE runs ADD COLUMN metrics      JSONB;

CREATE TABLE signals (
    run_id       BIGINT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
    signal_id    TEXT NOT NULL,           -- deterministic (strategy.ID)
    type         TEXT NOT NULL,           -- buy | sell
    label        TEXT NOT NULL,
    signal_time  TIMESTAMPTZ NOT NULL,    -- close of the candle it became known on
    price        NUMERIC NOT NULL,
    candle_index INTEGER NOT NULL,
    data         JSONB NOT NULL,          -- the full signal (§15)
    PRIMARY KEY (run_id, signal_id)
);

CREATE TABLE trades (
    run_id       BIGINT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
    trade_no     INTEGER NOT NULL,
    signal_id    TEXT NOT NULL,
    entry_time   TIMESTAMPTZ NOT NULL,
    entry_price  NUMERIC NOT NULL,
    exit_time    TIMESTAMPTZ NOT NULL,
    exit_price   NUMERIC NOT NULL,
    pnl          NUMERIC NOT NULL,
    data         JSONB NOT NULL,          -- the full trade (§19)
    PRIMARY KEY (run_id, trade_no),
    CHECK (exit_time >= entry_time)
);

CREATE TRIGGER signals_immutable BEFORE UPDATE ON signals FOR EACH ROW EXECUTE FUNCTION forbid_change();
CREATE TRIGGER trades_immutable BEFORE UPDATE ON trades FOR EACH ROW EXECUTE FUNCTION forbid_change();
