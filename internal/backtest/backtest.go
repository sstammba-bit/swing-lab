// Package backtest is the portfolio simulator (§16–19). It is driven by
// the engine candle by candle and only ever acts on what is known at that
// moment: a signal produced at a candle's close can at the earliest be
// filled at that close (entry "confirmation close") or at the next
// candle's open; exits use only the current candle.
//
// Within one candle the order is: fills at the open, then stop-loss /
// trailing stop, then target (when a stop and a target are both touched
// in the same candle the stop is assumed first — conservative), then, at
// the close, exits on newly confirmed swing highs or the candle limit,
// then new entries at the close. Long positions only in v1 (TASK-001).
package backtest

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"swing-lab/internal/candle"
	"swing-lab/internal/engine"
	"swing-lab/internal/schema"
	"swing-lab/internal/strategy"
	"swing-lab/internal/swing"
)

// Config holds every assumption of a backtest; it is stored with the run.
// JSON names equal the form field names.
type Config struct {
	Entry          string  `json:"entry"`        // next_open | confirm_close | break_above
	EntryWithin    int     `json:"entry_within"` // break_above: candles to wait
	ExitSwingHigh  bool    `json:"exit_swing_high"`
	TargetPct      float64 `json:"target_pct"`
	StopPct        float64 `json:"stop_pct"`
	TrailingPct    float64 `json:"trailing_pct"`
	MaxCandles     int     `json:"max_candles"`
	Capital        float64 `json:"capital"`
	Sizing         string  `json:"sizing"` // pct | qty
	SizePct        float64 `json:"size_pct"`
	Quantity       float64 `json:"quantity"`
	FeePct         float64 `json:"fee_pct"`   // per side, % of traded value
	FeeFixed       float64 `json:"fee_fixed"` // per side, currency
	Spread         float64 `json:"spread"`    // full bid/ask spread in price units
	SlippagePct    float64 `json:"slippage_pct"`
	MaxPositions   int     `json:"max_positions"`
	Direction      string  `json:"direction"` // long (short: later)
	SameCandleRule string  `json:"same_candle_rule"`
}

const sameCandleRule = "stop before target when both are touched in one candle"

func yesNo() []schema.Option { return []schema.Option{schema.O("yes", "yes"), schema.O("no", "no")} }

