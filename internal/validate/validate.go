// Package validate runs the import checks of requirements §8 over parsed
// records and produces the candles to store. Every check is always listed
// (OK, WARN or FAIL) so the report shows what was verified; any FAIL
// blocks saving.
package validate

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"swing-lab/internal/candle"
	"swing-lab/internal/tabular"
)

type Status string

const (
	OK   Status = "OK"
	Warn Status = "WARN"
	Fail Status = "FAIL"
)

const maxExamples = 10

type Check struct {
	Name     string   `json:"name"`
	Status   Status   `json:"status"`
	Count    int      `json:"count"`
	Note     string   `json:"note,omitempty"`
	Examples []string `json:"examples,omitempty"`
}

// Series is the result for one instrument.
type Series struct {
	Instrument string          `json:"instrument"`
	Candles    []candle.Candle `json:"-"`
	Count      int             `json:"count"`
	First      time.Time       `json:"first"`
	Last       time.Time       `json:"last"`
	Missing    int             `json:"missing_candles"`
	Skipped    int             `json:"skipped_existing,omitempty"`
}

type Report struct {
	Rows     int       `json:"rows"`
	Interval string    `json:"interval"`
	Detected string    `json:"detected_interval,omitempty"`
	Timezone string    `json:"timezone"`
	Checks   []Check   `json:"checks"`
	Series   []*Series `json:"series"`
}

// OK reports whether nothing failed.
func (r *Report) OK() bool {
	for _, c := range r.Checks {
		if c.Status == Fail {
			return false
		}
	}
	return true
}

// Candles counts the candles that would be saved.
func (r *Report) Candles() int {
	n := 0
	for _, s := range r.Series {
		n += s.Count
	}
	return n
}

type Options struct {
	Source string
	// After holds, per instrument, the start of the last candle already
	// stored (incremental loads): older or equal records are skipped and
	// the gap to the first new candle is checked.
	After map[string]time.Time
	// Now marks candles that have not closed yet; zero = time.Now().
	Now time.Time
}

const (
	checkHighLow    = "High ≥ Low"
	checkRange      = "Open/Close within High–Low"
	checkDup        = "Duplicate candles"
	checkSorted     = "Chronological order"
	checkInterval   = "Single candle interval"
	checkGaps       = "Missing candles"
	checkIncomplete = "Incomplete last candle"
	checkExisting   = "Already in dataset"
)

