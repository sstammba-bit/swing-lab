package backtest_test

import (
	"math"
	"math/rand"
	"testing"
	"time"

	"swing-lab/internal/backtest"
	"swing-lab/internal/candle"
	"swing-lab/internal/engine"
	"swing-lab/internal/schema"
	"swing-lab/internal/strategy"
	_ "swing-lab/internal/strategy/higherswinglow"
	"swing-lab/internal/swing"
)

var t0 = time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)

// ohlc: S1 low 5 @1, S2 low 7 @3 (candle high 9) → buy signal at the close
// of candle 4; swing high 20 @6 confirmed at the close of 7.
var ohlc = [][4]float64{
	{11, 12, 10, 11},
	{7, 8, 5, 6},
	{10, 12, 9, 11},
	{8, 9, 7, 8},
	{10, 13, 9.5, 12},
	{12.5, 14, 12, 13.5},
	{13.5, 20, 13, 19},
	{18, 19, 16, 17},
}

func candles(rows [][4]float64) []candle.Candle {
	cs := make([]candle.Candle, len(rows))
	for i, r := range rows {
		s := t0.Add(time.Duration(i) * time.Hour)
		cs[i] = candle.Candle{Instrument: "X", Interval: "1h", Start: s, End: s.Add(time.Hour), Open: r[0], High: r[1], Low: r[2],
			Close: r[3], Status: candle.Closed}
	}
	return cs
}

func run(t *testing.T, cs []candle.Candle, v schema.Values, sw swing.Config) (*engine.Analysis, []backtest.Trade, backtest.Metrics) {
	t.Helper()
	cfg, err := backtest.FromValues(v)
	if err != nil {
		t.Fatal(err)
	}
	st, _, err := strategy.Build("higher_swing_low", nil, strategy.Meta{Key: "k"})
	if err != nil {
		t.Fatal(err)
	}
	sim := backtest.New(cfg)
	a, err := engine.Analyse(sw, "k", cs, st, sim)
	if err != nil {
		t.Fatal(err)
	}
	return a, sim.Trades, sim.Metrics()
}

var pivot1 = swing.Config{Before: 1, After: 1, Method: swing.Pivot}

