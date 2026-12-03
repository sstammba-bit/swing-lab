package ui_test

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"testing"

	_ "swing-lab/internal/strategy/higherswinglow"
	"swing-lab/internal/testutil"
)

func TestAnalyseRunChart(t *testing.T) {
	c := newClient(t)
	d := testutil.Dataset(t, c.st, testutil.Wave(60))
	ds := fmt.Sprintf("/ui/datasets/%d", d.ID)

	body, _ := c.get(ds)
	if !strings.Contains(body, "Analyse swings") || !strings.Contains(body, "No runs yet") {
		t.Fatal("dataset page has no analysis form")
	}
	// Invalid settings are refused with a message.
	body, _ = c.post(ds+"/analyse", url.Values{"before": {"0"}, "after": {"3"}, "method": {"strict"}, "types": {"both"}})
	if !strings.Contains(body, "between 1 and 50") {
		t.Fatal("bad settings accepted")
	}
	body, loc := c.post(ds+"/analyse", url.Values{"before": {"3"}, "after": {"3"}, "method": {"strict"}, "types": {"both"},
		"low_price": {"low"}, "high_price": {"high"}, "run_name": {"Test A"}, "save_as": {"strict 3/3"}})
	if !strings.Contains(loc, "/ui/runs/") || !strings.Contains(body, "Analysis finished") || !strings.Contains(body, "Test A") ||
		!strings.Contains(body, "swing low") {
		t.Fatalf("run page: %s", loc)
	}
	run := strings.Split(loc[len(c.srv.URL):], "?")[0]

	// Comparison list on the dataset page, saved config offered.
	body, _ = c.get(ds)
	if !strings.Contains(body, "Test A") || !strings.Contains(body, "strict 3/3") {
		t.Fatal("run or saved config missing on dataset page")
	}
	body, _ = c.get("/ui/configs")
	if !strings.Contains(body, "strict 3/3") {
		t.Fatal("config list")
	}

	// Chart page and its data.
	body, _ = c.get(run + "/chart")
	if !strings.Contains(body, "lightweight-charts.standalone.production.js") || !strings.Contains(body, "events.json") {
		t.Fatal("chart page")
	}
	var candles []map[string]any
	js, _ := c.get(fmt.Sprintf("%s/candles.json?run=%s", ds, strings.TrimPrefix(run, "/ui/runs/")))
	if err := json.Unmarshal([]byte(js), &candles); err != nil || len(candles) != 60 || candles[0]["t"].(float64) != 1704067200 {
		t.Fatalf("candles.json: %v %d", err, len(candles))
	}
	var swings []map[string]any
	js, _ = c.get(run + "/swings.json")
	if err := json.Unmarshal([]byte(js), &swings); err != nil || len(swings) != 9 {
		t.Fatalf("swings.json: %v %d", err, len(swings))
	}
	for _, s := range swings {
		if s["ct"].(float64) <= s["t"].(float64) {
			t.Fatalf("confirmation before swing: %v", s)
		}
	}
	csv, _ := c.get(run + "/swings.csv")
	if !strings.Contains(csv, "swing_time_utc") || strings.Count(csv, "\n") != 10 {
		t.Fatalf("csv: %s", csv)
	}
	if body, _ = c.get(ds + "/chart"); !strings.Contains(body, "candles.json") {
		t.Fatal("dataset chart")
	}
	if body, _ = c.get("/static/chart.js"); !strings.Contains(body, "createSeriesMarkers") {
		t.Fatal("chart.js not served")
	}

	// Delete the run.
	body, _ = c.post(run+"/delete", url.Values{"confirm": {"yes"}})
	if !strings.Contains(body, "Run deleted") || !strings.Contains(body, "No runs yet") {
		t.Fatal("run not deleted")
	}
}

