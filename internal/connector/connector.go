// Package connector defines what a data connector is and keeps the
// registry of installed connector types (requirements §4, §5, §9).
//
// A connector is a package that calls Register in its init function and is
// imported (for its side effect) by main. Nothing else in swing-lab names a
// connector type: the UI renders forms from Settings, offers actions from
// Capabilities, and everything downstream only sees common candles.
package connector

import (
	"context"
	"sort"
	"strconv"
	"time"

	"swing-lab/internal/schema"
	"swing-lab/internal/tabular"
)

// Capabilities are what a connector type supports (§5). The UI only offers
// what is declared here.
type Capabilities struct {
	InstrumentSearch   bool
	History            bool // historical data for a period
	CompleteLoad       bool // a complete dataset in one go
	Incremental        bool // only records after the previous import
	Live               bool // live subscription
	Updates            bool // forming-candle updates
	CloseNotifications bool
	Volume             bool
	Replay             bool
	Reconnect          bool
	MissingData        bool // can re-fetch missing candles
	Upload             bool // reads a file the user uploads
	AssetTypes         []string
	Intervals          []string // nil = any interval the source has
}

// Connector is a connector type.
type Connector interface {
	Type() string
	Label() string
	Description() string
	Capabilities() Capabilities
	// Settings are the fields of a saved configuration of this type.
	Settings() []schema.Field
}

// Config is a saved configuration as a connector sees it.
type Config struct {
	ID       int64
	Name     string
	Settings schema.Values
	Secret   string // decrypted; empty if none
}

// SourceID identifies where candles came from, e.g. "file:3" or "postgres:5".
func (c Config) SourceID(typ string) string {
	return typ + ":" + strconv.FormatInt(c.ID, 10)
}

// File is an uploaded file.
type File struct {
	Name string
	Data []byte
}

// LoadInput narrows a load. Instrument filtering may be done by the
// connector (e.g. in SQL); the importer filters again anyway.
type LoadInput struct {
	File       *File
	Instrument string
}

// Preview is a sample of the raw source data, before mapping.
type Preview struct {
	Table  *tabular.Table
	Sheets []string // workbook sheets, if any
	Sheet  string
	Total  int // total rows, -1 if unknown
	Note   string
}

// Loaded is a complete parsed load, ready for validation.
type Loaded struct {
	Mapping tabular.Mapping
	Parsed  *tabular.Result
}

// Loader is a connector that loads historical candles from a table-like
// source (files, databases).
type Loader interface {
	Connector
	// Test checks the configuration (and the connection, if any) and
	// returns a short description of what it found.
	Test(ctx context.Context, cfg Config, in LoadInput) (string, error)
	Preview(ctx context.Context, cfg Config, in LoadInput, rows int) (*Preview, error)
	Load(ctx context.Context, cfg Config, in LoadInput) (*Loaded, error)
}

var registry = map[string]Connector{}

// Register installs a connector type; call it from an init function.
func Register(c Connector) {
	if _, dup := registry[c.Type()]; dup {
		panic("connector type registered twice: " + c.Type())
	}
	registry[c.Type()] = c
}

func Get(typ string) (Connector, bool) {
	c, ok := registry[typ]
	return c, ok
}

// All lists the installed connector types by label.
func All() []Connector {
	out := make([]Connector, 0, len(registry))
	for _, c := range registry {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Label() < out[j].Label() })
	return out
}

// DefaultTimeout bounds one load or preview.
const DefaultTimeout = 5 * time.Minute
