package runner_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	_ "swing-lab/internal/connector/file"

	"swing-lab/internal/engine"
	"swing-lab/internal/runner"
	"swing-lab/internal/swing"
	"swing-lab/internal/testutil"
)

func TestAnalyseStoresImmutableRun(t *testing.T) {
	st, _ := testutil.Store(t)
	ctx := context.Background()
	d := testutil.Dataset(t, st, testutil.Wave(120))

	spec := runner.Spec{Swing: swing.Config{Before: 3, After: 3, Method: swing.Strict}}
	id, err := runner.Analyse(ctx, st, d.ID, spec, "Test A", testutil.User)
	if err != nil {
		t.Fatal(err)
	}
	run, err := st.Run(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	// 120 candles, period 12: lows at 9, 21, …, 117 → the last one needs 3
	// candles after it (118, 119, 120) → 9 confirmed lows; highs at 3 … 111 → 10.
	if run.SwingLows != 9 || run.SwingHighs != 10 || run.CandleCount != 120 || run.Status != "finished" {
		t.Fatalf("run: %+v", run)
	}
	sw, err := st.Swings(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(sw) != 19 || sw[0].Type != swing.High || sw[0].CentreIndex != 3 || sw[0].ConfirmIndex != 6 {
		t.Fatalf("swings: %+v", sw[:2])
	}
	var snap runner.Snapshot
	if err := json.Unmarshal(run.Config, &snap); err != nil {
		t.Fatal(err)
	}
	if snap.Dataset.Instrument != "WAVE" || snap.Dataset.Interval != "1d" || snap.Swing.LowPrice != "low" || snap.Swing.Types != "both" {
		t.Fatalf("snapshot: %s", run.Config)
	}

	// Same settings again → new run, same config hash, same swing ids.
	id2, err := runner.Analyse(ctx, st, d.ID, spec, "", testutil.User)
	if err != nil {
		t.Fatal(err)
	}
	run2, _ := st.Run(ctx, id2)
	sw2, _ := st.Swings(ctx, id2)
	if id2 == id || run2.ConfigHash != run.ConfigHash || sw2[0].ID != sw[0].ID {
		t.Fatal("rerun not reproducible")
	}

	// Finished runs and their swings can't be changed.
	if _, err := st.DB.Exec(`UPDATE runs SET swing_lows = 0 WHERE id = $1`, id); err == nil || !strings.Contains(err.Error(), "immutable") {
		t.Fatalf("run update allowed: %v", err)
	}
	if _, err := st.DB.Exec(`UPDATE swings SET price = 0 WHERE run_id = $1`, id); err == nil {
		t.Fatal("swing update allowed")
	}

	// Period filter and a different config → different hash.
	id3, err := runner.Analyse(ctx, st, d.ID, runner.Spec{Swing: swing.Config{Before: 2, After: 2, Method: swing.Pivot, Types: "low"},
		Period: engine.Period{From: "2024-01-13", To: "2024-02-29"}}, "", testutil.User)
	if err != nil {
		t.Fatal(err)
	}
	run3, _ := st.Run(ctx, id3)
	if run3.CandleCount != 48 || run3.SwingHighs != 0 || run3.SwingLows != 4 || run3.ConfigHash == run.ConfigHash {
		t.Fatalf("period run: %+v", run3)
	}
	if _, err := runner.Analyse(ctx, st, d.ID, runner.Spec{Swing: swing.Config{Before: 2, After: 2},
		Period: engine.Period{From: "2030-01-01"}}, "", testutil.User); err != runner.ErrNoCandles {
		t.Fatalf("empty period: %v", err)
	}
	if _, err := runner.Analyse(ctx, st, d.ID, runner.Spec{Swing: swing.Config{Before: 0, After: 2}}, "", testutil.User); err == nil {
		t.Fatal("bad config accepted")
	}

	// Deleting the dataset removes its runs.
	if err := st.DeleteDataset(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
	if runs, _ := st.Runs(ctx, d.ID); len(runs) != 0 {
		t.Fatal("runs left after dataset delete")
	}
}
