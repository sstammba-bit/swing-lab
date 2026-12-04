package ui

import (
	"fmt"
	"html/template"
	"net/http"

	"swing-lab/internal/backtest"
	"swing-lab/internal/connector"
	"swing-lab/internal/schema"
	"swing-lab/internal/strategy"
)

// Help (TASK-005): every screen has a "How to use this page" box (shown at
// the top of the page and gathered on the Help page), and fields, column
// headers, results and buttons carry hints shown on mouse-over or tap.
// Settings fields keep their hint next to their definition
// (schema.Field.Help); the hints of fixed page elements are below.

type helpSection struct {
	Key   string // page template name
	Title string
	Intro string
	Steps []string
}

var helpSections = []helpSection{
	{Key: "home", Title: "Datasets (start page)",
		Intro: "A dataset is one series of candles (one instrument, one interval) stored in swing-lab. Everything else — analyses, strategies, backtests, charts — works on a dataset.",
		Steps: []string{
			"To get data in, use the Import box below the list: choose a connector (e.g. the Excel/CSV one) and import a file. No connector yet? Create one under Connectors.",
			"Click a dataset's name to open it: see its candles and import history, run analyses and backtests, open the chart.",
			"Sharing: your own datasets have a dropdown. Private = only you see it; All users = every swing-lab user can see it, chart it and run their own analyses on it. Only you can add data to it, change its sharing or delete it.",
			"The list shows your own datasets and those other users share with everyone. Times are in UTC here; the dataset page and the chart use the dataset's own timezone.",
		}},
	{Key: "connectors", Title: "Connectors",
		Intro: "A connector configuration says where candles come from and how to read them: an Excel/CSV layout, or a database table or query. Configurations are private to you, because they can hold passwords.",
		Steps: []string{
			"Under 'Installed connector types', press Add … configuration to create one (e.g. Excel / CSV file).",
			"Fill in the columns and formats once; every import with this configuration reuses them.",
			"Import opens the import page for a configuration. Make active puts it first on the start page.",
			"Disable a configuration you no longer use instead of deleting it: one that already imported datasets can't be deleted.",
		}},
	{Key: "connector", Title: "Connector configuration",
		Intro: "The settings that tell swing-lab how to read a source. Hover over or tap ⓘ next to a field to see what it means.",
		Steps: []string{
			"Give the configuration a name you will recognise, e.g. 'ES daily (Trading Commodity xlsx)'.",
			"File / Database: where the data is (worksheet and header row for Excel, connection and table for a database).",
			"Column mapping: which column holds the date, open, high, low, close and (optionally) volume, and the instrument name.",
			"Format: candle interval, date format, timezone of the timestamps, decimal separator, what to do with duplicates.",
			"Save, then press Test to check the settings, and go to Import / preview data.",
		}},
	{Key: "import", Title: "Import",
		Intro: "Importing reads the source, checks every row and only then stores the candles — nothing is written until you press Save dataset.",
		Steps: []string{
			"For a file connector: choose the file and press Upload. The source preview shows the first rows and the sheets found.",
			"Check the mapping and formats (pre-filled from the configuration). You can change them for this import only, or tick 'remember these settings' to update the configuration.",
			"Optionally limit the load to one instrument or a date range, and give the dataset a name.",
			"Press Check: the validation report lists missing values, bad prices, duplicates, gaps and timezone issues. Errors block saving; warnings don't.",
			"When the report says 'ready to save', press Save dataset. Then open the dataset to analyse it.",
		}},
	{Key: "dataset", Title: "Dataset page",
		Intro: "Everything about one dataset: its details, the analysis form, the runs made on it (to compare), its imports and its candles.",
		Steps: []string{
			"Chart shows the candles only; to see swings, signals and trades, open the chart of a run.",
			"Analyse: choose the swing settings (method, candles before/after, which swings, which prices). That alone finds swings.",
			"Optionally choose a strategy (Higher swing low) to get buy signals, and tick Backtest to simulate trades with entry/exit rules and costs.",
			"Optionally limit the period, name the run, and save the settings as a configuration to reuse them on any dataset. Press Run.",
			"Each run is stored with its full settings and never changes. Run again with other settings and compare them in the Runs table.",
		}},
	{Key: "run", Title: "Run results",
		Intro: "The result of one analysis or backtest, with the exact settings used. A run never changes; delete it and run again to redo it.",
		Steps: []string{
			"Open chart shows the swings, signals and trades of this run on the candles, with replay.",
			"Backtest results: the figures at the top (hover for explanations), then every trade with its entry and exit reason.",
			"Signals: each one with the two swing lows it compares and a written explanation. Click one to see it on the chart.",
			"Swings: every swing found, with the candle that confirmed it.",
			"Exports: Excel (everything on separate sheets), JSON (everything), or CSV per list. Full configuration shows all settings and the snapshot.",
		}},
	{Key: "chart", Title: "Chart",
		Intro: "Candles of the dataset; for a run also its swing lows (green ▲), swing highs (red ▼), buy signals (blue), entries (yellow) and exits (purple).",
		Steps: []string{
			"Zoom with the mouse wheel or a pinch, drag to move; Period buttons jump to the last month, 3 months, year or everything.",
			"Show: switch each kind of marker on or off. Times: switch between the dataset's timezone and UTC.",
			"Click a candle or marker to see its details on the right. Click a row in the lists below to locate it on the chart.",
			"Replay: Play starts at the left edge of the visible chart and adds one candle at a time; a swing, signal or trade appears only when the candle that made it known closes — exactly what you would have seen live. Step with |▶ and ◀|, change the speed, Show all to leave replay.",
		}},
	{Key: "configs", Title: "Analysis configurations",
		Intro: "Saved settings (swings, strategy, backtest) that can be loaded in the analysis form of any dataset. They are visible to all users; only their creator can replace or delete them.",
		Steps: []string{
			"To save one: in a dataset's analysis form, type a name in 'Save settings as configuration' and run.",
			"To use one: in the analysis form, pick it in 'Start from a saved configuration'; you can still change any value before running.",
			"Deleting or replacing a configuration never changes existing runs: each run keeps its own copy of the settings.",
		}},
	{Key: "help", Title: "Help",
		Intro: "This page gathers the help of every screen, a glossary and the meaning of every setting.",
		Steps: []string{
			"Every page has a 'How to use this page' box at the top; close it once you know the page (it stays closed) and reopen it any time.",
			"ⓘ next to a field, column or button explains it: hover with the mouse, or tap it on a phone.",
			"The ? in the menu opens this page at the section of the page you came from.",
		}},
}

