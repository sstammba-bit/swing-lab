package validate

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"swing-lab/internal/schema"
	"swing-lab/internal/tabular"
)

func run(t *testing.T, extra schema.Values, rows string, opt Options) *Report {
	t.Helper()
	v := schema.Values{"col_timestamp": "t", "col_open": "o", "col_high": "h", "col_low": "l", "col_close": "c",
		"col_instrument": "i", "interval": "1h"}
	for k, x := range extra {
		v[k] = x
	}
	m, err := tabular.ParseMapping(v)
	if err != nil {
		t.Fatal(err)
	}
	var raw [][]string
	raw = append(raw, []string{"i", "t", "o", "h", "l", "c"})
	for _, l := range strings.Split(strings.TrimSpace(rows), "\n") {
		raw = append(raw, strings.Fields(l))
	}
	tb, err := tabular.FromRows(raw, 1)
	if err != nil {
		t.Fatal(err)
	}
	if opt.Now.IsZero() {
		opt.Now = time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	return Run(m, m.Parse(tb), opt)
}

func check(t *testing.T, r *Report, name string) Check {
	t.Helper()
	for _, c := range r.Checks {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("no check %q", name)
	return Check{}
}

// hourly builds n clean hourly rows starting 2024-01-01 (a Monday) 00:00.
func hourly(inst string, n int) string {
	var b strings.Builder
	t0 := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "%s %s 10 12 9 11\n", inst, t0.Add(time.Duration(i)*time.Hour).Format("2006-01-02T15:04"))
	}
	return b.String()
}

func TestCleanDataPassesEveryCheck(t *testing.T) {
	r := run(t, nil, hourly("X", 24), Options{})
	if !r.OK() {
		t.Fatalf("%+v", r.Checks)
	}
	for _, c := range r.Checks {
		if c.Status != OK {
			t.Errorf("%s: %s", c.Name, c.Status)
		}
	}
	if r.Candles() != 24 || r.Detected != "1h" {
		t.Fatalf("candles %d detected %s", r.Candles(), r.Detected)
	}
	c := r.Series[0].Candles[23]
	if !c.End.Equal(c.Start.Add(time.Hour)) || c.Status != "closed" {
		t.Fatalf("%+v", c)
	}
}

func TestOHLCConsistency(t *testing.T) {
	r := run(t, nil, `
X 2024-01-01T00:00 10 12 13 11
X 2024-01-01T01:00 14 12 9 11
X 2024-01-01T02:00 10 12 9 8
X 2024-01-01T03:00 10 12 9 11`, Options{})
	if r.OK() {
		t.Fatal("bad rows passed")
	}
	if c := check(t, r, checkHighLow); c.Status != Fail || c.Count != 1 {
		t.Fatalf("%+v", c)
	}
	if c := check(t, r, checkRange); c.Status != Fail || c.Count != 2 {
		t.Fatalf("%+v", c)
	}
	if r.Candles() != 1 {
		t.Fatalf("candles %d", r.Candles())
	}
}

const dups = `
X 2024-01-01T00:00 10 12 9 11
X 2024-01-01T01:00 10 12 9 11
X 2024-01-01T01:00 10 12 9 10
X 2024-01-01T02:00 10 12 9 11`

func TestDuplicatePolicies(t *testing.T) {
	r := run(t, schema.Values{"duplicates": "reject"}, dups, Options{})
	if c := check(t, r, checkDup); c.Status != Fail || !strings.Contains(c.Examples[0], "conflicting") {
		t.Fatalf("%+v", c)
	}
	r = run(t, schema.Values{"duplicates": "first"}, dups, Options{})
	if !r.OK() || r.Series[0].Candles[1].Close != 11 || check(t, r, checkDup).Status != Warn {
		t.Fatalf("first: %+v", r.Checks)
	}
	r = run(t, schema.Values{"duplicates": "last"}, dups, Options{})
	if r.Series[0].Candles[1].Close != 10 || r.Candles() != 3 {
		t.Fatal("last policy not applied")
	}
}

