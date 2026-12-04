// Package higherswinglow is the first strategy (§13–14): when a swing low
// is confirmed above the previous confirmed swing low, it signals a
// potential bullish restart — at the confirmation (or later, when optional
// close rules are met), never at the earlier swing time.
package higherswinglow

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"swing-lab/internal/candle"
	"swing-lab/internal/schema"
	"swing-lab/internal/strategy"
	"swing-lab/internal/swing"
)

const Name = "higher_swing_low"

func init() {
	g1, g2 := "Signal", "Optional confirmation rules (§14) — 0 / no = off"
	yesNo := []schema.Option{schema.O("no", "no"), schema.O("yes", "yes")}
	strategy.Register(strategy.Factory{
		Name:  Name,
		Label: "Higher swing low",
		Description: "Signals when a confirmed swing low (S2) is higher than the previous confirmed swing low (S1). " +
			"The signal time is S2's confirmation, or the later candle on which the enabled close rules are met.",
		Params: []schema.Field{
			{Name: "label", Help: "Name given to the signals, shown on the chart, in lists and exports.", Label: "Signal name", Kind: schema.Select, Default: "Potential bullish restart", Group: g1,
				Options: schema.Opts("Potential bullish restart", "Potential buy signal")},
			{Name: "min_diff_pct", Help: "Signal only if S2 is at least this % above S1. 0 = any higher low counts.", Label: "S2 above S1 by at least (%)", Kind: schema.Number, Default: "0", Group: g2},
			{Name: "min_diff_abs", Help: "Signal only if S2 is at least this many price points above S1. 0 = off.", Label: "S2 above S1 by at least (price)", Kind: schema.Number, Default: "0", Group: g2},
			{Name: "min_gap", Help: "Signal only if at least this many candles lie between S1 and S2. 0 = off.", Label: "Min candles between S1 and S2", Kind: schema.Number, Default: "0", Group: g2},
			{Name: "max_gap", Help: "Signal only if at most this many candles lie between S1 and S2. 0 = off.", Label: "Max candles between S1 and S2", Kind: schema.Number, Default: "0", Group: g2},
			{Name: "close_above_s2_high", Help: "Wait for a candle that closes above the high of the S2 candle; the signal comes at that candle's close.", Label: "Close above the high of the S2 candle", Kind: schema.Select, Default: "no", Options: yesNo, Group: g2},
			{Name: "close_above_prev_high", Label: "Close above the previous swing high", Kind: schema.Select, Default: "no", Options: yesNo, Group: g2,
				Help: "Wait for a candle that closes above the previous swing high (the last confirmed swing high formed before S2)."},
			{Name: "min_volume", Help: "Signal only if the signal candle's volume is at least this. 0 = off. Needs a volume column.", Label: "Signal candle volume at least", Kind: schema.Number, Default: "0", Group: g2},
			{Name: "confirm_within", Label: "Close rules: wait at most (candles)", Kind: schema.Number, Default: "10", Group: g2,
				Help: "With a close rule: how many candles after S2's confirmation to wait. The setup is dropped after that, or earlier when a new swing low is confirmed."},
		},
		New: newStrategy,
	})
}

type params struct {
	label                      string
	minDiffPct, minDiffAbs     float64
	minGap, maxGap             int
	aboveS2High, abovePrevHigh bool
	minVolume                  float64
	confirmWithin              int
}

func parse(v schema.Values) (params, error) {
	var p params
	var errs []string
	f := func(name string) float64 {
		x, err := strconv.ParseFloat(v.Get(name), 64)
		if err != nil || x < 0 || math.IsNaN(x) || math.IsInf(x, 0) {
			errs = append(errs, name+" must be a number ≥ 0")
		}
		return x
	}
	i := func(name string) int {
		x, err := strconv.Atoi(v.Get(name))
		if err != nil || x < 0 {
			errs = append(errs, name+" must be a whole number ≥ 0")
		}
		return x
	}
	p.label = v.Get("label")
	p.minDiffPct, p.minDiffAbs = f("min_diff_pct"), f("min_diff_abs")
	p.minGap, p.maxGap = i("min_gap"), i("max_gap")
	p.aboveS2High, p.abovePrevHigh = v.Get("close_above_s2_high") == "yes", v.Get("close_above_prev_high") == "yes"
	p.minVolume = f("min_volume")
	p.confirmWithin = i("confirm_within")
	if p.maxGap > 0 && p.maxGap < p.minGap {
		errs = append(errs, "max candles between S1 and S2 is below the minimum")
	}
	if len(errs) > 0 {
		return p, fmt.Errorf("higher swing low: %s", strings.Join(errs, "; "))
	}
	return p, nil
}

