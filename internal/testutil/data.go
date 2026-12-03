package testutil

import (
	"context"
	"math"
	"testing"
	"time"

	"swing-lab/internal/candle"
	"swing-lab/internal/schema"
	"swing-lab/internal/store"
)

// Wave returns n daily candles (UTC midnight from 2024-01-01) following a
// sine wave with a 12-candle period: clear swing lows at i ≡ 9 and swing
// highs at i ≡ 3 (mod 12).
func Wave(n int) []candle.Candle {
	t0 := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	cs := make([]candle.Candle, n)
	for i := range cs {
		v := 100 + 10*math.Sin(2*math.Pi*float64(i)/12)
		v = math.Round(v*1e6) / 1e6
		vol := 1000.0
		s := t0.AddDate(0, 0, i)
		cs[i] = candle.Candle{Instrument: "WAVE", Interval: candle.Interval("1d"), Start: s, End: s.AddDate(0, 0, 1),
			Open: v, High: v + 1, Low: v - 1, Close: v, Volume: &vol, Status: candle.Closed, Source: "file:1"}
	}
	return cs
}

// Dataset stores candles as a new dataset (behind a file connector
// configuration) and returns it.
func Dataset(t *testing.T, st *store.Store, cs []candle.Candle) *store.Dataset {
	t.Helper()
	ctx := context.Background()
	cfg := &store.ConnectorConfig{Type: "file", Name: "test data " + time.Now().Format(time.RFC3339Nano), Settings: schema.Values{}, Enabled: true}
	if err := st.SaveConnectorConfig(ctx, cfg, "", User); err != nil {
		t.Fatal(err)
	}
	ids, err := st.CreateDatasets(ctx, []store.NewDataset{{Name: "wave 1d", ConnectorConfigID: cfg.ID, SourceID: "file:1",
		SourceName: cfg.Name, AssetType: "index", SourceTZ: "UTC"}}, [][]candle.Candle{cs}, store.ImportRecord{}, User)
	if err != nil {
		t.Fatal(err)
	}
	d, err := st.Dataset(ctx, ids[0])
	if err != nil {
		t.Fatal(err)
	}
	return d
}
