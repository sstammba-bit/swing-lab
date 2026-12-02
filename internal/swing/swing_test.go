package swing

import (
	"math/rand"
	"testing"
	"time"

	"swing-lab/internal/candle"
)

var t0 = time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)

// series builds hourly candles whose low is lows[i] and high is highs[i]
// (highs nil → low + 10).
func series(lows, highs []float64) []candle.Candle {
	cs := make([]candle.Candle, len(lows))
	for i, l := range lows {
		h := l + 10
		if highs != nil {
			h = highs[i]
		}
		start := t0.Add(time.Duration(i) * time.Hour)
		cs[i] = candle.Candle{Instrument: "X", Interval: "1h", Start: start, End: start.Add(time.Hour),
			Open: l, High: h, Low: l, Close: l, Status: candle.Closed}
	}
	return cs
}

func lowsOnly(before, after int, m Method) Config {
	return Config{Before: before, After: after, Method: m, Types: "low"}
}

func TestStrictFiveAndFiveRequirementsExample(t *testing.T) {
	// §10.1: Low[i-5] > … > Low[i] < … < Low[i+5]
	lows := []float64{20, 19, 18, 17, 16, 10, 11, 12, 13, 14, 15}
	sw, err := Detect(lowsOnly(5, 5, Strict), "k", series(lows, nil))
	if err != nil {
		t.Fatal(err)
	}
	if len(sw) != 1 {
		t.Fatalf("%d swings", len(sw))
	}
	s := sw[0]
	if s.Type != Low || s.Price != 10 || !s.SwingTime.Equal(t0.Add(5*time.Hour)) || s.CentreIndex != 5 {
		t.Fatalf("%+v", s)
	}
	// Confirmed when the 5th candle after closes: end of candle 10.
	if !s.ConfirmTime.Equal(t0.Add(11*time.Hour)) || s.ConfirmIndex != 10 {
		t.Fatalf("confirm %v (%d)", s.ConfirmTime, s.ConfirmIndex)
	}
}

func TestStrictNeedsMonotonicSides(t *testing.T) {
	// Lowest point, but the left side is not monotonic → pivot yes, strict no.
	lows := []float64{20, 17, 18, 16, 10, 11, 12, 13}
	if sw, _ := Detect(lowsOnly(4, 3, Strict), "k", series(lows, nil)); len(sw) != 0 {
		t.Fatalf("strict: %+v", sw)
	}
	if sw, _ := Detect(lowsOnly(4, 3, Pivot), "k", series(lows, nil)); len(sw) != 1 || sw[0].Price != 10 {
		t.Fatalf("pivot: %+v", sw)
	}
}

func TestTiesAreNotSwings(t *testing.T) {
	for _, m := range []Method{Strict, Pivot} {
		lows := []float64{14, 12, 10, 10, 12, 14}
		if sw, _ := Detect(lowsOnly(2, 2, m), "k", series(lows, nil)); len(sw) != 0 {
			t.Fatalf("%s: tie gave %+v", m, sw)
		}
		// A tie at the edge of the window breaks strict but also pivot.
		lows = []float64{10, 12, 10, 13, 14}
		if sw, _ := Detect(lowsOnly(2, 2, m), "k", series(lows, nil)); len(sw) != 0 {
			t.Fatalf("%s: edge tie gave %+v", m, sw)
		}
	}
}

func TestUnequalBeforeAfterAndHighs(t *testing.T) {
	highs := []float64{1, 2, 3, 9, 4}
	lows := []float64{0.5, 1.5, 2.5, 8, 3.5}
	cfg := Config{Before: 3, After: 1, Method: Strict, Types: "both"}
	sw, err := Detect(cfg, "k", series(lows, highs))
	if err != nil {
		t.Fatal(err)
	}
	if len(sw) != 1 || sw[0].Type != High || sw[0].Price != 9 || sw[0].CentreIndex != 3 || sw[0].ConfirmIndex != 4 {
		t.Fatalf("%+v", sw)
	}
}

