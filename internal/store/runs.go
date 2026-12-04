package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/lib/pq"

	"swing-lab/internal/backtest"
	"swing-lab/internal/strategy"
	"swing-lab/internal/swing"
)

// ---- analysis configurations (named, reusable) ----

type AnalysisConfig struct {
	ID        int64
	Name      string
	Config    json.RawMessage
	CreatedBy string
	UpdatedAt time.Time
}

// SaveAnalysisConfig creates or replaces the configuration with this name.
// Runs keep their own snapshot, so replacing one never changes a result.
// Configurations are visible to all users, but only their creator can
// replace or delete one.
func (s *Store) SaveAnalysisConfig(ctx context.Context, name string, cfg any, user string) error {
	b, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	res, err := s.DB.ExecContext(ctx, `INSERT INTO analysis_configs (name, config, created_by) VALUES ($1, $2, $3)
		ON CONFLICT (name) DO UPDATE SET config = EXCLUDED.config, updated_at = now()
		WHERE analysis_configs.created_by = EXCLUDED.created_by`, name, b, user)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("the configuration name %q is used by another user; choose another name", name)
	}
	return nil
}

func (s *Store) AnalysisConfigs(ctx context.Context) ([]*AnalysisConfig, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, name, config, created_by, updated_at FROM analysis_configs ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*AnalysisConfig
	for rows.Next() {
		c := &AnalysisConfig{}
		if err := rows.Scan(&c.ID, &c.Name, &c.Config, &c.CreatedBy, &c.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// DeleteAnalysisConfig deletes one of the owner's configurations.
func (s *Store) DeleteAnalysisConfig(ctx context.Context, id int64, owner string) error {
	return one(s.DB.ExecContext(ctx, `DELETE FROM analysis_configs WHERE id = $1 AND created_by = $2`, id, owner))
}

// ---- runs ----

// Run is one immutable analysis (or, later, backtest) of a dataset.
type Run struct {
	ID          int64
	Mode        string
	DatasetID   int64
	Name        string
	Config      json.RawMessage // full snapshot
	ConfigHash  string
	Status      string
	Error       string
	CandleCount int
	FirstStart  *time.Time
	LastStart   *time.Time
	SwingLows   int
	SwingHighs  int
	SignalCount int
	TradeCount  int
	Metrics     json.RawMessage // backtest metrics (nil for analyses)
	CreatedBy   string
	CreatedAt   time.Time
	FinishedAt  *time.Time
}

const runCols = `id, mode, dataset_id, name, config, config_hash, status, error, candle_count, first_start, last_start,
	swing_lows, swing_highs, signal_count, trade_count, metrics, created_by, created_at, finished_at`

func scanRun(sc interface{ Scan(...any) error }) (*Run, error) {
	r := &Run{}
	err := sc.Scan(&r.ID, &r.Mode, &r.DatasetID, &r.Name, &r.Config, &r.ConfigHash, &r.Status, &r.Error, &r.CandleCount,
		&r.FirstStart, &r.LastStart, &r.SwingLows, &r.SwingHighs, &r.SignalCount, &r.TradeCount, (*[]byte)(&r.Metrics), &r.CreatedBy,
		&r.CreatedAt, &r.FinishedAt)
	return r, err
}

// RunResult is everything a run produced.
type RunResult struct {
	Swings  []swing.Swing
	Signals []strategy.Signal
	Trades  []backtest.Trade
	Metrics any // nil for analyses
}

// CreateRun stores a finished run and its results in one transaction.
func (s *Store) CreateRun(ctx context.Context, r *Run, res RunResult, user string) (int64, error) {
	swings := res.Swings
	var metrics []byte
	if res.Metrics != nil {
		b, err := json.Marshal(res.Metrics)
		if err != nil {
			return 0, err
		}
		metrics = b
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var id int64
	if err := tx.QueryRowContext(ctx, `INSERT INTO runs (mode, dataset_id, name, config, config_hash, status, candle_count,
		first_start, last_start, swing_lows, swing_highs, signal_count, trade_count, metrics, created_by, finished_at)
		VALUES ($1, $2, $3, $4, $5, 'finished', $6, $7, $8, $9, $10, $11, $12, $13, $14, now()) RETURNING id`,
		r.Mode, r.DatasetID, r.Name, []byte(r.Config), r.ConfigHash, r.CandleCount, r.FirstStart, r.LastStart,
		r.SwingLows, r.SwingHighs, len(res.Signals), len(res.Trades), metrics, user).Scan(&id); err != nil {
		return 0, err
	}
	if len(swings) > 0 {
		stmt, err := tx.PrepareContext(ctx, pq.CopyIn("swings", "run_id", "swing_id", "type", "price", "swing_time",
			"confirm_time", "centre_index", "confirm_index"))
		if err != nil {
			return 0, err
		}
		for _, sw := range swings {
			if _, err := stmt.ExecContext(ctx, id, sw.ID, string(sw.Type), sw.Price, sw.SwingTime.UTC(), sw.ConfirmTime.UTC(),
				sw.CentreIndex, sw.ConfirmIndex); err != nil {
				stmt.Close()
				return 0, err
			}
		}
		if _, err := stmt.ExecContext(ctx); err != nil {
			stmt.Close()
			return 0, err
		}
		if err := stmt.Close(); err != nil {
			return 0, err
		}
	}
	for _, sg := range res.Signals {
		b, err := json.Marshal(sg)
		if err != nil {
			return 0, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO signals (run_id, signal_id, type, label, signal_time, price, candle_index, data)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`, id, sg.ID, sg.Type, sg.Label, sg.Time.UTC(), sg.Price, sg.Index, b); err != nil {
			return 0, err
		}
	}
	for _, t := range res.Trades {
		b, err := json.Marshal(t)
		if err != nil {
			return 0, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO trades (run_id, trade_no, signal_id, entry_time, entry_price, exit_time,
			exit_price, pnl, data) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`, id, t.No, t.SignalID, t.EntryTime.UTC(),
			t.EntryPrice, t.ExitTime.UTC(), t.ExitPrice, t.PnL, b); err != nil {
			return 0, err
		}
	}
	return id, tx.Commit()
}

// Signals returns a run's strategy signals in time order.
func (s *Store) Signals(ctx context.Context, runID int64) ([]strategy.Signal, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT data FROM signals WHERE run_id = $1 ORDER BY signal_time, signal_id`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []strategy.Signal
	for rows.Next() {
		var b []byte
		var sg strategy.Signal
		if err := rows.Scan(&b); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(b, &sg); err != nil {
			return nil, err
		}
		out = append(out, sg)
	}
	return out, rows.Err()
}

// Trades returns a run's simulated trades in order.
func (s *Store) Trades(ctx context.Context, runID int64) ([]backtest.Trade, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT data FROM trades WHERE run_id = $1 ORDER BY trade_no`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []backtest.Trade
	for rows.Next() {
		var b []byte
		var t backtest.Trade
		if err := rows.Scan(&b); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(b, &t); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) Run(ctx context.Context, id int64) (*Run, error) {
	r, err := scanRun(s.DB.QueryRowContext(ctx, `SELECT `+runCols+` FROM runs WHERE id = $1`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("run %d: %w", id, ErrNotFound)
	}
	return r, err
}

// Runs lists a dataset's runs, newest first.
func (s *Store) Runs(ctx context.Context, datasetID int64) ([]*Run, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+runCols+` FROM runs WHERE dataset_id = $1 ORDER BY created_at DESC, id DESC`, datasetID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Run
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) DeleteRun(ctx context.Context, id int64) error {
	return one(s.DB.ExecContext(ctx, `DELETE FROM runs WHERE id = $1`, id))
}

// Swings returns a run's swings in swing-time order.
func (s *Store) Swings(ctx context.Context, runID int64) ([]swing.Swing, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT swing_id, type, price::float8, swing_time, confirm_time, centre_index, confirm_index
		FROM swings WHERE run_id = $1 ORDER BY swing_time, type`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []swing.Swing
	for rows.Next() {
		var sw swing.Swing
		var typ string
		if err := rows.Scan(&sw.ID, &typ, &sw.Price, &sw.SwingTime, &sw.ConfirmTime, &sw.CentreIndex, &sw.ConfirmIndex); err != nil {
			return nil, err
		}
		sw.Type = swing.Type(typ)
		sw.SwingTime, sw.ConfirmTime = sw.SwingTime.UTC(), sw.ConfirmTime.UTC()
		out = append(out, sw)
	}
	return out, rows.Err()
}