func base(extra map[string]string) schema.Values {
	v := schema.Values{"capital": "1000", "sizing": "qty", "quantity": "10", "fee_pct": "0", "slippage_pct": "0"}
	for k, x := range extra {
		v[k] = x
	}
	return v
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func one(t *testing.T, trades []backtest.Trade) backtest.Trade {
	t.Helper()
	if len(trades) != 1 {
		t.Fatalf("%d trades: %+v", len(trades), trades)
	}
	return trades[0]
}

func TestNextOpenEntrySwingHighExit(t *testing.T) {
	cs := candles(ohlc)
	a, trades, m := run(t, cs, base(nil), pivot1)
	if len(a.Signals) != 1 || a.Signals[0].Index != 4 {
		t.Fatalf("signals: %+v", a.Signals)
	}
	tr := one(t, trades)
	if tr.EntryIndex != 5 || tr.EntryPrice != 12.5 || !tr.EntryTime.Equal(cs[5].Start) ||
		tr.ExitIndex != 7 || tr.ExitPrice != 17 || !tr.ExitTime.Equal(cs[7].End) || !near(tr.PnL, 45) || !near(tr.ReturnPct, 36) {
		t.Fatalf("trade: %+v", tr)
	}
	if len(tr.SwingIDs) != 3 || tr.SignalID != a.Signals[0].ID {
		t.Fatalf("related swings: %+v", tr)
	}
	if m.Trades != 1 || m.Wins != 1 || m.Signals != 1 || !near(m.Net, 45) || !near(m.FinalCapital, 1045) || !near(m.ReturnPct, 4.5) ||
		m.WinRate != 100 {
		t.Fatalf("metrics: %+v", m)
	}
}

func TestCosts(t *testing.T) {
	_, trades, m := run(t, candles(ohlc), base(map[string]string{"fee_pct": "0.1", "spread": "0.2"}), pivot1)
	tr := one(t, trades)
	// Fill 12.5 + 0.1 = 12.6, exit 17 − 0.1 = 16.9; fees 0.126 + 0.169.
	if !near(tr.EntryPrice, 12.6) || !near(tr.ExitPrice, 16.9) || !near(tr.Fees, 0.295) || !near(tr.Slippage, 2) ||
		!near(tr.PnL, 42.705) || !near(m.FinalCapital, 1042.705) {
		t.Fatalf("trade: %+v", tr)
	}
	_, trades, _ = run(t, candles(ohlc), base(map[string]string{"slippage_pct": "1"}), pivot1)
	if tr := one(t, trades); !near(tr.EntryPrice, 12.625) || !near(tr.ExitPrice, 16.83) {
		t.Fatalf("slippage: %+v", tr)
	}
}

func TestEntryRules(t *testing.T) {
	cs := candles(ohlc)
	_, trades, _ := run(t, cs, base(map[string]string{"entry": "confirm_close"}), pivot1)
	if tr := one(t, trades); tr.EntryIndex != 4 || tr.EntryPrice != 12 || !tr.EntryTime.Equal(cs[4].End) {
		t.Fatalf("confirm close: %+v", tr)
	}
	// Break above the S2 candle high (9): candle 5 opens at 12.5 above it.
	_, trades, _ = run(t, cs, base(map[string]string{"entry": "break_above"}), pivot1)
	if tr := one(t, trades); tr.EntryIndex != 5 || tr.EntryPrice != 12.5 {
		t.Fatalf("break above: %+v", tr)
	}
	// Never breaks out → expires.
	rows := append([][4]float64{}, ohlc[:5]...)
	rows = append(rows, [4]float64{8.5, 8.8, 8, 8.2}, [4]float64{8.2, 8.9, 8.1, 8.5})
	_, trades, m := run(t, candles(rows), base(map[string]string{"entry": "break_above", "entry_within": "2"}), pivot1)
	if len(trades) != 0 || m.ExpiredEntries != 1 {
		t.Fatalf("expired: %+v %+v", trades, m)
	}
}

func TestExitRules(t *testing.T) {
	// Stop and target both touched in candle 6 → stop first (conservative).
	rows := append([][4]float64{}, ohlc...)
	rows[6] = [4]float64{13.5, 20, 11, 19}
	_, trades, _ := run(t, candles(rows), base(map[string]string{"stop_pct": "10", "target_pct": "20"}), pivot1)
	if tr := one(t, trades); tr.ExitIndex != 6 || !near(tr.ExitPrice, 11.25) || tr.ExitReason != "stop loss 10%" {
		t.Fatalf("stop: %+v", tr)
	}
	_, trades, _ = run(t, candles(ohlc), base(map[string]string{"target_pct": "20"}), pivot1)
	if tr := one(t, trades); tr.ExitIndex != 6 || !near(tr.ExitPrice, 15) {
		t.Fatalf("target: %+v", tr)
	}
	_, trades, _ = run(t, candles(ohlc), base(map[string]string{"exit_swing_high": "no", "max_candles": "1"}), pivot1)
	if tr := one(t, trades); tr.ExitIndex != 6 || tr.ExitPrice != 19 {
		t.Fatalf("max candles: %+v", tr)
	}
	_, trades, _ = run(t, candles(ohlc), base(map[string]string{"exit_swing_high": "no"}), pivot1)
	if tr := one(t, trades); tr.ExitIndex != 7 || tr.ExitPrice != 17 || tr.ExitReason != "end of data" {
		t.Fatalf("end of data: %+v", tr)
	}
	// Trailing 10% below the highest high: after candle 6 (high 20) the
	// stop is 18; candle 7 opens at 18 and trades down to 16 → out at 18.
	_, trades, _ = run(t, candles(ohlc), base(map[string]string{"exit_swing_high": "no", "trailing_pct": "10"}), pivot1)
	if tr := one(t, trades); tr.ExitIndex != 7 || !near(tr.ExitPrice, 18) {
		t.Fatalf("trailing: %+v", tr)
	}
}

func TestSizingAndLimits(t *testing.T) {
	_, trades, _ := run(t, candles(ohlc), base(map[string]string{"sizing": "pct", "size_pct": "50"}), pivot1)
	if tr := one(t, trades); !near(tr.Quantity, 40) { // 500 / 12.5
		t.Fatalf("pct sizing: %+v", tr)
	}
	_, trades, m := run(t, candles(ohlc), base(map[string]string{"quantity": "1000"}), pivot1)
	if len(trades) != 0 || m.SkippedSignals != 1 {
		t.Fatalf("not enough cash: %+v", m)
	}
	if _, err := backtest.FromValues(schema.Values{"direction": "short"}); err == nil {
		t.Fatal("short accepted")
	}
	if _, err := backtest.FromValues(schema.Values{"entry": "whenever"}); err == nil {
		t.Fatal("bad entry accepted")
	}
}

// TestNoLookAhead (criteria 9, 10): on random data every trade is entered
// at or after its signal, every signal at or after its S2 confirmation, and
// a backtest on a prefix yields exactly the full run's trades that closed
// within the prefix (except the one force-closed at the prefix end).
func TestNoLookAhead(t *testing.T) {
	r := rand.New(rand.NewSource(11))
	var rows [][4]float64
	p := 100.0
	for i := 0; i < 1500; i++ {
		o := p
		c := o + r.NormFloat64()
		rows = append(rows, [4]float64{o, math.Max(o, c) + r.Float64(), math.Min(o, c) - r.Float64(), c})
		p = c
	}
	cs := candles(rows)
	sw := swing.Config{Before: 3, After: 3, Method: swing.Pivot}
	v := base(map[string]string{"sizing": "pct", "size_pct": "100", "stop_pct": "3", "trailing_pct": "4", "fee_pct": "0.1"})
	a, full, _ := run(t, cs, v, sw)
	if len(full) < 5 {
		t.Fatalf("only %d trades", len(full))
	}
	sig := map[string]strategy.Signal{}
	for _, s := range a.Signals {
		sig[s.ID] = s
		if s.Time.Before(s.Swings[1].ConfirmTime) {
			t.Fatalf("signal before confirmation: %+v", s)
		}
	}
	for _, tr := range full {
		s := sig[tr.SignalID]
		if tr.EntryIndex <= s.Index || tr.EntryTime.Before(s.Time) {
			t.Fatalf("trade %d entered before its signal", tr.No)
		}
	}
	for _, n := range []int{300, 777, 1200} {
		_, part, _ := run(t, cs[:n], v, sw)
		var want []backtest.Trade
		for _, tr := range full {
			if tr.ExitIndex < n-1 {
				want = append(want, tr)
			}
		}
		got := part
		if len(got) > 0 && got[len(got)-1].ExitReason == "end of data" {
			got = got[:len(got)-1]
		}
		if len(got) != len(want) {
			t.Fatalf("n=%d: %d trades, want %d", n, len(got), len(want))
		}
		for i := range want {
			if got[i].EntryIndex != want[i].EntryIndex || got[i].ExitIndex != want[i].ExitIndex || !near(got[i].PnL, want[i].PnL) {
				t.Fatalf("n=%d trade %d differs: %+v vs %+v", n, i, got[i], want[i])
			}
		}
	}
}
