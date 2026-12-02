package tabular

import (
	"strings"
	"testing"
	"time"

	"swing-lab/internal/schema"
)

func mapping(t *testing.T, extra schema.Values) Mapping {
	t.Helper()
	v := schema.Values{"col_timestamp": "Date", "col_open": "Open", "col_high": "High", "col_low": "Low",
		"col_close": "Close", "instrument": "TEST", "interval": "1d"}
	for k, x := range extra {
		v[k] = x
	}
	m, err := ParseMapping(v)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func table(t *testing.T, csv string) *Table {
	t.Helper()
	var rows [][]string
	for _, l := range strings.Split(strings.TrimSpace(csv), "\n") {
		rows = append(rows, strings.Split(l, ";"))
	}
	tb, err := FromRows(rows, 1)
	if err != nil {
		t.Fatal(err)
	}
	return tb
}

func TestParseFormats(t *testing.T) {
	cases := []struct {
		name  string
		extra schema.Values
		ts    string
		want  time.Time
	}{
		{"iso date", nil, "2024-03-05", time.Date(2024, 3, 5, 0, 0, 0, 0, time.UTC)},
		{"iso with offset wins over tz", schema.Values{"timezone": "America/New_York"}, "2024-03-05T10:00:00+01:00", time.Date(2024, 3, 5, 9, 0, 0, 0, time.UTC)},
		{"source tz", schema.Values{"timezone": "Europe/Zurich", "interval": "1h"}, "2024-07-01 10:00", time.Date(2024, 7, 1, 8, 0, 0, 0, time.UTC)},
		{"dmy", schema.Values{"time_format": "dmy_dot", "interval": "1h"}, "05.03.2024 14:30", time.Date(2024, 3, 5, 14, 30, 0, 0, time.UTC)},
		{"unix ms auto", schema.Values{"interval": "1h"}, "1709647200000", time.Date(2024, 3, 5, 14, 0, 0, 0, time.UTC)},
		{"unix s auto", schema.Values{"interval": "1h"}, "1709647200", time.Date(2024, 3, 5, 14, 0, 0, 0, time.UTC)},
		{"excel serial", nil, "45356", time.Date(2024, 3, 5, 0, 0, 0, 0, time.UTC)},
		{"compact", nil, "20240305", time.Date(2024, 3, 5, 0, 0, 0, 0, time.UTC)},
		{"marks end", schema.Values{"time_marks": "end", "interval": "1h"}, "2024-03-05 15:00", time.Date(2024, 3, 5, 14, 0, 0, 0, time.UTC)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := mapping(t, c.extra)
			res := m.Parse(table(t, "Date;Open;High;Low;Close\n"+c.ts+";1;2;0.5;1.5"))
			if len(res.Issues) > 0 || len(res.Records) != 1 {
				t.Fatalf("issues %v", res.Issues)
			}
			if got := res.Records[0].Start; !got.Equal(c.want) {
				t.Fatalf("start %v, want %v", got, c.want)
			}
		})
	}
}

func TestDecimalCommaSeparateTimeAndVolume(t *testing.T) {
	m := mapping(t, schema.Values{"decimal": ",", "col_time": "Time", "col_volume": "Vol", "interval": "1h", "time_format": "dmy_dot"})
	res := m.Parse(table(t, "Date;Time;Open;High;Low;Close;Vol\n05.03.2024;14:00;1.234,5;1.240,25;1.200;1.230;12,5"))
	if len(res.Issues) > 0 {
		t.Fatal(res.Issues)
	}
	r := res.Records[0]
	if r.Open != 1234.5 || r.High != 1240.25 || r.Low != 1200 || *r.Volume != 12.5 {
		t.Fatalf("%+v", r)
	}
	if !r.Start.Equal(time.Date(2024, 3, 5, 14, 0, 0, 0, time.UTC)) {
		t.Fatal(r.Start)
	}
}

func TestRowProblemsAreReported(t *testing.T) {
	m := mapping(t, nil)
	res := m.Parse(table(t, "Date;Open;High;Low;Close\nyesterday;1;2;0.5;1\n2024-01-02;x;2;0.5;1\n2024-01-03;1;2;-1;1\n2024-01-04;1;2;0.5;1"))
	if len(res.Records) != 1 || len(res.Issues) != 3 {
		t.Fatalf("records %d, issues %v", len(res.Records), res.Issues)
	}
	if res.Issues[0].Check != CheckTimestamps || res.Issues[0].Line != 2 || res.Issues[1].Check != CheckPrices {
		t.Fatalf("%v", res.Issues)
	}
}

func TestMissingColumns(t *testing.T) {
	m := mapping(t, schema.Values{"col_close": "Last"})
	res := m.Parse(table(t, "Date;Open;High;Low;Close\n2024-01-01;1;2;0.5;1"))
	if len(res.Missing) != 1 || !strings.Contains(res.Missing[0], "Last") {
		t.Fatalf("missing %v", res.Missing)
	}
}

func TestNoHeaderRow(t *testing.T) {
	tb, err := FromRows([][]string{{"2024-01-01", "1", "2", "0.5", "1"}}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(tb.Header, "") != "ABCDE" || len(tb.Rows) != 1 {
		t.Fatalf("%v", tb.Header)
	}
}
