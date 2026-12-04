// Package tabular turns a raw table of strings (a CSV file, an Excel sheet,
// the result of a database query) into OHLC records, using a column
// mapping and format settings shared by every table-like connector
// (requirements §7, §8). It reports row-level problems instead of failing
// on the first one; package validate turns records into candles.
package tabular

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"swing-lab/internal/candle"
	"swing-lab/internal/schema"
)

// Table is a header plus data rows. Lines holds each row's line number in
// the source (1-based), for messages.
type Table struct {
	Header []string
	Rows   [][]string
	Lines  []int
	// NumericCells: cells that look like plain machine numbers ("1234.5",
	// "1.2E-3") are numbers regardless of the decimal setting (Excel number
	// cells, database numeric columns).
	NumericCells bool
}

// FromRows builds a table from all rows of a sheet/file. headerRow is
// 1-based; 0 means "no header": columns are then named A, B, C, …
// Completely empty rows are skipped.
func FromRows(rows [][]string, headerRow int) (*Table, error) {
	if headerRow < 0 || headerRow > len(rows) {
		return nil, fmt.Errorf("header row %d is outside the data (%d rows)", headerRow, len(rows))
	}
	t := &Table{}
	width := 0
	for _, r := range rows {
		width = max(width, len(r))
	}
	if headerRow == 0 {
		for i := 0; i < width; i++ {
			t.Header = append(t.Header, ColumnLetter(i))
		}
	} else {
		t.Header = append([]string(nil), rows[headerRow-1]...)
		for i := range t.Header {
			t.Header[i] = strings.TrimSpace(strings.TrimPrefix(t.Header[i], string(rune(0xFEFF))))
			if t.Header[i] == "" {
				t.Header[i] = ColumnLetter(i)
			}
		}
	}
	for i := headerRow; i < len(rows); i++ {
		if isEmpty(rows[i]) {
			continue
		}
		t.Rows = append(t.Rows, rows[i])
		t.Lines = append(t.Lines, i+1)
	}
	return t, nil
}

func isEmpty(r []string) bool {
	for _, c := range r {
		if strings.TrimSpace(c) != "" {
			return false
		}
	}
	return true
}

// ColumnLetter gives Excel-style names: 0 → A, 25 → Z, 26 → AA.
func ColumnLetter(i int) string {
	s := ""
	for i >= 0 {
		s = string(rune('A'+i%26)) + s
		i = i/26 - 1
	}
	return s
}

// Mapping is the column mapping and format settings of a load.
type Mapping struct {
	Timestamp, Time, Open, High, Low, Close, Volume, InstrumentColumn string
	Instrument                                                        string // fixed instrument when there is no instrument column
	AssetType                                                         string
	Interval                                                          candle.Interval
	TimeFormat                                                        string // see TimeFormats
	TimeMarks                                                         string // "start" or "end" of the candle
	Decimal                                                           string // "." or ","
	TZ                                                                string
	Loc                                                               *time.Location
	Duplicates                                                        string // reject, first, last
}

var TimeFormats = []schema.Option{
	schema.O("auto", "auto-detect (ISO dates, unix seconds/ms, Excel dates)"),
	schema.O("ymd", "YYYY-MM-DD [HH:MM[:SS]]"),
	schema.O("dmy_dot", "DD.MM.YYYY [HH:MM[:SS]]"),
	schema.O("dmy_slash", "DD/MM/YYYY [HH:MM[:SS]]"),
	schema.O("mdy_slash", "MM/DD/YYYY [HH:MM[:SS]]"),
	schema.O("unix_s", "unix seconds"),
	schema.O("unix_ms", "unix milliseconds"),
	schema.O("excel", "Excel date number"),
}

var AssetTypes = schema.Opts("crypto", "fx", "stock", "index", "commodity", "bond", "other")

func intervalOptions() []schema.Option {
	var o []schema.Option
	for _, iv := range candle.Intervals {
		o = append(o, schema.Option{Value: string(iv), Label: string(iv)})
	}
	return o
}