func helpFor(key string) *helpSection {
	for i := range helpSections {
		if helpSections[i].Key == key {
			return &helpSections[i]
		}
	}
	return nil
}

type glossaryEntry struct{ Term, Text string }

var glossary = []glossaryEntry{
	{"Candle", "Open, high, low and close price (and optionally volume) of one interval, e.g. one day for 1d."},
	{"Dataset", "One stored series of candles: one instrument, one interval, from one source."},
	{"Connector", "Where candles come from (Excel/CSV file, Postgres database; Binance and Saxo later) and how to read them."},
	{"Swing low / swing high", "A candle whose low is below (high is above) the candles around it: a local bottom (top)."},
	{"Strict method", "Prices must fall candle after candle into the swing and rise candle after candle out of it (for a low; mirrored for a high)."},
	{"Pivot method", "The centre candle only has to be the lowest (highest) of the whole window; ties are not swings. Finds many more swings than strict."},
	{"Candles before / after", "Size of the window around the centre candle. After = how many later candles are needed before the swing is known."},
	{"Swing time", "Start of the centre candle — where the swing is."},
	{"Confirmation", "A swing becomes known only when the last 'after' candle closes. Signals and trades never use a swing before that moment (no look-ahead)."},
	{"S1, S2", "The two consecutive confirmed swing lows the Higher swing low strategy compares: S1 the earlier, S2 the later one."},
	{"Signal", "A strategy's message at a candle close, e.g. 'Potential bullish restart' when S2 is higher than S1."},
	{"Run", "One analysis or backtest of a dataset, stored with all its settings and results; it never changes."},
	{"Backtest", "Simulation of trades on past data from a strategy's signals, with entry/exit rules, capital and costs."},
	{"Drawdown", "Fall of the account value from its previous peak; max drawdown is the largest such fall."},
	{"Win rate", "Share of closed trades that made a profit."},
	{"Sharing", "Private: only the owner sees the dataset. All users: everyone can see, chart and analyse it; only the owner changes or deletes it."},
}