// Fields describe the form (names = JSON names above).
func Fields() []schema.Field {
	ge, gx, gc := "Entry (§17)", "Exit (§17) — first one hit wins; 0 = off; end of data always closes", "Capital and costs (§18)"
	return []schema.Field{
		{Name: "entry", Help: "When a position is bought after a signal: at the next candle's open (realistic default), at the close of the signal candle, or when the price breaks above the high of the S2 candle.", Label: "Enter at", Kind: schema.Select, Default: "next_open", Group: ge, Options: []schema.Option{
			schema.O("next_open", "open of the candle after the signal"),
			schema.O("confirm_close", "close of the signal (confirmation) candle"),
			schema.O("break_above", "break above the S2 candle high")}},
		{Name: "entry_within", Help: "'Break above' entry only: the signal expires if the price hasn't broken above the level within this many candles.", Label: "Break above: wait at most (candles)", Kind: schema.Number, Default: "5", Group: ge},
		{Name: "exit_swing_high", Label: "Exit at the next confirmed swing high", Kind: schema.Select, Default: "yes", Options: yesNo(), Group: gx,
			Help: "Sell at the close of the candle that confirms the next swing high after the entry (swing highs formed before the entry are ignored)."},
		{Name: "target_pct", Help: "Take profit when the price rises this % above the entry price. 0 = off.", Label: "Target (% above entry)", Kind: schema.Number, Default: "0", Group: gx},
		{Name: "stop_pct", Help: "Stop loss when the price falls this % below the entry price. 0 = off. If stop and target are both touched in one candle, the stop is assumed first.", Label: "Stop loss (% below entry)", Kind: schema.Number, Default: "0", Group: gx},
		{Name: "trailing_pct", Help: "Sell when the price falls this % below the highest high since entry. 0 = off.", Label: "Trailing stop (% below highest high)", Kind: schema.Number, Default: "0", Group: gx},
		{Name: "max_candles", Help: "Sell at the close after this many candles in the trade. 0 = no limit.", Label: "Max candles in the trade", Kind: schema.Number, Default: "0", Group: gx},
		{Name: "capital", Help: "Money available at the start of the backtest.", Label: "Initial capital", Kind: schema.Number, Default: "10000", Group: gc},
		{Name: "sizing", Help: "Size each position as a % of the current capital, or as a fixed number of units.", Label: "Position size", Kind: schema.Select, Default: "pct", Group: gc,
			Options: []schema.Option{schema.O("pct", "% of capital"), schema.O("qty", "fixed quantity")}},
		{Name: "size_pct", Help: "With '% of capital': the share of current capital put into each position (100 = all of it).", Label: "% of capital per position", Kind: schema.Number, Default: "100", Group: gc},
		{Name: "quantity", Help: "With 'fixed quantity': the number of units bought per trade.", Label: "Fixed quantity", Kind: schema.Number, Default: "1", Group: gc},
		{Name: "fee_pct", Help: "Commission per buy and per sell, as a % of the traded value (0.05 = 0.05 %).", Label: "Fee per side (% of value)", Kind: schema.Number, Default: "0.05", Group: gc},
		{Name: "fee_fixed", Help: "Fixed commission per buy and per sell, in money.", Label: "Fee per side (fixed)", Kind: schema.Number, Default: "0", Group: gc},
		{Name: "spread", Label: "Spread (price units)", Kind: schema.Number, Default: "0", Group: gc, Help: "Difference between buy and sell price, in price units; half is paid on entry, half on exit."},
		{Name: "slippage_pct", Help: "Extra price movement against you on each fill, in % (buys a bit higher, sells a bit lower).", Label: "Slippage per side (%)", Kind: schema.Number, Default: "0.02", Group: gc},
		{Name: "max_positions", Help: "How many positions may be open at once. Signals arriving when this limit is reached are skipped.", Label: "Max simultaneous positions", Kind: schema.Number, Default: "1", Group: gc},
		{Name: "direction", Label: "Positions", Kind: schema.Select, Default: "long", Group: gc,
			Options: []schema.Option{schema.O("long", "long only")}, Help: "Long only in this version: buy on signals, sell on exits. Short positions come later."},
	}
}

// FromValues reads and checks a configuration.
func FromValues(v schema.Values) (Config, error) {
	v = schema.WithDefaults(Fields(), v)
	var errs []string
	f := func(name string) float64 {
		x, err := strconv.ParseFloat(v.Get(name), 64)
		if err != nil || x < 0 || math.IsNaN(x) || math.IsInf(x, 0) {
			errs = append(errs, name+" must be a number ≥ 0")
		}
		return x
	}
	i := func(name string) int {
		x, err := strconv.Atoi(v.Get(name))
		if err != nil || x < 0 {
			errs = append(errs, name+" must be a whole number ≥ 0")
		}
		return x
	}
	c := Config{Entry: v.Get("entry"), EntryWithin: i("entry_within"), ExitSwingHigh: v.Get("exit_swing_high") == "yes",
		TargetPct: f("target_pct"), StopPct: f("stop_pct"), TrailingPct: f("trailing_pct"), MaxCandles: i("max_candles"),
		Capital: f("capital"), Sizing: v.Get("sizing"), SizePct: f("size_pct"), Quantity: f("quantity"),
		FeePct: f("fee_pct"), FeeFixed: f("fee_fixed"), Spread: f("spread"), SlippagePct: f("slippage_pct"),
		MaxPositions: i("max_positions"), Direction: v.Get("direction"), SameCandleRule: sameCandleRule}
	switch c.Entry {
	case "next_open", "confirm_close", "break_above":
	default:
		errs = append(errs, "unknown entry rule "+strconv.Quote(c.Entry))
	}
	if c.Sizing != "pct" && c.Sizing != "qty" {
		errs = append(errs, "position size must be pct or qty")
	}
	if c.Direction != "long" {
		errs = append(errs, "only long positions are supported for now")
	}
	if c.Capital <= 0 {
		errs = append(errs, "initial capital must be above 0")
	}
	if c.Sizing == "pct" && (c.SizePct <= 0 || c.SizePct > 100) {
		errs = append(errs, "% of capital must be between 0 and 100")
	}
	if c.Sizing == "qty" && c.Quantity <= 0 {
		errs = append(errs, "quantity must be above 0")
	}
	if c.StopPct >= 100 || c.TrailingPct >= 100 {
		errs = append(errs, "stops must be below 100%")
	}
	if c.MaxPositions < 1 {
		errs = append(errs, "max simultaneous positions must be at least 1")
	}
	if c.Entry == "break_above" && c.EntryWithin < 1 {
		errs = append(errs, "break above: wait at least 1 candle")
	}
	if len(errs) > 0 {
		return c, fmt.Errorf("backtest: %s", strings.Join(errs, "; "))
	}
	return c, nil
}