// Fields are the mapping settings, shown in every table-like connector's
// configuration and import form.
func Fields() []schema.Field {
	const m, f = "Column mapping", "Format"
	return []schema.Field{
		{Name: "col_timestamp", Label: "Timestamp column", Kind: schema.Column, Required: true, Group: m, Help: "Column with the candle's date, or date and time. Pick it from the list (filled from the file's titles)."},
		{Name: "col_time", Label: "Separate time column", Kind: schema.Column, Group: m, Help: "Only when the time of day is in its own column, separate from the date."},
		{Name: "col_open", Help: "Column with the opening price of each candle.", Label: "Open column", Kind: schema.Column, Required: true, Group: m},
		{Name: "col_high", Help: "Column with the highest price of each candle.", Label: "High column", Kind: schema.Column, Required: true, Group: m},
		{Name: "col_low", Help: "Column with the lowest price of each candle.", Label: "Low column", Kind: schema.Column, Required: true, Group: m},
		{Name: "col_close", Help: "Column with the closing price of each candle.", Label: "Close column", Kind: schema.Column, Required: true, Group: m},
		{Name: "col_volume", Label: "Volume column", Kind: schema.Column, Group: m, Help: "Optional. Column with the traded volume; leave empty if there is none. Needed only for the strategy's minimum-volume rule."},
		{Name: "col_instrument", Label: "Instrument column", Kind: schema.Column, Group: m, Help: "Only when one file holds several instruments (e.g. a 'symbol' column): one dataset is created per instrument."},
		{Name: "instrument", Label: "Instrument", Kind: schema.Text, Group: m, Help: "Name of the instrument when there is no instrument column, e.g. ES, RTY or BTCUSDT. Shown in lists, charts and exports."},
		{Name: "asset_type", Help: "What the instrument is (index, crypto, fx …). Used for display and filtering only.", Label: "Asset type", Kind: schema.Select, Options: AssetTypes, Default: "other", Group: f},
		{Name: "interval", Help: "Length of one candle, e.g. 1d for daily data. The validation report warns when the timestamps don't fit this interval.", Label: "Candle interval", Kind: schema.Select, Options: intervalOptions(), Default: "1d", Required: true, Group: f},
		{Name: "time_format", Help: "How dates are written in the source. Auto-detect handles ISO dates, Excel dates and unix times; choose a format when days and months could be mixed up (e.g. 03/04/2024).", Label: "Date format", Kind: schema.Select, Options: TimeFormats, Default: "auto", Group: f},
		{Name: "time_marks", Help: "Whether the timestamp is the candle's start (most sources, e.g. a daily date) or its end (close time).", Label: "Timestamp marks the candle's", Kind: schema.Select, Options: []schema.Option{schema.O("start", "start (open time)"), schema.O("end", "end (close time)")}, Default: "start", Group: f},
		{Name: "timezone", Label: "Source timezone", Kind: schema.Text, Default: "UTC", Group: f, Help: "Timezone of timestamps without an offset, as an IANA name: UTC, Europe/Zurich, America/New_York … Daily US futures data: America/New_York. Times are stored in UTC and shown in this zone."},
		{Name: "decimal", Help: "Character before the decimals in the source: 1234.56 (point) or 1234,56 (comma). Excel numbers are read correctly either way.", Label: "Decimal separator", Kind: schema.Select, Options: []schema.Option{schema.O(".", ". (1,234.56)"), schema.O(",", ", (1.234,56)")}, Default: ".", Group: f},
		{Name: "duplicates", Help: "What to do when two rows have the same timestamp: refuse the import (safest), or keep the first or the last one.", Label: "Duplicate candles", Kind: schema.Select, Options: []schema.Option{schema.O("reject", "reject the import"), schema.O("first", "keep the first"), schema.O("last", "keep the last")}, Default: "reject", Group: f},
	}
}

// ParseMapping reads and checks the mapping settings.
func ParseMapping(v schema.Values) (Mapping, error) {
	v = schema.WithDefaults(Fields(), v)
	m := Mapping{
		Timestamp: v.Get("col_timestamp"), Time: v.Get("col_time"), Open: v.Get("col_open"),
		High: v.Get("col_high"), Low: v.Get("col_low"), Close: v.Get("col_close"),
		Volume: v.Get("col_volume"), InstrumentColumn: v.Get("col_instrument"),
		Instrument: v.Get("instrument"), AssetType: v.Get("asset_type"),
		TimeFormat: v.Get("time_format"), TimeMarks: v.Get("time_marks"),
		Decimal: v.Get("decimal"), TZ: v.Get("timezone"), Duplicates: v.Get("duplicates"),
	}
	iv, err := candle.ParseInterval(v.Get("interval"))
	if err != nil {
		return m, err
	}
	m.Interval = iv
	if m.Loc, err = time.LoadLocation(m.TZ); err != nil {
		return m, fmt.Errorf("unknown timezone %q", m.TZ)
	}
	if !validOpt(TimeFormats, m.TimeFormat) {
		return m, fmt.Errorf("unknown date format %q", m.TimeFormat)
	}
	if m.TimeMarks != "start" && m.TimeMarks != "end" {
		return m, fmt.Errorf("timestamp must mark the candle start or end, not %q", m.TimeMarks)
	}
	if m.Decimal != "." && m.Decimal != "," {
		return m, fmt.Errorf("decimal separator must be . or ,")
	}
	if m.Duplicates != "reject" && m.Duplicates != "first" && m.Duplicates != "last" {
		return m, fmt.Errorf("duplicate rule must be reject, first or last")
	}
	if m.InstrumentColumn == "" && m.Instrument == "" {
		return m, fmt.Errorf("set an instrument name or map an instrument column")
	}
	return m, nil
}

