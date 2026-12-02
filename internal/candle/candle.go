// Package candle is the common candle format every connector produces
// (requirements §6). Times are UTC; nothing downstream knows which
// connector a candle came from except through Source.
package candle

import (
	"fmt"
	"strings"
	"time"
)

type Status string

const (
	Forming Status = "forming"
	Closed  Status = "closed"
)

// Candle is one OHLC bar. Start is inclusive, End exclusive (the next
// candle's start for a gap-free series).
type Candle struct {
	Instrument string
	Interval   Interval
	Start      time.Time
	End        time.Time
	Open       float64
	High       float64
	Low        float64
	Close      float64
	Volume     *float64
	Status     Status
	Source     string
}

// Interval is a candle length such as "1h" or "1d". Months and weeks
// follow the calendar (1M = 1 calendar month, 1w starts on Monday).
type Interval string

type intervalDef struct {
	d      time.Duration // fixed length; 0 for calendar months
	months int
}

var intervals = map[Interval]intervalDef{
	"1s": {d: time.Second}, "1m": {d: time.Minute}, "3m": {d: 3 * time.Minute},
	"5m": {d: 5 * time.Minute}, "10m": {d: 10 * time.Minute}, "15m": {d: 15 * time.Minute},
	"30m": {d: 30 * time.Minute}, "1h": {d: time.Hour}, "2h": {d: 2 * time.Hour},
	"4h": {d: 4 * time.Hour}, "6h": {d: 6 * time.Hour}, "8h": {d: 8 * time.Hour},
	"12h": {d: 12 * time.Hour}, "1d": {d: 24 * time.Hour}, "3d": {d: 72 * time.Hour},
	"1w": {d: 7 * 24 * time.Hour}, "1M": {months: 1},
}

// Intervals lists the supported intervals, shortest first.
var Intervals = []Interval{"1s", "1m", "3m", "5m", "10m", "15m", "30m", "1h", "2h", "4h", "6h", "8h", "12h", "1d", "3d", "1w", "1M"}

func ParseInterval(s string) (Interval, error) {
	s = strings.TrimSpace(s)
	if _, ok := intervals[Interval(s)]; ok {
		return Interval(s), nil
	}
	return "", fmt.Errorf("unknown candle interval %q (use one of %s)", s, strings.Join(names(), ", "))
}

func names() []string {
	out := make([]string, len(Intervals))
	for i, iv := range Intervals {
		out[i] = string(iv)
	}
	return out
}

// Next returns the start of the candle after the one starting at t.
// Day-based intervals (1d, 3d, 1w) and months follow the calendar of loc
// (the source timezone), so a daily candle starting at local midnight is
// followed by the next local midnight even across a DST change.
func (iv Interval) Next(t time.Time, loc *time.Location) time.Time {
	return iv.add(t, loc, 1)
}

// Prev returns the start of the candle before the one starting at t.
func (iv Interval) Prev(t time.Time, loc *time.Location) time.Time {
	return iv.add(t, loc, -1)
}

func (iv Interval) add(t time.Time, loc *time.Location, n int) time.Time {
	def := intervals[iv]
	if loc == nil {
		loc = time.UTC
	}
	switch {
	case def.months > 0:
		return t.In(loc).AddDate(0, n*def.months, 0).UTC()
	case def.d%(24*time.Hour) == 0:
		return t.In(loc).AddDate(0, 0, n*int(def.d/(24*time.Hour))).UTC()
	default:
		return t.Add(time.Duration(n) * def.d).UTC()
	}
}

// Approx is the nominal length (30 days for a month), for detection and
// display only.
func (iv Interval) Approx() time.Duration {
	def := intervals[iv]
	if def.months > 0 {
		return time.Duration(def.months) * 30 * 24 * time.Hour
	}
	return def.d
}

// Steps counts the candle steps from a to b: 1 when b == Next(a). It
// returns -1 if b is not on a's grid, and 0 if b is not after a.
func (iv Interval) Steps(a, b time.Time, loc *time.Location) int {
	if !b.After(a) {
		return 0
	}
	def := intervals[iv]
	if def.months == 0 && def.d%(24*time.Hour) != 0 {
		diff := b.Sub(a)
		if diff%def.d != 0 {
			return -1
		}
		return int(diff / def.d)
	}
	n := 0
	t := a
	for t.Before(b) {
		t = iv.Next(t, loc)
		n++
		if n > 1_000_000 {
			return -1
		}
	}
	if !t.Equal(b) {
		return -1
	}
	return n
}

// Detect names the interval whose nominal length equals d, if any.
func Detect(d time.Duration) (Interval, bool) {
	for _, iv := range Intervals {
		def := intervals[iv]
		if def.months == 0 && def.d == d {
			return iv, true
		}
	}
	// Calendar months are 28–31 days.
	if d >= 28*24*time.Hour && d <= 31*24*time.Hour {
		return "1M", true
	}
	return "", false
}

// Calendar reports whether the interval follows calendar months.
func (iv Interval) Calendar() bool { return intervals[iv].months > 0 }
