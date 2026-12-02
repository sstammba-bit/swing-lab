package candle

import (
	"testing"
	"time"
)

func TestDailyStepsFollowSourceCalendarAcrossDST(t *testing.T) {
	zh, err := time.LoadLocation("Europe/Zurich")
	if err != nil {
		t.Fatal(err)
	}
	// Local midnight before and after the spring-forward change (2024-03-31).
	a := time.Date(2024, 3, 30, 0, 0, 0, 0, zh).UTC()
	b := time.Date(2024, 3, 31, 0, 0, 0, 0, zh).UTC()
	c := time.Date(2024, 4, 1, 0, 0, 0, 0, zh).UTC()
	if got := Interval("1d").Next(b, zh); !got.Equal(c) {
		t.Fatalf("Next = %v, want %v (a 23 h day)", got, c)
	}
	if n := Interval("1d").Steps(a, c, zh); n != 2 {
		t.Fatalf("Steps = %d, want 2", n)
	}
	if n := Interval("1d").Steps(a, c.Add(time.Hour), zh); n != -1 {
		t.Fatalf("off-grid Steps = %d, want -1", n)
	}
}

func TestMonthsAndFixedIntervals(t *testing.T) {
	jan := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	if got := Interval("1M").Next(jan, time.UTC); got.Month() != time.February || got.Day() != 1 {
		t.Fatalf("1M Next = %v", got)
	}
	if n := Interval("1M").Steps(jan, time.Date(2024, 4, 1, 0, 0, 0, 0, time.UTC), time.UTC); n != 3 {
		t.Fatalf("1M Steps = %d", n)
	}
	h := time.Date(2024, 1, 1, 8, 0, 0, 0, time.UTC)
	if n := Interval("4h").Steps(h, h.Add(12*time.Hour), nil); n != 3 {
		t.Fatalf("4h Steps = %d", n)
	}
	if n := Interval("4h").Steps(h, h.Add(5*time.Hour), nil); n != -1 {
		t.Fatalf("4h off-grid Steps = %d", n)
	}
	if iv, ok := Detect(4 * time.Hour); !ok || iv != "4h" {
		t.Fatalf("Detect(4h) = %v %v", iv, ok)
	}
	if _, err := ParseInterval("7m"); err == nil {
		t.Fatal("7m accepted")
	}
}