func validOpt(opts []schema.Option, v string) bool {
	for _, o := range opts {
		if o.Value == v {
			return true
		}
	}
	return false
}

// Record is one parsed row (not yet validated as a candle).
type Record struct {
	Line                   int
	Instrument             string
	Start                  time.Time // UTC
	Open, High, Low, Close float64
	Volume                 *float64
}

// Issue is a row-level problem. Check names one of the validation checks.
type Issue struct {
	Check   string
	Line    int
	Message string
}

const (
	CheckColumns    = "Required columns"
	CheckTimestamps = "Timestamps"
	CheckPrices     = "Prices"
	CheckVolume     = "Volume"
	CheckInstrument = "Instrument"
)

// Result of parsing a table.
type Result struct {
	Records []Record
	Issues  []Issue
	Rows    int
	Missing []string // mapped columns not present in the header, or required columns not mapped
}

// Parse applies the mapping to every row. It never stops early, so the
// report can list all problems.
func (m Mapping) Parse(t *Table) *Result {
	res := &Result{Rows: len(t.Rows)}
	idx := map[string]int{}
	col := func(key, label string, required bool) {
		if label == "" {
			if required {
				res.Missing = append(res.Missing, key+" (not mapped)")
			}
			return
		}
		i := findColumn(t.Header, label)
		if i < 0 {
			res.Missing = append(res.Missing, fmt.Sprintf("%s %q", key, label))
			return
		}
		idx[key] = i
	}
	col("timestamp", m.Timestamp, true)
	col("time", m.Time, false)
	col("open", m.Open, true)
	col("high", m.High, true)
	col("low", m.Low, true)
	col("close", m.Close, true)
	col("volume", m.Volume, false)
	col("instrument", m.InstrumentColumn, false)
	if len(res.Missing) > 0 {
		return res
	}
	cell := func(r []string, key string) string {
		i, ok := idx[key]
		if !ok || i >= len(r) {
			return ""
		}
		return strings.TrimSpace(r[i])
	}
	for n, r := range t.Rows {
		line := n + 1
		if n < len(t.Lines) {
			line = t.Lines[n]
		}
		rec := Record{Line: line, Instrument: m.Instrument}
		ok := true
		if _, has := idx["instrument"]; has {
			rec.Instrument = cell(r, "instrument")
			if rec.Instrument == "" {
				res.Issues = append(res.Issues, Issue{CheckInstrument, line, "instrument is empty"})
				ok = false
			}
		}
		ts := cell(r, "timestamp")
		if _, has := idx["time"]; has {
			ts = strings.TrimSpace(ts + " " + cell(r, "time"))
		}
		start, err := m.parseTime(ts, t.NumericCells)
		if err != nil {
			res.Issues = append(res.Issues, Issue{CheckTimestamps, line, err.Error()})
			ok = false
		} else {
			if m.TimeMarks == "end" {
				start = m.Interval.Prev(start, m.Loc)
			}
			rec.Start = start
		}
		for _, p := range []struct {
			key string
			dst *float64
		}{{"open", &rec.Open}, {"high", &rec.High}, {"low", &rec.Low}, {"close", &rec.Close}} {
			s := cell(r, p.key)
			f, err := m.parseNumber(s, t.NumericCells)
			if err == nil && f <= 0 {
				err = fmt.Errorf("%v is not a positive price", f)
			}
			if err != nil {
				res.Issues = append(res.Issues, Issue{CheckPrices, line, p.key + ": " + err.Error()})
				ok = false
				continue
			}
			*p.dst = f
		}
		if _, has := idx["volume"]; has {
			if s := cell(r, "volume"); s != "" {
				f, err := m.parseNumber(s, t.NumericCells)
				if err == nil && f < 0 {
					err = fmt.Errorf("%v is negative", f)
				}
				if err != nil {
					res.Issues = append(res.Issues, Issue{CheckVolume, line, "volume: " + err.Error()})
					ok = false
				} else {
					rec.Volume = &f
				}
			}
		}
		if ok {
			res.Records = append(res.Records, rec)
		}
	}
	return res
}

func findColumn(header []string, label string) int {
	want := norm(label)
	for i, h := range header {
		if norm(h) == want {
			return i
		}
	}
	return -1
}

