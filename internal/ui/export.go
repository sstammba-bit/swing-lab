package ui

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/xuri/excelize/v2"

	"swing-lab/internal/backtest"
	"swing-lab/internal/schema"
	"swing-lab/internal/store"
	"swing-lab/internal/strategy"
	"swing-lab/internal/swing"
)

// backtestValues turns a stored configuration back into form values
// (booleans as yes/no), for display and for prefilling the form.
func backtestValues(c *backtest.Config) schema.Values {
	if c == nil {
		return nil
	}
	b, _ := json.Marshal(c)
	var m map[string]any
	json.Unmarshal(b, &m)
	out := schema.Values{}
	for k, v := range m {
		switch x := v.(type) {
		case bool:
			out[k] = map[bool]string{true: "yes", false: "no"}[x]
		case float64:
			out[k] = strconv.FormatFloat(x, 'f', -1, 64)
		default:
			out[k] = fmt.Sprint(x)
		}
	}
	return out
}

// runData is everything a run produced.
type runData struct {
	v      runView
	d      *store.Dataset
	swings []swing.Swing
	sigs   []strategy.Signal
	trades []backtest.Trade
}

func (u *UI) loadRunData(w http.ResponseWriter, r *http.Request) (*runData, bool) {
	v, d, ok := u.loadRun(w, r)
	if !ok {
		return nil, false
	}
	rd := &runData{v: v, d: d}
	var err error
	if rd.swings, err = u.st.Swings(r.Context(), v.ID); err == nil {
		if rd.sigs, err = u.st.Signals(r.Context(), v.ID); err == nil {
			rd.trades, err = u.st.Trades(r.Context(), v.ID)
		}
	}
	if err != nil {
		u.fail(w, err)
		return nil, false
	}
	return rd, true
}

