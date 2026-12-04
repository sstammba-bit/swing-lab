package ui

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"swing-lab/internal/backtest"
	"swing-lab/internal/engine"
	"swing-lab/internal/runner"
	"swing-lab/internal/schema"
	"swing-lab/internal/store"
	"swing-lab/internal/strategy"
	"swing-lab/internal/swing"
	"swing-lab/internal/user"
)

// runView is a run with its decoded snapshot and metrics.
type runView struct {
	*store.Run
	Snap runner.Snapshot
	M    *backtest.Metrics
}

func viewRun(r *store.Run) runView {
	v := runView{Run: r}
	json.Unmarshal(r.Config, &v.Snap)
	if len(r.Metrics) > 0 {
		v.M = &backtest.Metrics{}
		json.Unmarshal(r.Metrics, v.M)
	}
	return v
}

// StrategyLabel names the run's strategy.
func (v runView) StrategyLabel() string {
	if v.Snap.Strategy == nil {
		return ""
	}
	if f, ok := strategy.Get(v.Snap.Strategy.Name); ok {
		return f.Label
	}
	return v.Snap.Strategy.Name
}

// StrategyFields are the strategy's parameter fields (for display).
func (v runView) StrategyFields() []schema.Field {
	if v.Snap.Strategy == nil {
		return nil
	}
	f, _ := strategy.Get(v.Snap.Strategy.Name)
	return f.Params
}

// configOption is a saved analysis configuration offered in the form.
type configOption struct {
	*store.AnalysisConfig
	Summary string
}

func swingSummary(c swing.Config) string {
	return fmt.Sprintf("%s %d/%d, %s (lows on %s, highs on %s)", c.Method, c.Before, c.After, c.Types, c.LowPrice, c.HighPrice)
}

// datasetRuns adds the analysis form data and the run list to the dataset page.
func (u *UI) datasetRuns(r *http.Request, d *store.Dataset, data map[string]any) error {
	runs, err := u.st.Runs(r.Context(), d.ID)
	if err != nil {
		return err
	}
	var views []runView
	for _, run := range runs {
		views = append(views, viewRun(run))
	}
	cfgs, err := u.st.AnalysisConfigs(r.Context())
	if err != nil {
		return err
	}
	var opts []configOption
	for _, c := range cfgs {
		var s runner.Spec
		json.Unmarshal(c.Config, &s)
		opts = append(opts, configOption{c, swingSummary(s.Swing)})
	}
	data["Runs"] = views
	data["Configs"] = opts
	data["Strategies"] = strategy.All()
	data["BacktestFields"] = backtest.Fields()
	data["BacktestDefaults"] = schema.WithDefaults(backtest.Fields(), nil)
	data["Methods"] = []string{string(swing.Strict), string(swing.Pivot)}
	data["Prices"] = []string{"low", "high", "open", "close"}
	data["MaxSide"] = swing.MaxSide
	return nil
}

// prefixed reads the <prefix><name> inputs of a parameter form.
func prefixed(r *http.Request, prefix string, fields []schema.Field) schema.Values {
	v := schema.Values{}
	for _, f := range fields {
		v[f.Name] = r.FormValue(prefix + f.Name)
	}
	return schema.Pick(fields, v)
}

func specFromForm(r *http.Request) (runner.Spec, error) {
	n := func(k string) int {
		v, _ := strconv.Atoi(strings.TrimSpace(r.FormValue(k)))
		return v
	}
	spec := runner.Spec{
		Swing: swing.Config{Before: n("before"), After: n("after"), Method: swing.Method(r.FormValue("method")),
			Types: r.FormValue("types"), LowPrice: r.FormValue("low_price"), HighPrice: r.FormValue("high_price")},
		Period: engine.Period{From: strings.TrimSpace(r.FormValue("from")), To: strings.TrimSpace(r.FormValue("to"))},
	}
	if name := r.FormValue("strategy"); name != "" {
		f, ok := strategy.Get(name)
		if !ok {
			return spec, fmt.Errorf("unknown strategy %q", name)
		}
		spec.Strategy = &runner.StrategySpec{Name: name, Params: prefixed(r, "p_"+name+"_", f.Params)}
	}
	if r.FormValue("backtest") == "1" {
		if spec.Strategy == nil {
			return spec, runner.ErrBacktestNeedsStrategy
		}
		cfg, err := backtest.FromValues(prefixed(r, "b_", backtest.Fields()))
		if err != nil {
			return spec, err
		}
		spec.Backtest = &cfg
	}
	return spec, nil
}