// Run validates parsed records against the mapping and returns the report
// with one series per instrument.
func Run(m tabular.Mapping, p *tabular.Result, opt Options) *Report {
	if opt.Now.IsZero() {
		opt.Now = time.Now()
	}
	rep := &Report{Rows: p.Rows, Interval: string(m.Interval), Timezone: m.TZ}
	checks := map[string]*Check{}
	order := []string{tabular.CheckColumns, tabular.CheckTimestamps, tabular.CheckPrices, tabular.CheckVolume,
		tabular.CheckInstrument, checkHighLow, checkRange, checkDup, checkSorted, checkInterval, checkGaps, checkIncomplete}
	if opt.After != nil {
		order = append(order, checkExisting)
	}
	for _, n := range order {
		checks[n] = &Check{Name: n, Status: OK}
	}
	add := func(name string, st Status, example string) {
		c := checks[name]
		c.Count++
		if st == Fail || c.Status == OK {
			c.Status = st
		}
		if example != "" && len(c.Examples) < maxExamples {
			c.Examples = append(c.Examples, example)
		}
	}
	defer func() {
		for _, n := range order {
			rep.Checks = append(rep.Checks, *checks[n])
		}
	}()

	if len(p.Missing) > 0 {
		for _, miss := range p.Missing {
			add(tabular.CheckColumns, Fail, "missing column: "+miss)
		}
		return rep
	}
	for _, is := range p.Issues {
		add(is.Check, Fail, fmt.Sprintf("line %d: %s", is.Line, is.Message))
	}

	// OHLC consistency.
	var good []tabular.Record
	for _, r := range p.Records {
		ok := true
		if r.High < r.Low {
			add(checkHighLow, Fail, fmt.Sprintf("line %d: high %v < low %v", r.Line, r.High, r.Low))
			ok = false
		} else {
			for _, x := range []struct {
				n string
				v float64
			}{{"open", r.Open}, {"close", r.Close}} {
				if x.v > r.High || x.v < r.Low {
					add(checkRange, Fail, fmt.Sprintf("line %d: %s %v outside %v–%v", r.Line, x.n, x.v, r.Low, r.High))
					ok = false
				}
			}
		}
		if ok {
			good = append(good, r)
		}
	}

	// Per instrument, in input order.
	byInst := map[string][]tabular.Record{}
	var names []string
	for _, r := range good {
		if _, seen := byInst[r.Instrument]; !seen {
			names = append(names, r.Instrument)
		}
		byInst[r.Instrument] = append(byInst[r.Instrument], r)
	}
	sort.Strings(names)
	multi := len(names) > 1
	label := func(inst, s string) string {
		if multi {
			return inst + ": " + s
		}
		return s
	}
	deltas := map[time.Duration]int{}

	for _, inst := range names {
		recs := byInst[inst]
		// Order as given.
		for i := 1; i < len(recs); i++ {
			if recs[i].Start.Before(recs[i-1].Start) {
				add(checkSorted, Warn, label(inst, fmt.Sprintf("line %d (%s) comes after line %d (%s)",
					recs[i].Line, fmtTime(recs[i].Start), recs[i-1].Line, fmtTime(recs[i-1].Start))))
			}
		}
		// Duplicates, by policy; stable sort keeps input order among equals.
		sort.SliceStable(recs, func(i, j int) bool { return recs[i].Start.Before(recs[j].Start) })
		var uniq []tabular.Record
		for i := 0; i < len(recs); {
			j := i + 1
			for j < len(recs) && recs[j].Start.Equal(recs[i].Start) {
				j++
			}
			group := recs[i:j]
			if len(group) > 1 {
				st := Warn
				if m.Duplicates == "reject" {
					st = Fail
				}
				kind := "identical"
				for _, g := range group[1:] {
					if !sameValues(g, group[0]) {
						kind = "conflicting"
					}
				}
				lines := make([]string, len(group))
				for k, g := range group {
					lines[k] = fmt.Sprint(g.Line)
				}
				add(checkDup, st, label(inst, fmt.Sprintf("%s: %d %s rows (lines %s)", fmtTime(group[0].Start), len(group), kind, strings.Join(lines, ", "))))
			}
			if m.Duplicates == "last" {
				uniq = append(uniq, group[len(group)-1])
			} else {
				uniq = append(uniq, group[0])
			}
			i = j
		}

		s := &Series{Instrument: inst}
		// Incremental: drop what the dataset already has.
		var prev *time.Time
		if after, ok := opt.After[inst]; ok {
			k := 0
			for k < len(uniq) && !uniq[k].Start.After(after) {
				k++
			}
			if k > 0 {
				s.Skipped = k
				checks[checkExisting].Count += k
				checks[checkExisting].Note = "candles at or before the dataset's last candle are not imported again"
			}
			uniq = uniq[k:]
			a := after
			prev = &a
		}
		// Grid, gaps and the forming candle.
		for k, r := range uniq {
			end := m.Interval.Next(r.Start, m.Loc)
			if end.After(opt.Now) {
				add(checkIncomplete, Warn, label(inst, fmt.Sprintf("%s has not closed yet (ends %s) — not imported", fmtTime(r.Start), fmtTime(end))))
				if k != len(uniq)-1 {
					add(checkIncomplete, Fail, label(inst, "candles in the future: "+fmtTime(r.Start)))
				}
				continue
			}
			if prev != nil {
				d := r.Start.Sub(*prev)
				deltas[d]++
				steps := m.Interval.Steps(*prev, r.Start, m.Loc)
				switch {
				case steps < 0:
					add(checkInterval, Fail, label(inst, fmt.Sprintf("%s → %s is %s, not a multiple of %s", fmtTime(*prev), fmtTime(r.Start), fmtDur(d), m.Interval)))
				case steps > 1:
					missing := steps - 1
					s.Missing += missing
					weekend := allWeekend(m, *prev, r.Start)
					if weekend {
						checks[checkGaps].Note = "weekend gaps are expected and only counted"
					} else {
						add(checkGaps, Warn, label(inst, fmt.Sprintf("%s → %s (%d missing)", fmtTime(*prev), fmtTime(r.Start), missing)))
					}
				}
			}
			t := r.Start
			prev = &t
			s.Candles = append(s.Candles, candle.Candle{
				Instrument: inst, Interval: m.Interval, Start: r.Start, End: end,
				Open: r.Open, High: r.High, Low: r.Low, Close: r.Close, Volume: r.Volume,
				Status: candle.Closed, Source: opt.Source,
			})
		}
		s.Count = len(s.Candles)
		if s.Count > 0 {
			s.First, s.Last = s.Candles[0].Start, s.Candles[s.Count-1].Start
		}
		rep.Series = append(rep.Series, s)
	}

	// Most common step between candles vs the configured interval.
	var common time.Duration
	best := 0
	for d, n := range deltas {
		if n > best || (n == best && d < common) {
			common, best = d, n
		}
	}
	if best > 0 {
		if iv, ok := candle.Detect(common); ok {
			rep.Detected = string(iv)
		} else {
			rep.Detected = fmtDur(common)
		}
		// A DST change makes one daily step 23 h or 25 h in UTC; only a
		// real mismatch (e.g. 4h data declared as 1h) fails.
		diff := common - m.Interval.Approx()
		dst := isDayBased(m.Interval) && (diff == time.Hour || diff == -time.Hour)
		if !m.Interval.Calendar() && diff != 0 && !dst {
			add(checkInterval, Fail, fmt.Sprintf("most candles are %s apart, but the interval is set to %s", rep.Detected, m.Interval))
		}
	}
	if checks[checkGaps].Count > 0 {
		checks[checkGaps].Note = strings.TrimSpace("gaps are kept (the next available candle counts as the next candle); " + checks[checkGaps].Note)
	}
	if checks[checkSorted].Count > 0 {
		checks[checkSorted].Note = "candles are sorted by time when saved"
	}
	if checks[checkDup].Count > 0 && m.Duplicates != "reject" {
		checks[checkDup].Note = "resolved: keep the " + m.Duplicates
	}
	if len(good) == 0 && len(p.Issues) == 0 {
		add(tabular.CheckTimestamps, Fail, "no data rows")
	}
	return rep
}

