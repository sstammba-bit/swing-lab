// Package strategy defines the strategy plug-in interface (§12) and its
// registry. A strategy sees one closed candle at a time together with what
// is known at that moment (past candles, confirmed swings, its own past
// signals) and may emit signals. It never sees a connector, and a new
// strategy is a new package calling Register — nothing else changes
// (criterion 17).
package strategy

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"swing-lab/internal/candle"
	"swing-lab/internal/schema"
	"swing-lab/internal/swing"
)

// SwingRef is a swing as recorded in a signal (§15).
type SwingRef struct {
	ID          string    `json:"id"`
	Type        string    `json:"type"`
	Price       float64   `json:"price"`
	SwingTime   time.Time `json:"swing_time"`
	ConfirmTime time.Time `json:"confirm_time"`
	CentreIndex int       `json:"centre_index"`
}

func Ref(s swing.Swing) SwingRef {
	return SwingRef{ID: s.ID, Type: string(s.Type), Price: s.Price, SwingTime: s.SwingTime, ConfirmTime: s.ConfirmTime,
		CentreIndex: s.CentreIndex}
}

// Signal carries everything §15 asks for.
type Signal struct {
	ID          string        `json:"id"` // deterministic: stream, strategy, params, swings
	Strategy    string        `json:"strategy"`
	Label       string        `json:"label"` // e.g. "Potential bullish restart"
	Type        string        `json:"type"`  // buy | sell
	Instrument  string        `json:"instrument"`
	Interval    string        `json:"interval"`
	Source      string        `json:"source"`
	Time        time.Time     `json:"time"`  // close of the candle on which it became known
	Index       int           `json:"index"` // that candle's position in the stream
	Price       float64       `json:"price"` // that candle's close
	Level       float64       `json:"level"` // breakout level for "break above" entries
	Swings      []SwingRef    `json:"swings"`
	Params      schema.Values `json:"params"`
	Explanation string        `json:"explanation"`
}

// History is what is known when a candle closes: candles up to and
// including it and the swings confirmed so far (in confirmation order).
type History struct {
	Candles []candle.Candle
	Lows    []swing.Swing
	Highs   []swing.Swing
}

// Strategy reacts to one closed candle.
type Strategy interface {
	OnCandle(c candle.Candle, index int, confirmed []swing.Swing, h *History) []Signal
}

// Meta describes the candle stream a strategy runs on.
type Meta struct {
	Key        string // stream key (source/instrument/interval)
	Instrument string
	Interval   string
	Source     string
	Loc        *time.Location // for times in explanations (nil = UTC)
}

// Fmt formats a time for explanations in the stream's timezone.
func (m Meta) Fmt(t time.Time) string {
	loc := m.Loc
	if loc == nil {
		loc = time.UTC
	}
	t = t.In(loc)
	if t.Hour() == 0 && t.Minute() == 0 && t.Second() == 0 {
		return t.Format("2006-01-02")
	}
	return t.Format("2006-01-02 15:04")
}

// Factory is a registered strategy type.
type Factory struct {
	Name        string
	Label       string
	Description string
	Params      []schema.Field
	New         func(p schema.Values, m Meta) (Strategy, error)
}

var registry = map[string]Factory{}

func Register(f Factory) {
	if _, dup := registry[f.Name]; dup {
		panic("strategy registered twice: " + f.Name)
	}
	registry[f.Name] = f
}

func Get(name string) (Factory, bool) { f, ok := registry[name]; return f, ok }

func All() []Factory {
	var out []Factory
	for _, f := range registry {
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Build creates a strategy with its parameters completed by defaults; the
// returned values are what gets stored with a run.
func Build(name string, p schema.Values, m Meta) (Strategy, schema.Values, error) {
	f, ok := Get(name)
	if !ok {
		return nil, nil, fmt.Errorf("unknown strategy %q", name)
	}
	vals := schema.WithDefaults(f.Params, schema.Pick(f.Params, p))
	s, err := f.New(vals, m)
	return s, vals, err
}

// ID makes a deterministic signal id.
func ID(m Meta, strategy string, params schema.Values, parts ...string) string {
	b, _ := json.Marshal(params) // map keys are sorted
	h := sha256.New()
	fmt.Fprintf(h, "%s|%s|%s", m.Key, strategy, b)
	for _, p := range parts {
		fmt.Fprintf(h, "|%s", p)
	}
	return hex.EncodeToString(h.Sum(nil)[:12])
}