func (u *UI) analyse(w http.ResponseWriter, r *http.Request) {
	d, ok := u.loadDataset(w, r)
	if !ok {
		return
	}
	id := d.ID
	self := "/ui/datasets/" + r.PathValue("id")
	spec, err := specFromForm(r)
	if err != nil {
		back(w, r, self, "", err)
		return
	}
	cfg, err := spec.Swing.Normalize()
	if err != nil {
		back(w, r, self, "", err)
		return
	}
	if spec.Strategy != nil { // check the parameters before saving them
		if _, vals, err := strategy.Build(spec.Strategy.Name, spec.Strategy.Params, strategy.Meta{}); err != nil {
			back(w, r, self, "", err)
			return
		} else {
			spec.Strategy.Params = vals
		}
	}
	who := user.Name(r.Context())
	if name := strings.TrimSpace(r.FormValue("save_as")); name != "" {
		if err := u.st.SaveAnalysisConfig(r.Context(), name, runner.Spec{Swing: cfg, Strategy: spec.Strategy, Backtest: spec.Backtest}, who); err != nil {
			back(w, r, self, "", err)
			return
		}
	}
	runID, err := runner.Analyse(r.Context(), u.st, id, spec, strings.TrimSpace(r.FormValue("run_name")), who)
	if err != nil {
		back(w, r, self, "", err)
		return
	}
	msg := "Analysis finished."
	if spec.Backtest != nil {
		msg = "Backtest finished."
	}
	back(w, r, "/ui/runs/"+strconv.FormatInt(runID, 10), msg, nil)
}

func (u *UI) loadRun(w http.ResponseWriter, r *http.Request) (runView, *store.Dataset, bool) {
	id, err := pathID(r)
	if err != nil {
		u.fail(w, err)
		return runView{}, nil, false
	}
	run, err := u.st.Run(r.Context(), id)
	if err != nil {
		u.fail(w, err)
		return runView{}, nil, false
	}
	d, err := u.st.Dataset(r.Context(), run.DatasetID)
	if err == nil && !d.VisibleTo(me(r)) { // runs follow their dataset's sharing
		err = notFound("run", id)
	}
	if err != nil {
		u.fail(w, err)
		return runView{}, nil, false
	}
	return viewRun(run), d, true
}

func (u *UI) run(w http.ResponseWriter, r *http.Request) {
	v, d, ok := u.loadRun(w, r)
	if !ok {
		return
	}
	sw, err := u.st.Swings(r.Context(), v.ID)
	if err != nil {
		u.fail(w, err)
		return
	}
	sigs, err := u.st.Signals(r.Context(), v.ID)
	if err != nil {
		u.fail(w, err)
		return
	}
	trades, err := u.st.Trades(r.Context(), v.ID)
	if err != nil {
		u.fail(w, err)
		return
	}
	u.render(w, r, "run", map[string]any{"R": v, "D": d, "Swings": sw, "Signals": sigs, "Trades": trades,
		"Summary": swingSummary(v.Snap.Swing), "BacktestFields": backtest.Fields(), "BT": backtestValues(v.Snap.Backtest)})
}

func (u *UI) deleteRun(w http.ResponseWriter, r *http.Request) {
	v, d, ok := u.loadRun(w, r)
	if !ok {
		return
	}
	if v.CreatedBy != me(r) {
		back(w, r, "/ui/runs/"+r.PathValue("id"), "", errors.New("only the run's creator ("+v.CreatedBy+") can delete it"))
		return
	}
	if r.FormValue("confirm") != "yes" {
		back(w, r, "/ui/runs/"+r.PathValue("id"), "", errors.New("tick the confirmation box to delete"))
		return
	}
	back(w, r, "/ui/datasets/"+strconv.FormatInt(d.ID, 10), "Run deleted.", u.st.DeleteRun(r.Context(), v.ID))
}

