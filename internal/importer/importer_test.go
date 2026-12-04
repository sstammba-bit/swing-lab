package importer_test

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	_ "swing-lab/internal/connector/file"
	_ "swing-lab/internal/connector/pgsource"

	"swing-lab/internal/importer"
	"swing-lab/internal/schema"
	"swing-lab/internal/store"
	"swing-lab/internal/testutil"
)

var ctx = context.Background()

var mapping = schema.Values{"col_timestamp": "ts", "col_open": "open", "col_high": "high", "col_low": "low",
	"col_close": "close", "col_volume": "volume", "col_instrument": "symbol", "interval": "1h", "asset_type": "crypto"}

func newConfig(t *testing.T, st *store.Store, typ, name string, extra schema.Values, secret string) *store.ConnectorConfig {
	t.Helper()
	v := schema.Values{}
	for k, x := range mapping {
		v[k] = x
	}
	for k, x := range extra {
		v[k] = x
	}
	c := &store.ConnectorConfig{Type: typ, Name: name, Settings: v}
	if err := st.SaveConnectorConfig(ctx, c, secret, testutil.User); err != nil {
		t.Fatal(err)
	}
	c, err := st.ConnectorConfig(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// rows gives n hourly candles per symbol from 2024-01-01 00:00 UTC.
func rows(symbols []string, from, n int) [][]any {
	var out [][]any
	t0 := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, s := range symbols {
		for i := from; i < from+n; i++ {
			o := 100 + float64(i)
			out = append(out, []any{s, t0.Add(time.Duration(i) * time.Hour), o, o + 2.5, o - 1.25, o + 1, float64(i) * 10})
		}
	}
	return out
}

func csvOf(rs [][]any) []byte {
	var b strings.Builder
	b.WriteString("symbol,ts,open,high,low,close,volume\n")
	for _, r := range rs {
		fmt.Fprintf(&b, "%s,%s,%v,%v,%v,%v,%v\n", r[0], r[1].(time.Time).Format(time.RFC3339), r[2], r[3], r[4], r[5], r[6])
	}
	return []byte(b.String())
}

func sourceTable(t *testing.T, url string, rs [][]any) {
	t.Helper()
	db, err := sql.Open("postgres", url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE SEQUENCE IF NOT EXISTS x`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS src_ohlc (symbol text, ts timestamptz, open numeric, high numeric, low numeric, close numeric, volume numeric)`); err != nil {
		t.Fatal(err)
	}
	for _, r := range rs {
		if _, err := db.Exec(`INSERT INTO src_ohlc VALUES ($1,$2,$3,$4,$5,$6,$7)`, r...); err != nil {
			t.Fatal(err)
		}
	}
}

func TestFileImportSavesDataset(t *testing.T) {
	st, _ := testutil.Store(t)
	c := newConfig(t, st, "file", "csv", nil, "")
	up, err := st.SaveUpload(ctx, "btc.csv", csvOf(rows([]string{"BTCUSDT"}, 0, 48)), testutil.User)
	if err != nil {
		t.Fatal(err)
	}
	req := importer.Request{Config: c, Settings: c.Settings, UploadID: up}
	res, err := importer.Check(ctx, st, req)
	if err != nil || !res.Report.OK() || res.Report.Candles() != 48 {
		t.Fatalf("check: %v %+v", err, res)
	}
	if ds, _ := st.Datasets(ctx, store.Everyone); len(ds) != 0 {
		t.Fatal("check wrote data")
	}
	ids, _, err := importer.Save(ctx, st, req, testutil.User)
	if err != nil {
		t.Fatal(err)
	}
	d, err := st.Dataset(ctx, ids[0])
	if err != nil {
		t.Fatal(err)
	}
	if d.Count != 48 || d.Instrument != "BTCUSDT" || d.AssetType != "crypto" || d.Interval != "1h" || d.SourceID != fmt.Sprintf("file:%d", c.ID) {
		t.Fatalf("%+v", d)
	}
	ims, _ := st.Imports(ctx, d.ID)
	if len(ims) != 1 || ims[0].RowsAdded != 48 || !strings.Contains(string(ims[0].Report), `"checks"`) {
		t.Fatalf("%+v", ims)
	}
	// The configuration is in use now.
	if err := st.DeleteConnectorConfig(ctx, c.ID); err == nil {
		t.Fatal("deleted a configuration with datasets")
	}
}

func TestFailingDataIsNotSaved(t *testing.T) {
	st, _ := testutil.Store(t)
	c := newConfig(t, st, "file", "csv", nil, "")
	data := csvOf(rows([]string{"X"}, 0, 5))
	data = append(data, []byte("X,2024-01-01T05:00:00Z,10,9,11,10,1\n")...) // high < low
	up, _ := st.SaveUpload(ctx, "x.csv", data, testutil.User)
	_, res, err := importer.Save(ctx, st, importer.Request{Config: c, Settings: c.Settings, UploadID: up}, testutil.User)
	if err == nil || res.Report.OK() {
		t.Fatal("saved data with errors")
	}
	if ds, _ := st.Datasets(ctx, store.Everyone); len(ds) != 0 {
		t.Fatal("dataset written")
	}
}

func TestPostgresLoadsAndFileGiveTheSameCandles(t *testing.T) {
	st, url := testutil.Store(t)
	src := rows([]string{"BTCUSDT", "ETHUSDT"}, 0, 24)
	sourceTable(t, url, src)
	pg := newConfig(t, st, "postgres", "pg", schema.Values{"source": "table", "table": "public.src_ohlc"}, url)
	if !pg.HasSecret {
		t.Fatal("secret not stored")
	}
	// The URL is not stored in clear text.
	var raw []byte
	st.DB.QueryRow(`SELECT secret FROM connector_configs WHERE id = $1`, pg.ID).Scan(&raw)
	if strings.Contains(string(raw), "postgres://") {
		t.Fatal("secret stored in clear text")
	}

	// Complete load: one dataset per instrument.
	ids, _, err := importer.Save(ctx, st, importer.Request{Config: pg, Settings: pg.Settings}, testutil.User)
	if err != nil || len(ids) != 2 {
		t.Fatalf("%v %v", ids, err)
	}

	// Same data from a CSV file (criterion 3).
	fc := newConfig(t, st, "file", "csv", nil, "")
	up, _ := st.SaveUpload(ctx, "both.csv", csvOf(src), testutil.User)
	fids, _, err := importer.Save(ctx, st, importer.Request{Config: fc, Settings: fc.Settings, UploadID: up, Instrument: "ETHUSDT"}, testutil.User)
	if err != nil || len(fids) != 1 {
		t.Fatalf("%v %v", fids, err)
	}
	var pgEth *store.Dataset
	for _, id := range ids {
		d, _ := st.Dataset(ctx, id)
		if d.Instrument == "ETHUSDT" {
			pgEth = d
		}
	}
	fileEth, _ := st.Dataset(ctx, fids[0])
	a, _ := st.Candles(ctx, pgEth, 0, 0)
	b, _ := st.Candles(ctx, fileEth, 0, 0)
	if len(a) != 24 || len(a) != len(b) {
		t.Fatalf("%d vs %d candles", len(a), len(b))
	}
	for i := range a {
		x, y := a[i], b[i]
		x.Source, y.Source = "", ""
		if !x.Start.Equal(y.Start) || !x.End.Equal(y.End) || x.Open != y.Open || x.High != y.High || x.Low != y.Low ||
			x.Close != y.Close || *x.Volume != *y.Volume || x.Instrument != y.Instrument || x.Interval != y.Interval {
			t.Fatalf("candle %d differs:\n%+v\n%+v", i, a[i], b[i])
		}
	}
}

func TestPostgresInstrumentRangeAndIncremental(t *testing.T) {
	st, url := testutil.Store(t)
	sourceTable(t, url, rows([]string{"BTCUSDT", "ETHUSDT"}, 0, 48))
	pg := newConfig(t, st, "postgres", "pg", schema.Values{"source": "query",
		"query": "SELECT symbol, ts, open, high, low, close, volume FROM src_ohlc WHERE symbol <> 'none';"}, url)

	// One instrument, one day.
	res, err := importer.Check(ctx, st, importer.Request{Config: pg, Settings: pg.Settings, Instrument: "BTCUSDT", From: "2024-01-02", To: "2024-01-02"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Report.Series) != 1 || res.Report.Candles() != 24 || res.Report.Series[0].First.Day() != 2 {
		t.Fatalf("%+v", res.Report.Series)
	}

	// First day only, then append what the source gains.
	ids, _, err := importer.Save(ctx, st, importer.Request{Config: pg, Settings: pg.Settings, Instrument: "BTCUSDT", To: "2024-01-01"}, testutil.User)
	if err != nil {
		t.Fatal(err)
	}
	sourceTable(t, url, rows([]string{"BTCUSDT"}, 48, 6))
	req := importer.Request{Config: pg, Settings: pg.Settings, AppendTo: ids[0]}
	res, err = importer.Check(ctx, st, req)
	if err != nil {
		t.Fatal(err)
	}
	if s := res.Report.Series[0]; s.Skipped != 24 || s.Count != 30 {
		t.Fatalf("%+v", s)
	}
	if _, _, err := importer.Save(ctx, st, req, testutil.User); err != nil {
		t.Fatal(err)
	}
	d, _ := st.Dataset(ctx, ids[0])
	if d.Count != 54 || !d.LastStart.Equal(time.Date(2024, 1, 3, 5, 0, 0, 0, time.UTC)) {
		t.Fatalf("%+v", d)
	}
	// Nothing new: nothing to save, no duplicates.
	if _, _, err := importer.Save(ctx, st, req, testutil.User); err == nil {
		t.Fatal("empty append saved")
	}
	ims, _ := st.Imports(ctx, d.ID)
	if len(ims) != 2 || ims[0].Mode != "append" {
		t.Fatalf("%d imports", len(ims))
	}
}

func TestPostgresQueryIsReadOnlyAndChecked(t *testing.T) {
	st, url := testutil.Store(t)
	sourceTable(t, url, nil)
	for _, q := range []string{"DELETE FROM src_ohlc", "SELECT 1; DROP TABLE src_ohlc"} {
		pg := newConfig(t, st, "postgres", "bad"+fmt.Sprint(len(q)), schema.Values{"source": "query", "query": q}, url)
		if _, err := importer.Check(ctx, st, importer.Request{Config: pg, Settings: pg.Settings}); err == nil {
			t.Fatalf("query %q accepted", q)
		}
	}
	// A writing function inside a SELECT fails in the read-only transaction.
	pg := newConfig(t, st, "postgres", "sneaky", schema.Values{"source": "query",
		"query": "SELECT * FROM src_ohlc, LATERAL (SELECT nextval('x')) n"}, url)
	if _, err := importer.Check(ctx, st, importer.Request{Config: pg, Settings: pg.Settings}); err == nil {
		t.Fatal("expected an error")
	}
}