func TestUnsortedIsSorted(t *testing.T) {
	r := run(t, nil, `
X 2024-01-01T02:00 10 12 9 11
X 2024-01-01T00:00 10 12 9 11
X 2024-01-01T01:00 10 12 9 11`, Options{})
	if c := check(t, r, checkSorted); c.Status != Warn || c.Count != 1 {
		t.Fatalf("%+v", c)
	}
	if !r.OK() || r.Series[0].Candles[0].Start.Hour() != 0 {
		t.Fatal("not sorted")
	}
}

func TestGapsWeekendVsUnexpected(t *testing.T) {
	// Daily: Fri 5 Jan → Mon 8 Jan is a weekend; Tue 9 → Thu 11 misses Wed.
	r := run(t, schema.Values{"interval": "1d"}, `
X 2024-01-04 10 12 9 11
X 2024-01-05 10 12 9 11
X 2024-01-08 10 12 9 11
X 2024-01-09 10 12 9 11
X 2024-01-11 10 12 9 11
X 2024-01-12 10 12 9 11`, Options{})
	c := check(t, r, checkGaps)
	if c.Status != Warn || c.Count != 1 || !strings.Contains(c.Examples[0], "2024-01-09 → 2024-01-11") {
		t.Fatalf("%+v", c)
	}
	if !r.OK() || r.Series[0].Missing != 3 {
		t.Fatalf("missing %d", r.Series[0].Missing)
	}
}

func TestMixedAndWrongIntervals(t *testing.T) {
	r := run(t, nil, `
X 2024-01-01T00:00 10 12 9 11
X 2024-01-01T01:00 10 12 9 11
X 2024-01-01T01:30 10 12 9 11
X 2024-01-01T02:30 10 12 9 11`, Options{})
	if c := check(t, r, checkInterval); c.Status != Fail {
		t.Fatalf("%+v", c)
	}
	// 4h data declared as 1h.
	var b strings.Builder
	for i := 0; i < 10; i++ {
		fmt.Fprintf(&b, "X %s 10 12 9 11\n", time.Date(2024, 1, 1, 4*i, 0, 0, 0, time.UTC).Format("2006-01-02T15:04"))
	}
	r = run(t, nil, b.String(), Options{})
	if c := check(t, r, checkInterval); c.Status != Fail || r.Detected != "4h" {
		t.Fatalf("%+v detected %s", c, r.Detected)
	}
}

func TestDailyAcrossDSTIsOneInterval(t *testing.T) {
	r := run(t, schema.Values{"interval": "1d", "timezone": "Europe/Zurich"}, `
X 2024-03-28 10 12 9 11
X 2024-03-29 10 12 9 11
X 2024-03-30 10 12 9 11
X 2024-03-31 10 12 9 11
X 2024-04-01 10 12 9 11
X 2024-04-02 10 12 9 11`, Options{})
	if !r.OK() || check(t, r, checkGaps).Status != OK {
		t.Fatalf("%+v", r.Checks)
	}
}

func TestIncompleteLastCandleIsDropped(t *testing.T) {
	now := time.Date(2024, 1, 1, 2, 30, 0, 0, time.UTC)
	r := run(t, nil, hourly("X", 3), Options{Now: now})
	if c := check(t, r, checkIncomplete); c.Status != Warn || r.Candles() != 2 || !r.OK() {
		t.Fatalf("%+v candles %d", c, r.Candles())
	}
}

func TestIncrementalSkipsStoredCandles(t *testing.T) {
	last := time.Date(2024, 1, 1, 5, 0, 0, 0, time.UTC)
	r := run(t, nil, hourly("X", 10), Options{After: map[string]time.Time{"X": last}})
	s := r.Series[0]
	if s.Skipped != 6 || s.Count != 4 || !s.First.Equal(last.Add(time.Hour)) {
		t.Fatalf("%+v", s)
	}
}

func TestSeveralInstruments(t *testing.T) {
	r := run(t, nil, hourly("A", 5)+hourly("B", 7), Options{})
	if len(r.Series) != 2 || r.Series[0].Count != 5 || r.Series[1].Count != 7 || !r.OK() {
		t.Fatalf("%+v", r.Series)
	}
}

func TestMissingColumnFails(t *testing.T) {
	r := run(t, schema.Values{"col_volume": "vol"}, hourly("X", 3), Options{})
	if c := check(t, r, tabular.CheckColumns); c.Status != Fail || r.OK() {
		t.Fatalf("%+v", c)
	}
}
