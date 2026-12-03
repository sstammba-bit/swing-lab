// Package runner turns a stored dataset and a configuration into an
// immutable run: it loads the candles, replays them through the engine and
// stores the result together with a full snapshot of what was used (§22:
// dataset, instrument, period, interval, swing configuration …).
package runner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"swing-lab/internal/backtest"
	"swing-lab/internal/engine"
	"swing-lab/internal/schema"
	"swing-lab/internal/store"
	"swing-lab/internal/strategy"
	"swing-lab/internal/swing"
)

// StrategySpec names a strategy and its parameters.
type StrategySpec struct {
	Name   string        `json:"name"`
	Params schema.Values `json:"params"`
}

// Spec is what the user chooses for a run: swings, optionally a strategy
// (signals) and optionally a backtest (simulated trades; needs a strategy).
type Spec struct {
	Swing    swing.Config     `json:"swing"`
	Strategy *StrategySpec    `json:"strategy,omitempty"`
	Backtest *backtest.Config `json:"backtest,omitempty"`
	Period   engine.Period    `json:"period"`
}

// DatasetRef identifies the data a run used.
type DatasetRef struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Instrument string `json:"instrument"`
	AssetType  string `json:"asset_type"`
	Interval   string `json:"interval"`
	SourceID   string `json:"source_id"`
	SourceName string `json:"source_name"`
	SourceTZ   string `json:"source_tz"`
}

// Snapshot is stored with every run (§22: dataset, instrument, period,
// interval, swing and strategy configuration, entry/exit rules, costs).
type Snapshot struct {
	Mode     string           `json:"mode"`
	Dataset  DatasetRef       `json:"dataset"`
	Period   engine.Period    `json:"period"`
	Swing    swing.Config     `json:"swing"`
	Strategy *StrategySpec    `json:"strategy,omitempty"`
	Backtest *backtest.Config `json:"backtest,omitempty"`
}

// Hash identifies the configuration (dataset + period + swing settings), so
// identical runs can be recognised in comparisons.
func (s Snapshot) Hash() string {
	b, _ := json.Marshal(s)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:8])
}

// StreamKey names a dataset's candle stream for deterministic event ids.
func StreamKey(d *store.Dataset) string {
	return d.SourceID + "/" + d.Instrument + "/" + string(d.Interval)
}

var ErrNoCandles = errors.New("no candles in the chosen period")

var ErrBacktestNeedsStrategy = errors.New("a backtest needs a strategy to produce signals")

// Analyse runs a historical analysis (§2.2) — or, with a backtest
// configuration, a backtest (§2.3) — and stores it as a new run.
func Analyse(ctx context.Context, st *store.Store, datasetID int64, spec Spec, name, user string) (int64, error) {
	cfg, err := spec.Swing.Normalize()
	if err != nil {
		return 0, err
	}
	if spec.Backtest != nil && spec.Strategy == nil {
		return 0, ErrBacktestNeedsStrategy
	}
	d, err := st.Dataset(ctx, datasetID)
	if err != nil {
		return 0, err
	}
	loc, err := time.LoadLocation(d.SourceTZ)
	if err != nil {
		loc = time.UTC
	}
	all, err := st.Candles(ctx, d, 0, 0)
	if err != nil {
		return 0, err
	}
	cs, err := spec.Period.Filter(all, loc)
	if err != nil {
		return 0, err
	}
	if len(cs) == 0 {
		return 0, ErrNoCandles
	}
	key := StreamKey(d)
	var strat strategy.Strategy
	if spec.Strategy != nil {
		var vals schema.Values
		strat, vals, err = strategy.Build(spec.Strategy.Name, spec.Strategy.Params, strategy.Meta{Key: key,
			Instrument: d.Instrument, Interval: string(d.Interval), Source: d.SourceID, Loc: loc})
		if err != nil {
			return 0, err
		}
		spec.Strategy = &StrategySpec{Name: spec.Strategy.Name, Params: vals}
	}
	mode := "analysis"
	var sim *backtest.Sim
	var esim engine.Sim
	if spec.Backtest != nil {
		mode = "backtest"
		sim = backtest.New(*spec.Backtest)
		esim = sim
	}
	a, err := engine.Analyse(cfg, key, cs, strat, esim)
	if err != nil {
		return 0, err
	}
	res := store.RunResult{Swings: a.Swings, Signals: a.Signals}
	if sim != nil {
		res.Trades = sim.Trades
		res.Metrics = sim.Metrics()
	}
	snap := Snapshot{Mode: mode, Period: spec.Period, Swing: cfg, Strategy: spec.Strategy, Backtest: spec.Backtest, Dataset: DatasetRef{
		ID: d.ID, Name: d.Name, Instrument: d.Instrument, AssetType: d.AssetType, Interval: string(d.Interval),
		SourceID: d.SourceID, SourceName: d.SourceName, SourceTZ: d.SourceTZ}}
	b, err := json.Marshal(snap)
	if err != nil {
		return 0, err
	}
	first, last := cs[0].Start, cs[len(cs)-1].Start
	return st.CreateRun(ctx, &store.Run{Mode: mode, DatasetID: d.ID, Name: name, Config: b, ConfigHash: snap.Hash(),
		CandleCount: len(cs), FirstStart: &first, LastStart: &last, SwingLows: a.Lows, SwingHighs: a.Highs}, res, user)
}