func norm(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

var machineNumber = regexp.MustCompile(`^-?\d+(\.\d+)?([eE][-+]?\d+)?$`)

// parseNumber reads a price or volume with the configured decimal
// separator; thousands separators (, . ' ’ and spaces) are ignored.
func (m Mapping) parseNumber(s string, numericCells bool) (float64, error) {
	if s == "" {
		return 0, fmt.Errorf("missing")
	}
	clean := s
	if !(numericCells && machineNumber.MatchString(s)) {
		clean = strings.NewReplacer(" ", "", " ", "", "'", "", "’", "").Replace(s)
		if m.Decimal == "," {
			clean = strings.ReplaceAll(clean, ".", "")
			clean = strings.ReplaceAll(clean, ",", ".")
		} else {
			clean = strings.ReplaceAll(clean, ",", "")
		}
	}
	f, err := strconv.ParseFloat(clean, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, fmt.Errorf("%q is not a number", s)
	}
	return f, nil
}

var layouts = map[string][]string{
	"ymd": {"2006-01-02T15:04:05Z07:00", "2006-01-02 15:04:05Z07:00", "2006-01-02T15:04:05", "2006-01-02 15:04:05",
		"2006-01-02T15:04", "2006-01-02 15:04", "2006-01-02", "2006/01/02 15:04:05", "2006/01/02 15:04", "2006/01/02",
		"2006.01.02 15:04:05", "2006.01.02 15:04", "2006.01.02", "20060102 150405", "20060102"},
	"dmy_dot":   {"02.01.2006 15:04:05", "02.01.2006 15:04", "02.01.2006", "2.1.2006 15:04:05", "2.1.2006 15:04", "2.1.2006"},
	"dmy_slash": {"02/01/2006 15:04:05", "02/01/2006 15:04", "02/01/2006", "2/1/2006 15:04:05", "2/1/2006 15:04", "2/1/2006"},
	"mdy_slash": {"01/02/2006 15:04:05", "01/02/2006 15:04", "01/02/2006", "1/2/2006 15:04:05", "1/2/2006 15:04", "1/2/2006",
		"01/02/2006 3:04:05 PM", "01/02/2006 3:04 PM", "1/2/2006 3:04:05 PM", "1/2/2006 3:04 PM"},
}

// parseTime returns the UTC instant of a timestamp. Timestamps without an
// offset are wall-clock times in the source timezone.
func (m Mapping) parseTime(s string, numericCells bool) (time.Time, error) {
	if s == "" {
		return time.Time{}, fmt.Errorf("timestamp is empty")
	}
	format := m.TimeFormat
	if format == "auto" {
		compactDate := len(s) == 8 && (strings.HasPrefix(s, "19") || strings.HasPrefix(s, "20"))
		if f, err := strconv.ParseFloat(s, 64); err == nil && !compactDate && !strings.ContainsAny(s, "-/:") {
			switch {
			case f >= 1e11:
				format = "unix_ms"
			case f >= 1e8:
				format = "unix_s"
			case f > 0 && f < 2_958_466: // Excel serials up to 9999-12-31
				format = "excel"
			default:
				return time.Time{}, fmt.Errorf("%q is not a recognisable timestamp", s)
			}
		} else {
			format = "ymd"
		}
	}
	switch format {
	case "unix_s", "unix_ms", "excel":
		f, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return time.Time{}, fmt.Errorf("%q is not a number (date format %s)", s, format)
		}
		switch format {
		case "unix_s":
			return time.UnixMilli(int64(math.Round(f * 1000))).UTC(), nil
		case "unix_ms":
			return time.UnixMilli(int64(math.Round(f))).UTC(), nil
		}
		if f <= 0 || f >= 2_958_466 {
			return time.Time{}, fmt.Errorf("%q is not an Excel date", s)
		}
		days := math.Floor(f)
		secs := int(math.Round((f - days) * 86400))
		return time.Date(1899, 12, 30+int(days), 0, 0, secs, 0, m.Loc).UTC(), nil
	}
	if format == "ymd" {
		// RFC 3339 with offset / Z first: an explicit offset wins over the
		// source timezone.
		if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
			return t.UTC(), nil
		}
	}
	for _, l := range layouts[format] {
		if t, err := time.ParseInLocation(l, s, m.Loc); err == nil {
			return t.UTC(), nil
		}
	}
	hint := ""
	if format == "ymd" && m.TimeFormat == "auto" {
		hint = " — choose the date format (e.g. DD.MM.YYYY)"
	}
	return time.Time{}, fmt.Errorf("%q is not a valid timestamp%s", s, hint)
}