// Trade is one simulated round trip (§19).
type Trade struct {
	No          int       `json:"no"`
	SignalID    string    `json:"signal_id"`
	SwingIDs    []string  `json:"swing_ids"` // S1, S2 (+ the exit swing high)
	EntryTime   time.Time `json:"entry_time"`
	EntryIndex  int       `json:"entry_index"`
	EntryPrice  float64   `json:"entry_price"` // fill, incl. spread and slippage
	EntryReason string    `json:"entry_reason"`
	ExitTime    time.Time `json:"exit_time"`
	ExitIndex   int       `json:"exit_index"`
	ExitPrice   float64   `json:"exit_price"`
	ExitReason  string    `json:"exit_reason"`
	Quantity    float64   `json:"quantity"`
	Fees        float64   `json:"fees"`
	Slippage    float64   `json:"slippage"` // spread + slippage cost, both sides
	PnL         float64   `json:"pnl"`      // net of everything
	ReturnPct   float64   `json:"return_pct"`
	Candles     int       `json:"candles"`
}

// Metrics are the §19 results.
type Metrics struct {
	SwingLows      int     `json:"swing_lows"`
	SwingHighs     int     `json:"swing_highs"`
	Signals        int     `json:"signals"`
	Trades         int     `json:"trades"`
	Wins           int     `json:"wins"`
	Losses         int     `json:"losses"`
	WinRate        float64 `json:"win_rate_pct"`
	GrossProfit    float64 `json:"gross_profit"`
	GrossLoss      float64 `json:"gross_loss"`
	Net            float64 `json:"net_result"`
	AvgProfit      float64 `json:"avg_profit"`
	AvgLoss        float64 `json:"avg_loss"`
	MaxDrawdown    float64 `json:"max_drawdown"`
	MaxDrawdownPct float64 `json:"max_drawdown_pct"`
	InitialCapital float64 `json:"initial_capital"`
	FinalCapital   float64 `json:"final_capital"`
	ReturnPct      float64 `json:"return_pct"`
	Fees           float64 `json:"fees"`
	Slippage       float64 `json:"slippage"`
	SkippedSignals int     `json:"skipped_signals"` // max positions / cash
	ExpiredEntries int     `json:"expired_entries"` // break above never happened
	UnfilledAtEnd  int     `json:"unfilled_at_end"` // signal on the last candle
	SameCandleRule string  `json:"same_candle_rule"`
}

type position struct {
	t         Trade
	base      float64 // entry price before costs
	stop      float64
	trailHigh float64
	entryFee  float64
	entrySlip float64
	newThis   bool // opened during the current candle
}

type pending struct {
	sig      strategy.Signal
	due      int // next_open: candle index of the fill
	deadline int // break_above
}

// Sim implements engine.Sim.
type Sim struct {
	cfg     Config
	cash    float64
	open    []*position
	waiting []pending
	Trades  []Trade
	m       Metrics
	peak    float64
}

func New(cfg Config) *Sim {
	return &Sim{cfg: cfg, cash: cfg.Capital, peak: cfg.Capital,
		m: Metrics{InitialCapital: cfg.Capital, SameCandleRule: sameCandleRule}}
}

func (s *Sim) buyFill(base float64) float64 {
	return base*(1+s.cfg.SlippagePct/100) + s.cfg.Spread/2
}
func (s *Sim) sellFill(base float64) float64 {
	return math.Max(0, base*(1-s.cfg.SlippagePct/100)-s.cfg.Spread/2)
}
func (s *Sim) fee(value float64) float64 { return s.cfg.FeeFixed + value*s.cfg.FeePct/100 }

