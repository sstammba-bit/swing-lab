package file

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/xuri/excelize/v2"

	"swing-lab/internal/connector"
	"swing-lab/internal/schema"
)

func cfg(extra schema.Values) connector.Config {
	v := schema.Values{"col_timestamp": "Date", "col_open": "Open", "col_high": "High", "col_low": "Low",
		"col_close": "Close", "instrument": "SMI", "interval": "1d"}
	for k, x := range extra {
		v[k] = x
	}
	return connector.Config{ID: 1, Settings: v}
}

func TestCSVSemicolonDecimalComma(t *testing.T) {
	data := string(rune(0xFEFF)) + "Date;Open;High;Low;Close;Volume\n02.01.2024;11.000,5;11.100;10.900;11.050;1.200\n\n03.01.2024;11.050;11.200;11.000;11.150;\n"
	c := cfg(schema.Values{"decimal": ",", "time_format": "dmy_dot", "col_volume": "Volume"})
	in := connector.LoadInput{File: &connector.File{Name: "smi.csv", Data: []byte(data)}}
	l, err := conn{}.Load(context.Background(), c, in)
	if err != nil {
		t.Fatal(err)
	}
	p := l.Parsed
	if len(p.Issues) > 0 || len(p.Records) != 2 {
		t.Fatalf("issues %v records %d", p.Issues, len(p.Records))
	}
	if p.Records[0].Open != 11000.5 || *p.Records[0].Volume != 1200 || p.Records[1].Volume != nil {
		t.Fatalf("%+v", p.Records[0])
	}
	if p.Records[1].Line != 4 {
		t.Fatalf("line %d (empty line must be skipped but counted)", p.Records[1].Line)
	}
}

func xlsx(t *testing.T) []byte {
	t.Helper()
	f := excelize.NewFile()
	f.NewSheet("Prices")
	rows := [][]any{
		{"BTC daily export"},
		{"Date", "Open", "High", "Low", "Close"},
		{time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC), 42000.5, 43000, 41000, 42500},
		{time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC), 42500, 45000, 42000, 44900.25},
	}
	for i, r := range rows {
		cell, _ := excelize.CoordinatesToCellName(1, i+1)
		if err := f.SetSheetRow("Prices", cell, &r); err != nil {
			t.Fatal(err)
		}
	}
	var buf bytes.Buffer
	if err := f.Write(&buf); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestXLSXSheetHeaderRowAndDates(t *testing.T) {
	data := xlsx(t)
	c := cfg(schema.Values{"sheet": "prices", "header_row": "2", "decimal": ","})
	in := connector.LoadInput{File: &connector.File{Name: "btc.xlsx", Data: data}}
	p, err := conn{}.Preview(context.Background(), c, in, 1)
	if err != nil {
		t.Fatal(err)
	}
	if p.Sheet != "Prices" || len(p.Sheets) != 2 || p.Total != 2 || len(p.Table.Rows) != 1 {
		t.Fatalf("%+v", p)
	}
	l, err := conn{}.Load(context.Background(), c, in)
	if err != nil {
		t.Fatal(err)
	}
	recs := l.Parsed.Records
	if len(l.Parsed.Issues) > 0 || len(recs) != 2 {
		t.Fatalf("%v", l.Parsed.Issues)
	}
	// Number cells stay numbers even with the decimal-comma setting.
	if recs[0].Open != 42000.5 || recs[1].Close != 44900.25 {
		t.Fatalf("%+v", recs)
	}
	if !recs[1].Start.Equal(time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC)) {
		t.Fatal(recs[1].Start)
	}
	if _, err := (conn{}).Preview(context.Background(), cfg(schema.Values{"sheet": "Nope"}), in, 1); err == nil {
		t.Fatal("missing sheet accepted")
	}
}