func TestPriceFieldClose(t *testing.T) {
	cs := series([]float64{5, 5, 5, 5, 5}, nil)
	for i, c := range []float64{9, 8, 6, 8, 9} {
		cs[i].Close = c
	}
	cfg := Config{Before: 2, After: 2, Types: "low", LowPrice: "close"}
	sw, err := Detect(cfg, "k", cs)
	if err != nil || len(sw) != 1 || sw[0].Price != 6 {
		t.Fatalf("%v %+v", err, sw)
	}
}

func TestOrderAndConfigChecks(t *testing.T) {
	d, _ := New(lowsOnly(2, 2, Strict), "k")
	cs := series([]float64{3, 2, 1}, nil)
	d.Push(cs[1])
	if _, err := d.Push(cs[0]); err != ErrOrder {
		t.Fatal("out-of-order candle accepted")
	}
	forming := cs[2]
	forming.Status = candle.Forming
	if _, err := d.Push(forming); err != ErrOrder {
		t.Fatal("forming candle accepted")
	}
	for _, c := range []Config{{Before: 0, After: 2}, {Before: 2, After: 51}, {Before: 2, After: 2, Method: "x"},
		{Before: 2, After: 2, Types: "x"}, {Before: 2, After: 2, LowPrice: "mid"}} {
		if _, err := New(c, "k"); err == nil {
			t.Fatalf("accepted %+v", c)
		}
	}
}

func TestIDsAreDeterministic(t *testing.T) {
	lows := []float64{14, 12, 10, 12, 14, 12, 10, 12, 14}
	a, _ := Detect(lowsOnly(2, 2, Strict), "src/X/1h", series(lows, nil))
	b, _ := Detect(lowsOnly(2, 2, Strict), "src/X/1h", series(lows, nil))
	c, _ := Detect(lowsOnly(3, 2, Strict), "src/X/1h", series(lows, nil))
	if len(a) != 2 || a[0].ID != b[0].ID || a[0].ID == a[1].ID {
		t.Fatalf("%+v", a)
	}
	if len(c) > 0 && c[0].ID == a[0].ID {
		t.Fatal("different config, same id")
	}
}

// TestNoLookAhead: whatever is known after the first n candles is exactly
// the full run's swings confirmed by then — later candles never change or
// add earlier swings (criterion 6).
func TestNoLookAhead(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	lows := make([]float64, 400)
	highs := make([]float64, 400)
	p := 100.0
	for i := range lows {
		p += rng.Float64()*4 - 2
		lows[i] = float64(int(p)) // integer prices → plenty of ties
		highs[i] = lows[i] + float64(rng.Intn(5))
	}
	cs := series(lows, highs)
	for _, cfg := range []Config{{Before: 3, After: 3, Method: Strict}, {Before: 5, After: 2, Method: Pivot}, {Before: 1, After: 4, Method: Pivot}} {
		full, err := Detect(cfg, "k", cs)
		if err != nil {
			t.Fatal(err)
		}
		if len(full) == 0 {
			t.Fatalf("%+v found nothing", cfg)
		}
		for n := 1; n <= len(cs); n += 7 {
			prefix, _ := Detect(cfg, "k", cs[:n])
			var want []Swing
			for _, s := range full {
				if !s.ConfirmTime.After(cs[n-1].End) {
					want = append(want, s)
				}
			}
			if len(prefix) != len(want) {
				t.Fatalf("%+v n=%d: %d swings, want %d", cfg, n, len(prefix), len(want))
			}
			for i := range want {
				if prefix[i] != want[i] {
					t.Fatalf("n=%d swing %d differs", n, i)
				}
			}
		}
		for _, s := range full {
			if s.ConfirmTime.Before(cs[s.CentreIndex+cfg.After].End) || s.ConfirmIndex-s.CentreIndex != cfg.After {
				t.Fatalf("confirmed too early: %+v", s)
			}
		}
	}
}