func (s *Sim) equity(mark func(*position) float64) float64 {
	e := s.cash
	for _, p := range s.open {
		e += p.t.Quantity * mark(p)
	}
	return e
}

// enter opens a position at base price (before costs).
func (s *Sim) enter(sig strategy.Signal, base float64, c candle.Candle, idx int, reason string) {
	if len(s.open) >= s.cfg.MaxPositions {
		s.m.SkippedSignals++
		return
	}
	fill := s.buyFill(base)
	var qty float64
	if s.cfg.Sizing == "qty" {
		qty = s.cfg.Quantity
	} else {
		eq := s.equity(func(p *position) float64 { return base })
		budget := math.Min(s.cash, eq*s.cfg.SizePct/100)
		qty = (budget - s.cfg.FeeFixed) / (fill * (1 + s.cfg.FeePct/100))
	}
	value := qty * fill
	fee := s.fee(value)
	if qty <= 0 || value+fee > s.cash+1e-9 {
		s.m.SkippedSignals++
		return
	}
	s.cash -= value + fee
	var ids []string
	for _, r := range sig.Swings {
		ids = append(ids, r.ID)
	}
	p := &position{base: base, entryFee: fee, entrySlip: qty * (fill - base), trailHigh: base, newThis: true,
		t: Trade{SignalID: sig.ID, SwingIDs: ids, EntryTime: entryTime(c, reason), EntryIndex: idx, EntryPrice: fill,
			EntryReason: reason, Quantity: qty}}
	if s.cfg.StopPct > 0 {
		p.stop = base * (1 - s.cfg.StopPct/100)
	}
	s.open = append(s.open, p)
}

// entryTime: fills at the open happen at the candle start, others at the close.
func entryTime(c candle.Candle, reason string) time.Time {
	if strings.HasPrefix(reason, "open") || strings.HasPrefix(reason, "break") {
		return c.Start
	}
	return c.End
}

func (s *Sim) exit(p *position, base float64, at time.Time, idx int, reason string) {
	fill := s.sellFill(base)
	value := p.t.Quantity * fill
	fee := s.fee(value)
	s.cash += value - fee
	t := p.t
	t.ExitTime, t.ExitIndex, t.ExitPrice, t.ExitReason = at, idx, fill, reason
	t.Fees = p.entryFee + fee
	t.Slippage = p.entrySlip + t.Quantity*(base-fill)
	cost := t.Quantity*t.EntryPrice + p.entryFee
	t.PnL = value - fee - cost
	if cost > 0 {
		t.ReturnPct = t.PnL / cost * 100
	}
	t.Candles = idx - t.EntryIndex
	t.No = len(s.Trades) + 1
	s.Trades = append(s.Trades, t)
	for i, q := range s.open {
		if q == p {
			s.open = append(s.open[:i], s.open[i+1:]...)
			break
		}
	}
}

// BeforeClose: fills at the open (and break-outs during the candle), then
// intrabar stops and targets.
func (s *Sim) BeforeClose(c candle.Candle, idx int) {
	for _, p := range s.open {
		p.newThis = false
	}
	var keep []pending
	for _, w := range s.waiting {
		switch {
		case s.cfg.Entry == "next_open" && w.due == idx:
			s.enter(w.sig, c.Open, c, idx, "open of the candle after the signal")
		case s.cfg.Entry == "break_above" && idx > w.sig.Index && c.High >= w.sig.Level:
			s.enter(w.sig, math.Max(c.Open, w.sig.Level), c, idx, fmt.Sprintf("break above %g (S2 candle high)", w.sig.Level))
		case s.cfg.Entry == "break_above" && idx >= w.deadline:
			s.m.ExpiredEntries++
		default:
			keep = append(keep, w)
		}
	}
	s.waiting = keep

	for _, p := range append([]*position(nil), s.open...) {
		stop, why := p.stop, fmt.Sprintf("stop loss %g%%", s.cfg.StopPct)
		if s.cfg.TrailingPct > 0 {
			if tr := p.trailHigh * (1 - s.cfg.TrailingPct/100); tr > stop {
				stop, why = tr, fmt.Sprintf("trailing stop %g%% below %g", s.cfg.TrailingPct, p.trailHigh)
			}
		}
		if stop > 0 && c.Low <= stop {
			px := stop
			if !p.newThis && c.Open < stop { // gapped through the stop
				px = c.Open
			}
			s.exit(p, px, c.Start, idx, why)
			continue
		}
		if s.cfg.TargetPct > 0 {
			target := p.base * (1 + s.cfg.TargetPct/100)
			if c.High >= target {
				px := target
				if !p.newThis && c.Open > target {
					px = c.Open
				}
				s.exit(p, px, c.Start, idx, fmt.Sprintf("target %g%%", s.cfg.TargetPct))
				continue
			}
		}
		p.trailHigh = math.Max(p.trailHigh, c.High)
	}
}