func isDayBased(iv candle.Interval) bool {
	a := iv.Approx()
	return a >= 24*time.Hour && a%(24*time.Hour) == 0
}

// allWeekend reports whether every missing candle between a and b starts
// on a Saturday or Sunday (in the source timezone). Weekly and monthly
// candles have no weekend.
func allWeekend(m tabular.Mapping, a, b time.Time) bool {
	if m.Interval.Approx() >= 7*24*time.Hour {
		return false
	}
	for t := m.Interval.Next(a, m.Loc); t.Before(b); t = m.Interval.Next(t, m.Loc) {
		switch t.In(m.Loc).Weekday() {
		case time.Saturday, time.Sunday:
		default:
			// Intraday: the Friday-evening/Sunday-evening session edges
			// of FX count as weekend too.
			if !weekendEdge(t.In(m.Loc)) {
				return false
			}
		}
	}
	return true
}

// weekendEdge: FX closes on Friday evening (about 21:00–22:00 UTC) and
// reopens on Sunday evening, so intraday candles missing from Friday 20:00
// (source time) on count as weekend. Sunday is a weekend day anyway.
func weekendEdge(t time.Time) bool {
	return t.Weekday() == time.Friday && t.Hour() >= 20
}

func sameValues(a, b tabular.Record) bool {
	if a.Open != b.Open || a.High != b.High || a.Low != b.Low || a.Close != b.Close {
		return false
	}
	if (a.Volume == nil) != (b.Volume == nil) {
		return false
	}
	return a.Volume == nil || *a.Volume == *b.Volume
}

func fmtTime(t time.Time) string {
	t = t.UTC()
	if t.Hour() == 0 && t.Minute() == 0 && t.Second() == 0 {
		return t.Format("2006-01-02")
	}
	return t.Format("2006-01-02 15:04")
}

func fmtDur(d time.Duration) string {
	switch {
	case d%(24*time.Hour) == 0:
		return fmt.Sprintf("%dd", d/(24*time.Hour))
	case d%time.Hour == 0:
		return fmt.Sprintf("%dh", d/time.Hour)
	case d%time.Minute == 0:
		return fmt.Sprintf("%dm", d/time.Minute)
	}
	return d.String()
}