// hints explain fixed page elements (column headers, results, buttons).
var hints = map[string]string{
	// datasets
	"ds.name":        "Click to open the dataset.",
	"ds.instrument":  "Instrument name given at import, e.g. ES or BTCUSDT.",
	"ds.interval":    "Length of one candle: 1d = daily, 1h = hourly …",
	"ds.asset":       "Kind of instrument (index, crypto, fx …), chosen at import.",
	"ds.candles":     "Number of candles stored.",
	"ds.from":        "Start of the first candle, in UTC (a daily New York candle starts at 04:00 or 05:00 UTC).",
	"ds.to":          "Start of the last candle, in UTC.",
	"ds.source":      "Connector configuration used for the import.",
	"ds.by":          "User who imported the dataset (its owner).",
	"ds.sharing":     "Private = only the owner sees it. All users = everyone can see, chart and analyse it; only the owner adds data, changes sharing or deletes it.",
	"ds.tz":          "Timezone of the source; dates on this page, in runs and on the chart are shown in it.",
	"ds.period":      "First and last candle start, in UTC.",
	"ds.chart":       "Candles only. For swings, signals and trades open a run's chart.",
	"ds.export":      "Download all candles as CSV (times in UTC).",
	"ds.import-more": "Import more data into a dataset from the import page of its connector ('add new records to …', database connectors).",
	"ds.delete":      "Deletes the dataset, its candles and all runs on it. Only the owner can delete.",
	"ds.imports":     "Every import into this dataset with its validation report.",
	// analysis form
	"an.saved":      "Fills the form with a saved configuration; you can still change values before running.",
	"an.method":     "Strict: prices move the same way candle after candle into and out of the swing (few swings). Pivot: the centre is just the lowest/highest of the window (many more swings).",
	"an.types":      "Find swing lows, swing highs or both. The strategy needs lows; the 'next swing high' exit needs highs.",
	"an.before":     "Candles before the centre candle that must be higher (for a low) / lower (for a high).",
	"an.after":      "Candles after the centre candle; the swing is confirmed — known — only when the last of them closes.",
	"an.low_price":  "Which price of each candle is compared to find swing lows (normally Low).",
	"an.high_price": "Which price of each candle is compared to find swing highs (normally High).",
	"an.strategy":   "Optional: a strategy turns confirmed swings into buy signals. 'None' just finds swings.",
	"an.backtest":   "Simulate buying on the signals and selling by the exit rules, with capital and costs. Needs a strategy.",
	"an.period":     "Analyse only part of the dataset (dates in the dataset's timezone, both included). Empty = everything.",
	"an.run_name":   "Optional label shown in the runs table, e.g. 'pivot 3/3 tight stop'.",
	"an.save_as":    "Also save these settings under this name, to reuse them on any dataset. The same name replaces your earlier configuration.",
	"an.run":        "Runs the analysis (and backtest) now and opens the result.",
	// runs table
	"runs.run":     "Run number; click to open its results.",
	"runs.method":  "Swing method used.",
	"runs.before":  "Candles before the centre.",
	"runs.after":   "Candles after the centre (confirmation delay).",
	"runs.types":   "Swing types searched.",
	"runs.prices":  "Price used for lows / highs.",
	"runs.period":  "First and last candle analysed (dataset timezone).",
	"runs.candles": "Candles analysed.",
	"runs.lows":    "Swing lows found.",
	"runs.highs":   "Swing highs found.",
	"runs.signals": "Buy signals produced by the strategy.",
	"runs.trades":  "Trades simulated by the backtest.",
	"runs.created": "When and by whom the run was made.",
	// results
	"m.net":       "Final capital minus initial capital, after fees, spread and slippage.",
	"m.return":    "Net result as a % of the initial capital.",
	"m.final":     "Capital at the end, all positions closed.",
	"m.maxdd":     "Largest fall of the account value from a previous peak, measured at candle closes.",
	"m.trades":    "Closed trades, split into winners and losers.",
	"m.winrate":   "Winning trades as a % of all trades.",
	"m.gross_p":   "Sum of the results of all winning trades.",
	"m.gross_l":   "Sum of the results of all losing trades.",
	"m.avg_p":     "Average result of a winning trade.",
	"m.avg_l":     "Average result of a losing trade.",
	"m.signals":   "Signals received. Skipped = max positions reached or not enough cash; expired = break-above level not reached in time; unfilled = still waiting at the end of the data.",
	"m.costs":     "Total fees paid, and the cost of spread and slippage.",
	"tr.entry":    "Entry time: a fill at an open shows the candle's start, a fill at a close its end.",
	"tr.reason":   "Why the position was opened or closed.",
	"tr.qty":      "Units bought.",
	"tr.fees":     "Fees paid on entry and exit.",
	"tr.slip":     "Cost of spread and slippage for this trade.",
	"tr.pnl":      "Profit or loss of the trade after all costs.",
	"tr.return":   "Result as a % of the money put into the trade.",
	"tr.candles":  "Candles the position was held.",
	"sig.time":    "Close of the candle on which the signal became known.",
	"sig.s1":      "The earlier swing low compared.",
	"sig.s2":      "The later, higher swing low, and the candle close that confirmed it.",
	"sw.time":     "Start of the swing's centre candle.",
	"sw.confirm":  "The candle whose close made the swing known.",
	"sw.index":    "Position of the centre candle in the analysed candles (0 = first).",
	"run.hash":    "Fingerprint of the full configuration: two runs with the same hash used identical settings and data range.",
	"run.exports": "Excel and JSON contain everything (configuration, results, trades, signals, swings); the CSV files one list each.",
	"run.delete":  "Deletes this run and its results; only its creator can.",
	// chart
	"ch.period": "Jump to the last month, 3 months or year of the data, or show everything.",
	"ch.show":   "Switch each kind of marker on or off.",
	"ch.times":  "Show times in the dataset's timezone or in UTC.",
	"ch.replay": "Replays the candles one at a time from the left edge of the visible chart; events appear only when they became known. ◀| and |▶ step one candle, the number is candles per second, Show all ends replay.",
	// connectors
	"cn.status":   "Enabled configurations can import. The active one is offered first on the start page.",
	"cn.datasets": "Datasets imported with this configuration.",
	"cn.types":    "Kinds of sources swing-lab can read. Each configuration is one source + its reading settings.",
	"cn.name":     "A name you will recognise, e.g. 'ES daily (Trading Commodity xlsx)'. Must be unique.",
	"cn.test":     "Checks the saved settings (and the database connection, if any).",
	"cn.delete":   "Possible only while no dataset was imported with it; otherwise disable it.",
	// import
	"im.file":     "The .xlsx or .csv file to import (max 64 MB). It is kept for 24 hours between preview and save.",
	"im.preview":  "The first rows exactly as read from the source, before any checks.",
	"im.only":     "Optional: with an instrument column, import just this instrument.",
	"im.from":     "Optional: first date to import (source timezone, included).",
	"im.to":       "Optional: last date to import (included).",
	"im.mode":     "Create a new dataset, or add only the records after the last candle of an existing one.",
	"im.name":     "Name of the new dataset; default is instrument + interval.",
	"im.remember": "Also store these settings in the connector configuration for the next imports.",
	"im.refresh":  "Re-reads the source preview with the settings above.",
	"im.check":    "Reads and checks every row without saving anything.",
	"im.save":     "Stores the dataset. Runs the same checks again first.",
	"im.report":   "Result of the checks. Errors block saving; warnings are information.",
	// configs
	"cf.settings": "Swing settings of the configuration (strategy and backtest settings are included too when saved with them).",
	"cf.by":       "User who saved it; only they can replace or delete it.",
}