// AfterClose: exits known at the close, then entries for new signals.
func (s *Sim) AfterClose(st engine.Step) {
	c, idx := st.Candle, st.Index
	s.m.Signals += len(st.Signals)
	for _, sw := range st.Swings {
		if sw.Type == swing.Low {
			s.m.SwingLows++
		} else {
			s.m.SwingHighs++
		}
	}
	for _, p := range append([]*position(nil), s.open...) {
		if s.cfg.ExitSwingHigh {
			if h := firstHighAfter(st.Swings, p.t.EntryTime); h != nil {
				p.t.SwingIDs = append(p.t.SwingIDs, h.ID)
				s.exit(p, c.Close, c.End, idx, fmt.Sprintf("next swing high %g confirmed", h.Price))
				continue
			}
		}
		if s.cfg.MaxCandles > 0 && idx-p.t.EntryIndex >= s.cfg.MaxCandles {
			s.exit(p, c.Close, c.End, idx, fmt.Sprintf("max %d candles", s.cfg.MaxCandles))
		}
	}
	for _, sig := range st.Signals {
		if sig.Type != "buy" {
			continue
		}
		switch s.cfg.Entry {
		case "confirm_close":
			s.enter(sig, c.Close, c, idx, "close of the confirmation candle")
		case "next_open":
			s.waiting = append(s.waiting, pending{sig: sig, due: idx + 1})
		case "break_above":
			s.waiting = append(s.waiting, pending{sig: sig, deadline: idx + s.cfg.EntryWithin})
		}
	}
	eq := s.equity(func(*position) float64 { return c.Close })
	if eq > s.peak {
		s.peak = eq
	}
	if dd := s.peak - eq; dd > s.m.MaxDrawdown {
		s.m.MaxDrawdown = dd
		s.m.MaxDrawdownPct = dd / s.peak * 100
	}
}

// firstHighAfter returns a swing high confirmed now whose centre candle
// started after the entry (a swing that formed before the entry doesn't
// count as the "next" swing high).
func firstHighAfter(sw []swing.Swing, entry time.Time) *swing.Swing {
	for i := range sw {
		if sw[i].Type == swing.High && !sw[i].SwingTime.Before(entry) {
			return &sw[i]
		}
	}
	return nil
}

// Finish closes what is still open at the last close.
func (s *Sim) Finish(last candle.Candle, idx int) {
	for _, p := range append([]*position(nil), s.open...) {
		s.exit(p, last.Close, last.End, idx, "end of data")
	}
	s.m.UnfilledAtEnd = len(s.waiting)
	s.waiting = nil
}

// Metrics computes the §19 results.
func (s *Sim) Metrics() Metrics {
	m := s.m
	m.Trades = len(s.Trades)
	for _, t := range s.Trades {
		m.Fees += t.Fees
		m.Slippage += t.Slippage
		switch {
		case t.PnL > 0:
			m.Wins++
			m.GrossProfit += t.PnL
		case t.PnL < 0:
			m.Losses++
			m.GrossLoss += t.PnL
		}
	}
	m.Net = m.GrossProfit + m.GrossLoss
	if m.Trades > 0 {
		m.WinRate = float64(m.Wins) / float64(m.Trades) * 100
	}
	if m.Wins > 0 {
		m.AvgProfit = m.GrossProfit / float64(m.Wins)
	}
	if m.Losses > 0 {
		m.AvgLoss = m.GrossLoss / float64(m.Losses)
	}
	m.FinalCapital = s.cash
	m.ReturnPct = (s.cash - m.InitialCapital) / m.InitialCapital * 100
	return m
}