func (u *UI) exportSwings(w http.ResponseWriter, r *http.Request) {
	v, d, ok := u.loadRun(w, r)
	if !ok {
		return
	}
	sw, err := u.st.Swings(r.Context(), v.ID)
	if err != nil {
		u.fail(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="run_%d_swings.csv"`, v.ID))
	cw := csv.NewWriter(w)
	c := v.Snap.Swing
	cw.Write([]string{"run", "instrument", "interval", "method", "before", "after", "swing_id", "type", "price",
		"swing_time_utc", "confirm_time_utc", "centre_index", "confirm_index"})
	for _, s := range sw {
		cw.Write([]string{strconv.FormatInt(v.ID, 10), d.Instrument, string(d.Interval), string(c.Method),
			strconv.Itoa(c.Before), strconv.Itoa(c.After), s.ID, string(s.Type), strconv.FormatFloat(s.Price, 'f', -1, 64),
			s.SwingTime.Format(time.RFC3339), s.ConfirmTime.Format(time.RFC3339),
			strconv.Itoa(s.CentreIndex), strconv.Itoa(s.ConfirmIndex)})
	}
	cw.Flush()
}

// ---- chart ----

func (u *UI) chartRun(w http.ResponseWriter, r *http.Request) {
	v, d, ok := u.loadRun(w, r)
	if !ok {
		return
	}
	u.render(w, r, "chart", map[string]any{"D": d, "R": v, "Summary": swingSummary(v.Snap.Swing)})
}

func (u *UI) chartDataset(w http.ResponseWriter, r *http.Request) {
	d, ok := u.loadDataset(w, r)
	if !ok {
		return
	}
	u.render(w, r, "chart", map[string]any{"D": d, "R": runView{}})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(v)
}

type candleJSON struct {
	T int64    `json:"t"` // start, unix seconds UTC
	E int64    `json:"e"` // end
	O float64  `json:"o"`
	H float64  `json:"h"`
	L float64  `json:"l"`
	C float64  `json:"c"`
	V *float64 `json:"v,omitempty"`
}

// candlesJSON serves a dataset's candles for the chart; with ?run= only
// the candles that run processed (its period).
func (u *UI) candlesJSON(w http.ResponseWriter, r *http.Request) {
	d, ok := u.loadDataset(w, r)
	if !ok {
		return
	}
	cs, err := u.st.Candles(r.Context(), d, 0, 0)
	if err != nil {
		u.fail(w, err)
		return
	}
	if runID, _ := strconv.ParseInt(r.URL.Query().Get("run"), 10, 64); runID > 0 {
		run, err := u.st.Run(r.Context(), runID)
		if err != nil || run.DatasetID != d.ID {
			u.fail(w, fmt.Errorf("run %d of dataset %d: %w", runID, d.ID, store.ErrNotFound))
			return
		}
		snap := viewRun(run).Snap
		loc, err := time.LoadLocation(d.SourceTZ)
		if err != nil {
			loc = time.UTC
		}
		if cs, err = snap.Period.Filter(cs, loc); err != nil {
			u.fail(w, err)
			return
		}
	}
	out := make([]candleJSON, len(cs))
	for i, c := range cs {
		out[i] = candleJSON{T: c.Start.Unix(), E: c.End.Unix(), O: c.Open, H: c.High, L: c.Low, C: c.Close, V: c.Volume}
	}
	writeJSON(w, out)
}

type swingJSON struct {
	ID    string  `json:"id"`
	Type  string  `json:"type"`
	Price float64 `json:"price"`
	T     int64   `json:"t"`  // swing time (centre candle start)
	CT    int64   `json:"ct"` // confirmation time
	CI    int     `json:"ci"` // centre index
	CFI   int     `json:"cfi"`
}

func (u *UI) swingsJSON(w http.ResponseWriter, r *http.Request) {
	v, _, ok := u.loadRun(w, r)
	if !ok {
		return
	}
	sw, err := u.st.Swings(r.Context(), v.ID)
	if err != nil {
		u.fail(w, err)
		return
	}
	out := make([]swingJSON, len(sw))
	for i, s := range sw {
		out[i] = swingJSON{ID: s.ID, Type: string(s.Type), Price: s.Price, T: s.SwingTime.Unix(), CT: s.ConfirmTime.Unix(),
			CI: s.CentreIndex, CFI: s.ConfirmIndex}
	}
	writeJSON(w, out)
}

// ---- saved configurations ----

func (u *UI) configs(w http.ResponseWriter, r *http.Request) {
	cfgs, err := u.st.AnalysisConfigs(r.Context())
	if err != nil {
		u.fail(w, err)
		return
	}
	var opts []configOption
	for _, c := range cfgs {
		var s runner.Spec
		json.Unmarshal(c.Config, &s)
		opts = append(opts, configOption{c, swingSummary(s.Swing)})
	}
	u.render(w, r, "configs", map[string]any{"Configs": opts})
}

func (u *UI) deleteConfig(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		u.fail(w, err)
		return
	}
	err = u.st.DeleteAnalysisConfig(r.Context(), id, me(r))
	if errors.Is(err, store.ErrNotFound) {
		err = errors.New("only the configuration's creator can delete it")
	}
	back(w, r, "/ui/configs", "Configuration deleted.", err)
}