type setup struct {
	s1, s2   swing.Swing
	deadline int // last candle index on which close rules may still be met
	why      string
}

type hsl struct {
	p    params
	raw  schema.Values
	meta strategy.Meta
	prev *swing.Swing // last confirmed swing low
	wait *setup
}

func newStrategy(v schema.Values, m strategy.Meta) (strategy.Strategy, error) {
	p, err := parse(v)
	if err != nil {
		return nil, err
	}
	return &hsl{p: p, raw: v, meta: m}, nil
}

func (s *hsl) OnCandle(c candle.Candle, idx int, confirmed []swing.Swing, h *strategy.History) []strategy.Signal {
	for _, sw := range confirmed {
		if sw.Type != swing.Low {
			continue
		}
		s2 := sw
		// A new swing low replaces any setup still waiting for its close rules.
		s.wait = nil
		if s.prev != nil {
			if why, ok := s.pair(*s.prev, s2); ok {
				s.wait = &setup{s1: *s.prev, s2: s2, deadline: idx + s.p.confirmWithin, why: why}
			}
		}
		s.prev = &s2
	}
	if s.wait == nil {
		return nil
	}
	extra, ok := s.closeRules(c, h)
	if !ok {
		if idx >= s.wait.deadline {
			s.wait = nil
		}
		return nil
	}
	w := s.wait
	s.wait = nil
	explain := w.why + fmt.Sprintf("; S2 confirmed at the close of the candle starting %s", s.meta.Fmt(h.Candles[w.s2.ConfirmIndex].Start))
	if extra != "" {
		explain += "; " + extra
	}
	explain += fmt.Sprintf(". Signal at the close of the candle starting %s (%g).", s.meta.Fmt(c.Start), c.Close)
	return []strategy.Signal{{
		ID:       strategy.ID(s.meta, Name, s.raw, w.s1.ID, w.s2.ID),
		Strategy: Name, Label: s.p.label, Type: "buy",
		Instrument: s.meta.Instrument, Interval: s.meta.Interval, Source: s.meta.Source,
		Time: c.End, Index: idx, Price: c.Close, Level: h.Candles[w.s2.CentreIndex].High,
		Swings: []strategy.SwingRef{strategy.Ref(w.s1), strategy.Ref(w.s2)},
		Params: s.raw, Explanation: explain,
	}}
}

// pair applies the basic condition and the rules that depend only on the
// two swings.
func (s *hsl) pair(s1, s2 swing.Swing) (string, bool) {
	if !(s2.Price > s1.Price) {
		return "", false
	}
	diff := s2.Price - s1.Price
	pct := diff / s1.Price * 100
	gap := s2.CentreIndex - s1.CentreIndex
	if pct < s.p.minDiffPct || diff < s.p.minDiffAbs || gap < s.p.minGap || (s.p.maxGap > 0 && gap > s.p.maxGap) {
		return "", false
	}
	return fmt.Sprintf("Higher swing low: S2 %s at %g is above S1 %s at %g (+%g, +%.2f%%, %d candles apart)",
		s.meta.Fmt(s2.SwingTime), s2.Price, s.meta.Fmt(s1.SwingTime), s1.Price, round(diff), pct, gap), true
}

// closeRules checks the rules that need a closing price (and volume).
func (s *hsl) closeRules(c candle.Candle, h *strategy.History) (string, bool) {
	var notes []string
	if s.p.aboveS2High {
		lvl := h.Candles[s.wait.s2.CentreIndex].High
		if !(c.Close > lvl) {
			return "", false
		}
		notes = append(notes, fmt.Sprintf("close %g above the S2 candle high %g", c.Close, lvl))
	}
	if s.p.abovePrevHigh {
		var ph *swing.Swing
		for i := len(h.Highs) - 1; i >= 0; i-- {
			if h.Highs[i].SwingTime.Before(s.wait.s2.SwingTime) {
				ph = &h.Highs[i]
				break
			}
		}
		if ph == nil || !(c.Close > ph.Price) {
			return "", false
		}
		notes = append(notes, fmt.Sprintf("close %g above the previous swing high %g (%s)", c.Close, ph.Price, s.meta.Fmt(ph.SwingTime)))
	}
	if s.p.minVolume > 0 {
		if c.Volume == nil || *c.Volume < s.p.minVolume {
			return "", false
		}
		notes = append(notes, fmt.Sprintf("volume %g ≥ %g", *c.Volume, s.p.minVolume))
	}
	return strings.Join(notes, "; "), true
}

func round(x float64) float64 { return math.Round(x*1e8) / 1e8 }