func f64(x float64) string   { return strconv.FormatFloat(x, 'f', -1, 64) }
func rfc(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func attachment(w http.ResponseWriter, ctype, name string) {
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
}

// ---- tables shared by CSV and XLSX ----

func signalRows(rd *runData) [][]string {
	rows := [][]string{{"signal_id", "strategy", "label", "type", "instrument", "interval", "source", "signal_time_utc",
		"signal_price", "candle_index", "s1_id", "s1_price", "s1_swing_time_utc", "s1_confirm_time_utc",
		"s2_id", "s2_price", "s2_swing_time_utc", "s2_confirm_time_utc", "parameters", "explanation"}}
	for _, s := range rd.sigs {
		row := []string{s.ID, s.Strategy, s.Label, s.Type, s.Instrument, s.Interval, s.Source, rfc(s.Time), f64(s.Price),
			strconv.Itoa(s.Index)}
		for i := 0; i < 2; i++ {
			if i < len(s.Swings) {
				sw := s.Swings[i]
				row = append(row, sw.ID, f64(sw.Price), rfc(sw.SwingTime), rfc(sw.ConfirmTime))
			} else {
				row = append(row, "", "", "", "")
			}
		}
		p, _ := json.Marshal(s.Params)
		rows = append(rows, append(row, string(p), s.Explanation))
	}
	return rows
}

func tradeRows(rd *runData) [][]string {
	rows := [][]string{{"trade", "signal_id", "related_swings", "entry_time_utc", "entry_price", "entry_reason",
		"exit_time_utc", "exit_price", "exit_reason", "quantity", "fees", "spread_and_slippage", "pnl", "return_pct", "candles"}}
	for _, t := range rd.trades {
		rows = append(rows, []string{strconv.Itoa(t.No), t.SignalID, strings.Join(t.SwingIDs, " "), rfc(t.EntryTime),
			f64(t.EntryPrice), t.EntryReason, rfc(t.ExitTime), f64(t.ExitPrice), t.ExitReason, f64(t.Quantity), f64(t.Fees),
			f64(t.Slippage), f64(t.PnL), f64(t.ReturnPct), strconv.Itoa(t.Candles)})
	}
	return rows
}

func swingRows(rd *runData) [][]string {
	rows := [][]string{{"swing_id", "type", "price", "swing_time_utc", "confirm_time_utc", "centre_index", "confirm_index"}}
	for _, s := range rd.swings {
		rows = append(rows, []string{s.ID, string(s.Type), f64(s.Price), rfc(s.SwingTime), rfc(s.ConfirmTime),
			strconv.Itoa(s.CentreIndex), strconv.Itoa(s.ConfirmIndex)})
	}
	return rows
}

func writeCSV(w http.ResponseWriter, name string, rows [][]string) {
	attachment(w, "text/csv; charset=utf-8", name)
	cw := csv.NewWriter(w)
	cw.WriteAll(rows)
}

func (u *UI) exportSignals(w http.ResponseWriter, r *http.Request) {
	if rd, ok := u.loadRunData(w, r); ok {
		writeCSV(w, fmt.Sprintf("run_%d_signals.csv", rd.v.ID), signalRows(rd))
	}
}

func (u *UI) exportTrades(w http.ResponseWriter, r *http.Request) {
	if rd, ok := u.loadRunData(w, r); ok {
		writeCSV(w, fmt.Sprintf("run_%d_trades.csv", rd.v.ID), tradeRows(rd))
	}
}

// exportJSON is the complete run: configuration, metrics and all results.
func (u *UI) exportJSON(w http.ResponseWriter, r *http.Request) {
	rd, ok := u.loadRunData(w, r)
	if !ok {
		return
	}
	attachment(w, "application/json", fmt.Sprintf("run_%d.json", rd.v.ID))
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.Encode(map[string]any{
		"run": map[string]any{"id": rd.v.ID, "name": rd.v.Name, "mode": rd.v.Mode, "created_by": rd.v.CreatedBy,
			"created_at": rd.v.CreatedAt, "config_hash": rd.v.ConfigHash, "candles": rd.v.CandleCount,
			"first_start": rd.v.FirstStart, "last_start": rd.v.LastStart},
		"config": rd.v.Snap, "metrics": rd.v.M, "swings": rd.swings, "signals": rd.sigs, "trades": rd.trades,
	})
}

// exportXLSX writes one workbook: configuration, metrics, trades, signals, swings.
func (u *UI) exportXLSX(w http.ResponseWriter, r *http.Request) {
	rd, ok := u.loadRunData(w, r)
	if !ok {
		return
	}
	f := excelize.NewFile()
	defer f.Close()
	sheet := func(name string, rows [][]string) {
		if name == "Config" {
			f.SetSheetName("Sheet1", name)
		} else {
			f.NewSheet(name)
		}
		for i, row := range rows {
			for j, cell := range row {
				ref, _ := excelize.CoordinatesToCellName(j+1, i+1)
				if x, err := strconv.ParseFloat(cell, 64); err == nil && cell != "" && !strings.HasSuffix(name, "Config") {
					f.SetCellValue(name, ref, x)
				} else {
					f.SetCellStr(name, ref, cell)
				}
			}
		}
		if len(rows) > 0 {
			f.SetPanes(name, &excelize.Panes{Freeze: true, YSplit: 1, TopLeftCell: "A2", ActivePane: "bottomLeft"})
		}
	}
	snap := rd.v.Snap
	cfg := [][]string{{"setting", "value"},
		{"run", strconv.FormatInt(rd.v.ID, 10)}, {"name", rd.v.Name}, {"mode", rd.v.Mode},
		{"dataset", snap.Dataset.Name}, {"instrument", snap.Dataset.Instrument}, {"asset type", snap.Dataset.AssetType},
		{"interval", snap.Dataset.Interval}, {"source", snap.Dataset.SourceName + " (" + snap.Dataset.SourceID + ")"},
		{"source timezone", snap.Dataset.SourceTZ},
		{"period (UTC)", ts(rd.v.FirstStart) + " – " + ts(rd.v.LastStart)}, {"candles", strconv.Itoa(rd.v.CandleCount)},
		{"swing method", string(snap.Swing.Method)}, {"candles before", strconv.Itoa(snap.Swing.Before)},
		{"candles after", strconv.Itoa(snap.Swing.After)}, {"swing types", snap.Swing.Types},
		{"price for lows", snap.Swing.LowPrice}, {"price for highs", snap.Swing.HighPrice}}
	if snap.Strategy != nil {
		cfg = append(cfg, []string{"strategy", rd.v.StrategyLabel()})
		for _, fl := range rd.v.StrategyFields() {
			cfg = append(cfg, []string{"strategy: " + fl.Label, snap.Strategy.Params.Get(fl.Name)})
		}
	}
	if bv := backtestValues(snap.Backtest); bv != nil {
		for _, fl := range backtest.Fields() {
			cfg = append(cfg, []string{"backtest: " + fl.Label, bv.Get(fl.Name)})
		}
		cfg = append(cfg, []string{"backtest: same candle", bv.Get("same_candle_rule")})
	}
	cfg = append(cfg, []string{"config hash", rd.v.ConfigHash}, []string{"created", rd.v.CreatedAt.UTC().Format(time.RFC3339) + " by " + rd.v.CreatedBy})
	sheet("Config", cfg)
	if rd.v.M != nil {
		b, _ := json.Marshal(rd.v.M)
		var m map[string]any
		json.Unmarshal(b, &m)
		rows := [][]string{{"metric", "value"}}
		for _, k := range metricOrder {
			rows = append(rows, []string{k, fmt.Sprint(m[k])})
		}
		sheet("Metrics", rows)
		sheet("Trades", tradeRows(rd))
	}
	if len(rd.sigs) > 0 || snap.Strategy != nil {
		sheet("Signals", signalRows(rd))
	}
	sheet("Swings", swingRows(rd))
	attachment(w, "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", fmt.Sprintf("run_%d.xlsx", rd.v.ID))
	f.Write(w)
}

var metricOrder = []string{"swing_lows", "swing_highs", "signals", "trades", "wins", "losses", "win_rate_pct",
	"gross_profit", "gross_loss", "net_result", "avg_profit", "avg_loss", "max_drawdown", "max_drawdown_pct",
	"initial_capital", "final_capital", "return_pct", "fees", "slippage", "skipped_signals", "expired_entries",
	"unfilled_at_end", "same_candle_rule"}

func ts(t *time.Time) string {
	if t == nil {
		return ""
	}
	return fmtTime(*t)
}

// ---- chart events ----

type signalJSON struct {
	ID    string  `json:"id"`
	Label string  `json:"label"`
	Type  string  `json:"type"`
	I     int     `json:"i"` // candle index
	Price float64 `json:"price"`
	S1    float64 `json:"s1"`
	S2    float64 `json:"s2"`
	Why   string  `json:"why"`
}

type tradeJSON struct {
	No          int     `json:"no"`
	EI          int     `json:"ei"`
	XI          int     `json:"xi"`
	EntryPrice  float64 `json:"entry_price"`
	ExitPrice   float64 `json:"exit_price"`
	EntryReason string  `json:"entry_reason"`
	ExitReason  string  `json:"exit_reason"`
	PnL         float64 `json:"pnl"`
	ReturnPct   float64 `json:"return_pct"`
	Qty         float64 `json:"qty"`
	Costs       float64 `json:"costs"`
}

// eventsJSON serves a run's swings, signals and trades for the chart.
func (u *UI) eventsJSON(w http.ResponseWriter, r *http.Request) {
	rd, ok := u.loadRunData(w, r)
	if !ok {
		return
	}
	sw := make([]swingJSON, len(rd.swings))
	for i, s := range rd.swings {
		sw[i] = swingJSON{ID: s.ID, Type: string(s.Type), Price: s.Price, T: s.SwingTime.Unix(), CT: s.ConfirmTime.Unix(),
			CI: s.CentreIndex, CFI: s.ConfirmIndex}
	}
	sg := make([]signalJSON, len(rd.sigs))
	for i, s := range rd.sigs {
		sg[i] = signalJSON{ID: s.ID, Label: s.Label, Type: s.Type, I: s.Index, Price: s.Price, Why: s.Explanation}
		if len(s.Swings) == 2 {
			sg[i].S1, sg[i].S2 = s.Swings[0].Price, s.Swings[1].Price
		}
	}
	tr := make([]tradeJSON, len(rd.trades))
	for i, t := range rd.trades {
		tr[i] = tradeJSON{No: t.No, EI: t.EntryIndex, XI: t.ExitIndex, EntryPrice: t.EntryPrice, ExitPrice: t.ExitPrice,
			EntryReason: t.EntryReason, ExitReason: t.ExitReason, PnL: t.PnL, ReturnPct: t.ReturnPct, Qty: t.Quantity,
			Costs: t.Fees + t.Slippage}
	}
	writeJSON(w, map[string]any{"swings": sw, "signals": sg, "trades": tr})
}
