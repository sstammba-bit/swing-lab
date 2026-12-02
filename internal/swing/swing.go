// Package swing detects swing lows and highs incrementally (requirements
// §10–11). The detector is fed closed candles one at a time, in time
// order, and only ever judges the candle `After` positions back, so a
// swing is emitted exactly when its last confirming candle closes: it can
// never be known before its confirmation time, whether the candles come
// from a stored dataset or a live feed.
package swing

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"swing-lab/internal/candle"
)

type Method string

const (
	Strict Method = "strict" // monotonic on both sides (§10.1–10.2)
	Pivot  Method = "pivot"  // extreme of the whole window (§10.3–10.4)
)

type Type string

const (
	Low  Type = "low"
	High Type = "high"
)

// MaxSide bounds Before and After.
const MaxSide = 50

// Config is one swing-detection setup. Before and After may differ.
type Config struct {
	Before    int    `json:"before"`
	After     int    `json:"after"`
	Method    Method `json:"method"`
	Types     string `json:"types"`      // low, high or both
	LowPrice  string `json:"low_price"`  // price field for lows (default low)
	HighPrice string `json:"high_price"` // price field for highs (default high)
}

// Normalize fills defaults and checks the configuration.
func (c Config) Normalize() (Config, error) {
	if c.Method == "" {
		c.Method = Strict
	}
	if c.Types == "" {
		c.Types = "both"
	}
	if c.LowPrice == "" {
		c.LowPrice = "low"
	}
	if c.HighPrice == "" {
		c.HighPrice = "high"
	}
	if c.Before < 1 || c.Before > MaxSide || c.After < 1 || c.After > MaxSide {
		return c, fmt.Errorf("candles before and after must be between 1 and %d", MaxSide)
	}
	if c.Method != Strict && c.Method != Pivot {
		return c, fmt.Errorf("unknown method %q (strict or pivot)", c.Method)
	}
	if c.Types != "low" && c.Types != "high" && c.Types != "both" {
		return c, fmt.Errorf("swing types must be low, high or both, not %q", c.Types)
	}
	for _, p := range []string{c.LowPrice, c.HighPrice} {
		if _, err := field(p); err != nil {
			return c, err
		}
	}
	return c, nil
}

// Hash identifies a normalized configuration (stable across runs).
func (c Config) Hash() string {
	b, _ := json.Marshal(c)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:8])
}

func field(name string) (func(candle.Candle) float64, error) {
	switch name {
	case "low":
		return func(c candle.Candle) float64 { return c.Low }, nil
	case "high":
		return func(c candle.Candle) float64 { return c.High }, nil
	case "open":
		return func(c candle.Candle) float64 { return c.Open }, nil
	case "close":
		return func(c candle.Candle) float64 { return c.Close }, nil
	}
	return nil, fmt.Errorf("unknown price field %q (low, high, open or close)", name)
}

// Swing is a confirmed swing.
type Swing struct {
	ID          string    `json:"id"`
	Type        Type      `json:"type"`
	Price       float64   `json:"price"`
	SwingTime   time.Time `json:"swing_time"`   // start of the centre candle
	ConfirmTime time.Time `json:"confirm_time"` // end of the After-th candle after it
	// Positions in the stream of candles fed to the detector (0-based).
	CentreIndex  int `json:"centre_index"`
	ConfirmIndex int `json:"confirm_index"`
}

// Detector is the incremental detector for one instrument and interval.
type Detector struct {
	cfg       Config
	key       string // source/instrument/interval, part of every swing id
	hash      string
	low, high func(candle.Candle) float64
	window    []candle.Candle
	n         int // candles fed so far
	last      time.Time
	wantLow   bool
	wantHigh  bool
}

// New returns a detector. key identifies the candle stream (e.g.
// "file:3/BTCUSDT/1h"); together with the config it makes swing ids
// deterministic, so re-processing the same data yields the same ids.
func New(cfg Config, key string) (*Detector, error) {
	cfg, err := cfg.Normalize()
	if err != nil {
		return nil, err
	}
	d := &Detector{cfg: cfg, key: key, hash: cfg.Hash(),
		wantLow: cfg.Types != "high", wantHigh: cfg.Types != "low"}
	d.low, _ = field(cfg.LowPrice)
	d.high, _ = field(cfg.HighPrice)
	return d, nil
}

func (d *Detector) Config() Config { return d.cfg }

var ErrOrder = errors.New("candles must be closed and fed in time order")

// Push feeds the next closed candle and returns the swings it confirms
// (at most one low and one high, both centred `After` candles back).
func (d *Detector) Push(c candle.Candle) ([]Swing, error) {
	if c.Status != candle.Closed || (d.n > 0 && !c.Start.After(d.last)) {
		return nil, ErrOrder
	}
	d.last = c.Start
	d.n++
	size := d.cfg.Before + 1 + d.cfg.After
	d.window = append(d.window, c)
	if len(d.window) > size {
		d.window = d.window[1:]
	}
	if len(d.window) < size {
		return nil, nil
	}
	var out []Swing
	centre := d.window[d.cfg.Before]
	confirm := d.window[size-1]
	emit := func(t Type, price float64) {
		out = append(out, Swing{
			ID: d.id(t, centre.Start), Type: t, Price: price,
			SwingTime: centre.Start, ConfirmTime: confirm.End,
			CentreIndex: d.n - 1 - d.cfg.After, ConfirmIndex: d.n - 1,
		})
	}
	if d.wantLow && d.isSwing(d.low, true) {
		emit(Low, d.low(centre))
	}
	if d.wantHigh && d.isSwing(d.high, false) {
		emit(High, d.high(centre))
	}
	return out, nil
}

// isSwing judges the window's centre. For lows, "lower" means a smaller
// price; for highs the comparisons are mirrored. Equal prices never make
// a swing (TASK-001: ties are not swings).
func (d *Detector) isSwing(price func(candle.Candle) float64, low bool) bool {
	beyond := func(a, b float64) bool { // a strictly more extreme than b
		if low {
			return a < b
		}
		return a > b
	}
	w, b := d.window, d.cfg.Before
	if d.cfg.Method == Pivot {
		p := price(w[b])
		for i := range w {
			if i != b && !beyond(p, price(w[i])) {
				return false
			}
		}
		return true
	}
	// Strict: each step towards the centre goes further, each step away
	// comes back.
	for i := 0; i < b; i++ {
		if !beyond(price(w[i+1]), price(w[i])) {
			return false
		}
	}
	for i := b; i < len(w)-1; i++ {
		if !beyond(price(w[i]), price(w[i+1])) {
			return false
		}
	}
	return true
}

func (d *Detector) id(t Type, at time.Time) string {
	h := sha256.Sum256([]byte(d.key + "|" + d.hash + "|" + string(t) + "|" + at.UTC().Format(time.RFC3339Nano)))
	return hex.EncodeToString(h[:12])
}

// Detect runs a whole series through a new detector.
func Detect(cfg Config, key string, cs []candle.Candle) ([]Swing, error) {
	d, err := New(cfg, key)
	if err != nil {
		return nil, err
	}
	var all []Swing
	for _, c := range cs {
		s, err := d.Push(c)
		if err != nil {
			return nil, err
		}
		all = append(all, s...)
	}
	return all, nil
}
