// Package engine is the one pipeline every mode uses (TASK-001 §1):
// closed candles go in one at a time, in time order, and each step returns
// what became known when that candle closed. Historical analysis replays a
// stored dataset through it; backtests and live monitoring (later phases)
// add their sinks on top. Nothing here knows which connector produced the
// candles.
package engine

import (
	"fmt"
	"time"

	"swing-lab/internal/candle"
	"swing-lab/internal/strategy"
	"swing-lab/internal/swing"
)

// Step is what the pipeline learned when one candle closed.
type Step struct {
	Index   int // position in the stream (0-based)
	Candle  candle.Candle
	Swings  []swing.Swing     // swings confirmed by this candle
	Signals []strategy.Signal // strategy signals generated on this candle
}

// Pipeline holds the per-stream state.
type Pipeline struct {
	det   *swing.Detector
	strat strategy.Strategy // optional
	hist  strategy.History
	n     int
}

// New builds a pipeline. key identifies the candle stream
// (source/instrument/interval) and makes event ids deterministic. strat
// may be nil (swings only).
func New(cfg swing.Config, key string, strat strategy.Strategy) (*Pipeline, error) {
	det, err := swing.New(cfg, key)
	if err != nil {
		return nil, err
	}
	return &Pipeline{det: det, strat: strat}, nil
}

// Push feeds the next closed candle. The strategy sees only this candle,
// earlier candles and swings confirmed up to now.
func (p *Pipeline) Push(c candle.Candle) (Step, error) {
	sw, err := p.det.Push(c)
	if err != nil {
		return Step{}, fmt.Errorf("candle %s: %w", c.Start.Format(time.RFC3339), err)
	}
	st := Step{Index: p.n, Candle: c, Swings: sw}
	p.n++
	p.hist.Candles = append(p.hist.Candles, c)
	for _, s := range sw {
		if s.Type == swing.Low {
			p.hist.Lows = append(p.hist.Lows, s)
		} else {
			p.hist.Highs = append(p.hist.Highs, s)
		}
	}
	if p.strat != nil {
		st.Signals = p.strat.OnCandle(c, st.Index, sw, &p.hist)
	}
	return st, nil
}

// Period limits a run to dates in the source timezone; both ends are
// inclusive, empty = open.
type Period struct {
	From string `json:"from,omitempty"` // YYYY-MM-DD
	To   string `json:"to,omitempty"`
}

// Filter keeps the candles whose start falls in the period.
func (p Period) Filter(cs []candle.Candle, loc *time.Location) ([]candle.Candle, error) {
	if p.From == "" && p.To == "" {
		return cs, nil
	}
	var from, to time.Time
	if p.From != "" {
		d, err := time.ParseInLocation("2006-01-02", p.From, loc)
		if err != nil {
			return nil, fmt.Errorf("period start %q: use YYYY-MM-DD", p.From)
		}
		from = d
	}
	if p.To != "" {
		d, err := time.ParseInLocation("2006-01-02", p.To, loc)
		if err != nil {
			return nil, fmt.Errorf("period end %q: use YYYY-MM-DD", p.To)
		}
		to = d.AddDate(0, 0, 1)
	}
	if !from.IsZero() && !to.IsZero() && !to.After(from) {
		return nil, fmt.Errorf("period end is before its start")
	}
	var out []candle.Candle
	for _, c := range cs {
		if (from.IsZero() || !c.Start.Before(from)) && (to.IsZero() || c.Start.Before(to)) {
			out = append(out, c)
		}
	}
	return out, nil
}

// Analysis is the result of a historical analysis (§2.2) or backtest.
type Analysis struct {
	Candles []candle.Candle   // the candles processed, in order
	Swings  []swing.Swing     // in confirmation order
	Signals []strategy.Signal // in time order
	Lows    int
	Highs   int
}

// Sim is a backtest simulator driven candle by candle (package backtest).
// BeforeClose runs while the candle is forming (fills at its open,
// intrabar stops/targets), AfterClose once it has closed, with what the
// pipeline learned from it.
type Sim interface {
	BeforeClose(c candle.Candle, index int)
	AfterClose(st Step)
	Finish(last candle.Candle, index int)
}

// Analyse replays candles through a new pipeline; strat and sim may be nil.
func Analyse(cfg swing.Config, key string, cs []candle.Candle, strat strategy.Strategy, sim Sim) (*Analysis, error) {
	p, err := New(cfg, key, strat)
	if err != nil {
		return nil, err
	}
	a := &Analysis{Candles: cs}
	for i, c := range cs {
		if sim != nil {
			sim.BeforeClose(c, i)
		}
		st, err := p.Push(c)
		if err != nil {
			return nil, err
		}
		for _, s := range st.Swings {
			if s.Type == swing.Low {
				a.Lows++
			} else {
				a.Highs++
			}
		}
		a.Swings = append(a.Swings, st.Swings...)
		a.Signals = append(a.Signals, st.Signals...)
		if sim != nil {
			sim.AfterClose(st)
		}
	}
	if sim != nil && len(cs) > 0 {
		sim.Finish(cs[len(cs)-1], len(cs)-1)
	}
	return a, nil
}