// hintHTML renders the ⓘ marker; help.js shows the text on hover / tap.
// A button (not a span) so that a tap inside a <label> doesn't activate
// the label's input instead.
func hintHTML(text string) template.HTML {
	esc := template.HTMLEscapeString(text)
	return template.HTML(`<button type="button" class="hint" aria-label="` + esc + `" data-hint="` + esc + `">ⓘ</button>`)
}

// hint renders the hint of a fixed page element; an unknown key fails the
// page (caught by the tests).
func hint(key string) (template.HTML, error) {
	t, ok := hints[key]
	if !ok {
		return "", fmt.Errorf("no hint %q", key)
	}
	return hintHTML(t), nil
}

// tip renders a hint for free text (settings fields); nothing if empty.
func tip(text string) template.HTML {
	if text == "" {
		return ""
	}
	return hintHTML(text)
}

// fieldGroup lists the settings of one connector type, strategy or the
// backtest for the Help page's field reference.
type fieldGroup struct {
	Title  string
	Fields []schema.Field
}

func (u *UI) help(w http.ResponseWriter, r *http.Request) {
	var ref []fieldGroup
	for _, c := range connector.All() {
		ref = append(ref, fieldGroup{"Connector: " + c.Label(), c.Settings()})
	}
	for _, f := range strategy.All() {
		ref = append(ref, fieldGroup{"Strategy: " + f.Label, f.Params})
	}
	ref = append(ref, fieldGroup{"Backtest", backtest.Fields()})
	swingKeys := []string{"an.method", "an.types", "an.before", "an.after", "an.low_price", "an.high_price", "an.period"}
	var swing []glossaryEntry
	labels := map[string]string{"an.method": "Method", "an.types": "Swing types", "an.before": "Candles before",
		"an.after": "Candles after", "an.low_price": "Price for lows", "an.high_price": "Price for highs", "an.period": "Period"}
	for _, k := range swingKeys {
		swing = append(swing, glossaryEntry{labels[k], hints[k]})
	}
	u.render(w, r, "help", map[string]any{"Sections": helpSections, "Glossary": glossary, "Reference": ref, "Swing": swing})
}
