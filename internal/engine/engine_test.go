package engine

import (
	"math/rand"
	"testing"
	"time"

	"swing-lab/internal/candle"
	"swing-lab/internal/swing"
)

func randomWalk(n int, seed int64) []candle.Candle {
	r := rand.New(rand.NewSource(seed))
	t0 := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	price := 100.0
	cs := make([]candle.Candle, n)
	for i := range cs {
		o := price
		c := o + r.NormFloat64()
		h := max(o, c) + r.Float64()
		l := min(o, c) - r.Float64()
		price = c
		start := t0.Add(time.Duration(i) * time.Hour)
		cs[i] = candle.Candle{Instrument: "X", Interval: "1h", Start: start, End: start.Add(time.Hour),
			Open: o, High: h, Low: l, Close: c, Status: candle.Closed}
	}
	return cs
}

// TestNoLookAhead: analysing only the first n candles yields exactly the
// swings of the full run whose confirmation time is ≤ the end of candle n
// (criteria 6 and 10: nothing depends on later candles).
func TestNoLookAhead(t *testing.T) {
	cs := randomWalk(600, 7)
	for _, cfg := range []swing.Config{
		{Before: 3, After: 3, Method: swing.Strict},
		{Before: 5, After: 2, Method: swing.Pivot},
		{Before: 2, After: 8, Method: swing.Pivot, Types: "low"},
	} {
		full, err := Analyse(cfg, "k", cs, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(full.Swings) == 0 {
			t.Fatalf("%+v: no swings in a random walk", cfg)
		}
		for _, n := range []int{1, 10, 57, 200, 333, 599} {
			part, err := Analyse(cfg, "k", cs[:n], nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			end := cs[n-1].End
			var want []swing.Swing
			for _, s := range full.Swings {
				if !s.ConfirmTime.After(end) {
					want = append(want, s)
				}
			}
			if len(part.Swings) != len(want) {
				t.Fatalf("%+v n=%d: %d swings, want %d", cfg, n, len(part.Swings), len(want))
			}
			for i := range want {
				if part.Swings[i] != want[i] {
					t.Fatalf("%+v n=%d: swing %d differs: %+v vs %+v", cfg, n, i, part.Swings[i], want[i])
				}
			}
		}
	}
}

func TestStepsReportConfirmingCandle(t *testing.T) {
	cs := randomWalk(300, 3)
	p, err := New(swing.Config{Before: 2, After: 4, Method: swing.Pivot}, "k", nil)
	if err != nil {
		t.Fatal(err)
	}
	for i, c := range cs {
		st, err := p.Push(c)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range st.Swings {
			if s.ConfirmIndex != i || !s.ConfirmTime.Equal(c.End) || s.CentreIndex != i-4 {
				t.Fatalf("swing %+v reported at candle %d", s, i)
			}
		}
	}
}

func TestPeriodFilter(t *testing.T) {
	ny, _ := time.LoadLocation("America/New_York")
	var cs []candle.Candle
	for d := 1; d <= 10; d++ {
		s := time.Date(2024, 3, d, 0, 0, 0, 0, ny).UTC()
		cs = append(cs, candle.Candle{Start: s, End: s.Add(24 * time.Hour)})
	}
	got, err := Period{From: "2024-03-03", To: "2024-03-05"}.Filter(cs, ny)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || !got[0].Start.Equal(cs[2].Start) || !got[2].Start.Equal(cs[4].Start) {
		t.Fatalf("got %d candles: %+v", len(got), got)
	}
	if _, err := (Period{From: "2024-03-05", To: "2024-03-01"}).Filter(cs, ny); err == nil {
		t.Fatal("reversed period accepted")
	}
	if all, _ := (Period{}).Filter(cs, ny); len(all) != 10 {
		t.Fatal("empty period must keep everything")
	}
}
