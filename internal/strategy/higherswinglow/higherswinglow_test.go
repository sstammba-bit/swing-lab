package higherswinglow_test

import (
	"strings"
	"testing"
	"time"

	"swing-lab/internal/candle"
	"swing-lab/internal/engine"
	"swing-lab/internal/schema"
	"swing-lab/internal/strategy"
	_ "swing-lab/internal/strategy/higherswinglow"
	"swing-lab/internal/swing"
)

var t0 = time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)

// bars builds hourly candles from lows; high = low+2, close = low+1
// unless closes are given.
func bars(lows []float64, closes map[int]float64) []candle.Candle {
	cs := make([]candle.Candle, len(lows))
	for i, l := range lows {
		c := l + 1
		if v, ok := closes[i]; ok {
			c = v
		}
		s := t0.Add(time.Duration(i) * time.Hour)
		cs[i] = candle.Candle{Instrument: "X", Interval: "1h", Start: s, End: s.Add(time.Hour), Open: l + 1, High: l + 2, Low: l,
			Close: c, Status: candle.Closed}
	}
	return cs
}

func run(t *testing.T, cs []candle.Candle, p schema.Values) []strategy.Signal {
	t.Helper()
	st, _, err := strategy.Build("higher_swing_low", p, strategy.Meta{Key: "k", Instrument: "X", Interval: "1h", Source: "file:1"})
	if err != nil {
		t.Fatal(err)
	}
	a, err := engine.Analyse(swing.Config{Before: 1, After: 1, Method: swing.Pivot, Types: "low"}, "k", cs, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	return a.Signals
}

func indexes(ss []strategy.Signal) []int {
	var out []int
	for _, s := range ss {
		out = append(out, s.Index)
	}
	return out
}

func eq(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// Pivot 1/1 swing lows at 1 (5), 3 (7), 5 (6), 7 (8), 9 (9).
var lows = []float64{10, 5, 10, 7, 10, 6, 10, 8, 12, 9, 13}

func TestHigherSwingLowAtConfirmation(t *testing.T) {
	cs := bars(lows, nil)
	ss := run(t, cs, nil)
	// 5→7 higher (S2 confirmed at 4), 7→6 lower, 6→8 higher (8), 8→9 higher (10).
	if got := indexes(ss); !eq(got, []int{4, 8, 10}) {
		t.Fatalf("signals at %v", got)
	}
	s := ss[0]
	if s.Label != "Potential bullish restart" || s.Type != "buy" || !s.Time.Equal(cs[4].End) || s.Price != cs[4].Close {
		t.Fatalf("signal: %+v", s)
	}
	// Criterion 9: generated at S2's confirmation, not at its swing time.
	if len(s.Swings) != 2 || s.Swings[0].Price != 5 || s.Swings[1].Price != 7 || !s.Swings[1].SwingTime.Equal(cs[3].Start) ||
		!s.Time.Equal(s.Swings[1].ConfirmTime) || !s.Time.After(s.Swings[1].SwingTime) {
		t.Fatalf("swings: %+v", s.Swings)
	}
	// §15 fields.
	if s.Strategy != "higher_swing_low" || s.Instrument != "X" || s.Interval != "1h" || s.Source != "file:1" ||
		s.Params.Get("min_diff_pct") != "0" || !strings.Contains(s.Explanation, "Higher swing low") || s.Level != 9 {
		t.Fatalf("signal fields: %+v", s)
	}
	// Deterministic ids (criterion 16).
	if again := run(t, cs, nil); again[0].ID != s.ID || again[1].ID == s.ID {
		t.Fatal("ids not deterministic / unique")
	}
}

func TestRequirementsExample(t *testing.T) {
	// §13: first swing low 100, second 105 → potential bullish restart.
	ss := run(t, bars([]float64{110, 100, 110, 105, 110}, nil), schema.Values{"label": "Potential buy signal"})
	if len(ss) != 1 || ss[0].Swings[0].Price != 100 || ss[0].Swings[1].Price != 105 || ss[0].Label != "Potential buy signal" {
		t.Fatalf("%+v", ss)
	}
}

func TestStaticRules(t *testing.T) {
	cs := bars(lows, nil)
	if got := indexes(run(t, cs, schema.Values{"min_diff_pct": "30"})); !eq(got, []int{4, 8}) { // 8→9 is +12.5%
		t.Fatalf("min %%: %v", got)
	}
	if got := indexes(run(t, cs, schema.Values{"min_diff_abs": "1.5"})); !eq(got, []int{4, 8}) {
		t.Fatalf("min abs: %v", got)
	}
	if got := indexes(run(t, cs, schema.Values{"min_gap": "3"})); len(got) != 0 { // all pairs are 2 apart
		t.Fatalf("min gap: %v", got)
	}
	if got := indexes(run(t, cs, schema.Values{"max_gap": "1"})); len(got) != 0 {
		t.Fatalf("max gap: %v", got)
	}
}

func TestCloseRuleWaitsForLaterCandle(t *testing.T) {
	// S1 5 @1, S2 7 @3 (candle high 9); the confirming candle 4 closes at
	// 8.5 (below 9), candle 5 closes at 11 → signal on candle 5.
	cs := bars([]float64{10, 5, 10, 7, 7.5, 10, 12}, map[int]float64{4: 8.5})
	if got := indexes(run(t, cs, nil)); !eq(got, []int{4}) {
		t.Fatalf("no rule: %v", got)
	}
	ss := run(t, cs, schema.Values{"close_above_s2_high": "yes"})
	if got := indexes(ss); !eq(got, []int{5}) || !strings.Contains(ss[0].Explanation, "above the S2 candle high 9") {
		t.Fatalf("close rule: %v %+v", got, ss)
	}
	if got := indexes(run(t, cs, schema.Values{"close_above_s2_high": "yes", "confirm_within": "0"})); len(got) != 0 {
		t.Fatalf("expired setup still signalled: %v", got)
	}
	vol := 50.0
	cs[5].Volume = &vol
	if got := indexes(run(t, cs, schema.Values{"min_volume": "100"})); len(got) != 0 {
		t.Fatalf("volume rule: %v", got)
	}
}

func TestBadParams(t *testing.T) {
	if _, _, err := strategy.Build("higher_swing_low", schema.Values{"min_gap": "5", "max_gap": "2"}, strategy.Meta{}); err == nil {
		t.Fatal("max < min accepted")
	}
	if _, _, err := strategy.Build("higher_swing_low", schema.Values{"min_diff_pct": "-1"}, strategy.Meta{}); err == nil {
		t.Fatal("negative accepted")
	}
}