func TestBacktestRunExports(t *testing.T) {
	c := newClient(t)
	// A rising wave: every swing low is higher than the one before.
	cs := testutil.Wave(120)
	for i := range cs {
		up := float64(i) * 0.5
		cs[i].Open += up
		cs[i].High += up
		cs[i].Low += up
		cs[i].Close += up
	}
	d := testutil.Dataset(t, c.st, cs)
	ds := fmt.Sprintf("/ui/datasets/%d", d.ID)
	body, _ := c.get(ds)
	if !strings.Contains(body, "Higher swing low") || !strings.Contains(body, "b_stop_pct") || !strings.Contains(body, "p_higher_swing_low_min_diff_pct") {
		t.Fatal("strategy / backtest form missing")
	}
	form := url.Values{"before": {"3"}, "after": {"3"}, "method": {"strict"}, "types": {"both"}, "low_price": {"low"}, "high_price": {"high"},
		"strategy": {"higher_swing_low"}, "p_higher_swing_low_label": {"Potential buy signal"}, "backtest": {"1"},
		"b_entry": {"next_open"}, "b_exit_swing_high": {"yes"}, "b_capital": {"10000"}, "b_sizing": {"pct"}, "b_size_pct": {"100"},
		"b_fee_pct": {"0.1"}, "b_slippage_pct": {"0"}, "b_max_positions": {"1"}, "b_direction": {"long"}, "run_name": {"BT A"},
		"save_as": {"hsl bt"}}
	// Backtest without a strategy is refused.
	bad := url.Values{}
	for k, v := range form {
		bad[k] = v
	}
	bad.Del("strategy")
	if body, _ = c.post(ds+"/analyse", bad); !strings.Contains(body, "needs a strategy") {
		t.Fatal("backtest without strategy accepted")
	}
	body, loc := c.post(ds+"/analyse", form)
	if !strings.Contains(body, "Backtest finished") || !strings.Contains(body, "Backtest results") || !strings.Contains(body, "Potential buy signal") {
		t.Fatalf("run page: %s", loc)
	}
	run := strings.Split(loc[len(c.srv.URL):], "?")[0]
	var ev struct {
		Swings  []map[string]any `json:"swings"`
		Signals []map[string]any `json:"signals"`
		Trades  []map[string]any `json:"trades"`
	}
	js, _ := c.get(run + "/events.json")
	if err := json.Unmarshal([]byte(js), &ev); err != nil || len(ev.Signals) == 0 || len(ev.Trades) == 0 {
		t.Fatalf("events: %v %s", err, js[:min(len(js), 300)])
	}
	for _, tr := range ev.Trades {
		if tr["ei"].(float64) > tr["xi"].(float64) {
			t.Fatalf("exit before entry: %v", tr)
		}
	}
	trades, _ := c.get(run + "/trades.csv")
	if !strings.Contains(trades, "entry_reason") || strings.Count(trades, "\n") != len(ev.Trades)+1 {
		t.Fatalf("trades csv: %s", trades)
	}
	if sig, _ := c.get(run + "/signals.csv"); !strings.Contains(sig, "s2_confirm_time_utc") || !strings.Contains(sig, "Higher swing low") {
		t.Fatalf("signals csv: %s", sig)
	}
	if all, _ := c.get(run + "/run.json"); !strings.Contains(all, `"net_result"`) || !strings.Contains(all, `"entry": "next_open"`) {
		t.Fatalf("json export: %s", all[:300])
	}
	if x, _ := c.get(run + "/run.xlsx"); !strings.HasPrefix(x, "PK") {
		t.Fatal("xlsx export is not a zip")
	}
	// Comparison columns and the saved config (with strategy + backtest).
	body, _ = c.get(ds)
	if !strings.Contains(body, "BT A") || !strings.Contains(body, "Win rate") || !strings.Contains(body, "hsl bt") {
		t.Fatal("comparison / saved config")
	}
	if body, _ = c.get(run + "/chart"); !strings.Contains(body, "show-entry") || !strings.Contains(body, "trade-list") {
		t.Fatal("chart toggles")
	}
}
