// Package importer runs an import for any Loader connector: load, filter,
// validate (Check, which writes nothing) and then save the candles as
// datasets in one transaction (Save). Save repeats the whole check, so
// what gets stored is exactly what passed validation.
package importer

import (
	"context"
	"errors"
	"fmt"
	"time"

	"swing-lab/internal/candle"
	"swing-lab/internal/connector"
	"swing-lab/internal/schema"
	"swing-lab/internal/store"
	"swing-lab/internal/tabular"
	"swing-lab/internal/validate"
)

// Request is one import.
type Request struct {
	Config   *store.ConnectorConfig
	Settings schema.Values // effective settings (saved ones, possibly overridden on the import page)
	UploadID int64         // file connectors
	// Optional filters.
	Instrument string
	From, To   string // YYYY-MM-DD, inclusive, in the source timezone
	// AppendTo, if set, adds only candles after the dataset's last one.
	AppendTo int64
	Name     string // dataset name; empty = generated
}

// Params is what gets logged with the import.
func (r Request) Params() map[string]any {
	return map[string]any{"connector": r.Config.Name, "connector_type": r.Config.Type, "settings": r.Settings,
		"upload_id": r.UploadID, "instrument": r.Instrument, "from": r.From, "to": r.To, "append_to": r.AppendTo}
}

type Result struct {
	Report   *validate.Report
	Mapping  tabular.Mapping
	Filtered int // records outside the instrument/date filters
	FileName string
	Append   *store.Dataset
}

func loader(c *store.ConnectorConfig) (connector.Loader, error) {
	conn, ok := connector.Get(c.Type)
	if !ok {
		return nil, fmt.Errorf("connector type %q is not installed", c.Type)
	}
	l, ok := conn.(connector.Loader)
	if !ok || !conn.Capabilities().CompleteLoad {
		return nil, fmt.Errorf("%s connectors can't load datasets", conn.Label())
	}
	if !c.Enabled {
		return nil, fmt.Errorf("connector configuration %q is disabled", c.Name)
	}
	return l, nil
}

// Input builds the connector's view of a request (decrypted secret,
// uploaded file).
func Input(ctx context.Context, st *store.Store, req Request) (connector.Config, connector.LoadInput, string, error) {
	cfg := connector.Config{ID: req.Config.ID, Name: req.Config.Name, Settings: req.Settings}
	if req.Config.HasSecret {
		s, err := st.ConnectorSecret(ctx, req.Config.ID)
		if err != nil {
			return cfg, connector.LoadInput{}, "", err
		}
		cfg.Secret = s
	}
	in := connector.LoadInput{Instrument: req.Instrument}
	name := ""
	if req.UploadID != 0 {
		up, err := st.Upload(ctx, req.UploadID)
		if err != nil {
			return cfg, in, "", err
		}
		in.File = &connector.File{Name: up.Filename, Data: up.Content}
		name = up.Filename
	}
	return cfg, in, name, nil
}

// Check loads and validates without writing anything.
func Check(ctx context.Context, st *store.Store, req Request) (*Result, error) {
	l, err := loader(req.Config)
	if err != nil {
		return nil, err
	}
	cfg, in, fileName, err := Input(ctx, st, req)
	if err != nil {
		return nil, err
	}
	if l.Capabilities().Upload && in.File == nil {
		return nil, errors.New("upload a file first")
	}
	res := &Result{FileName: fileName}
	opt := validate.Options{Source: cfg.SourceID(req.Config.Type)}
	if req.AppendTo != 0 {
		if !l.Capabilities().Incremental {
			return nil, fmt.Errorf("%s connectors can't append to a dataset", l.Label())
		}
		d, err := st.Dataset(ctx, req.AppendTo)
		if err != nil {
			return nil, err
		}
		if d.ConnectorConfigID == nil || *d.ConnectorConfigID != req.Config.ID {
			return nil, fmt.Errorf("dataset %q was not imported with %q", d.Name, req.Config.Name)
		}
		res.Append = d
		in.Instrument = d.Instrument
		req.Instrument = d.Instrument
		opt.After = map[string]time.Time{}
		if d.LastStart != nil {
			opt.After[d.Instrument] = *d.LastStart
		}
	}
	ctx, cancel := context.WithTimeout(ctx, connector.DefaultTimeout)
	defer cancel()
	loaded, err := l.Load(ctx, cfg, in)
	if err != nil {
		return nil, err
	}
	m := loaded.Mapping
	if res.Append != nil && m.Interval != res.Append.Interval {
		return nil, fmt.Errorf("dataset %q has %s candles, the settings say %s", res.Append.Name, res.Append.Interval, m.Interval)
	}
	res.Mapping = m
	if res.Filtered, err = filter(loaded.Parsed, m, req); err != nil {
		return nil, err
	}
	res.Report = validate.Run(m, loaded.Parsed, opt)
	return res, nil
}

// filter drops records outside the instrument and date filters (dates in
// the source timezone, both inclusive).
func filter(p *tabular.Result, m tabular.Mapping, req Request) (int, error) {
	var from, to time.Time
	var err error
	if req.From != "" {
		if from, err = time.ParseInLocation("2006-01-02", req.From, m.Loc); err != nil {
			return 0, fmt.Errorf("from date %q: use YYYY-MM-DD", req.From)
		}
	}
	if req.To != "" {
		if to, err = time.ParseInLocation("2006-01-02", req.To, m.Loc); err != nil {
			return 0, fmt.Errorf("to date %q: use YYYY-MM-DD", req.To)
		}
		to = to.AddDate(0, 0, 1)
	}
	if !from.IsZero() && !to.IsZero() && !from.Before(to) {
		return 0, errors.New("the from date is after the to date")
	}
	kept := p.Records[:0]
	n := 0
	for _, r := range p.Records {
		if (req.Instrument != "" && r.Instrument != req.Instrument) ||
			(!from.IsZero() && r.Start.Before(from)) || (!to.IsZero() && !r.Start.Before(to)) {
			n++
			continue
		}
		kept = append(kept, r)
	}
	p.Records = kept
	// Row problems outside the filter don't matter; inside we can't tell
	// (an unreadable timestamp may be in range), so they stay.
	return n, nil
}

// Save re-runs the check and stores the result. It returns the dataset ids.
func Save(ctx context.Context, st *store.Store, req Request, user string) ([]int64, *Result, error) {
	res, err := Check(ctx, st, req)
	if err != nil {
		return nil, nil, err
	}
	if !res.Report.OK() {
		return nil, res, errors.New("the data has errors (FAIL in the report); nothing was saved")
	}
	if res.Report.Candles() == 0 {
		return nil, res, errors.New("no new candles to save")
	}
	log := store.ImportRecord{Params: req.Params(), Report: res.Report}
	if res.Append != nil {
		err := st.AppendCandles(ctx, res.Append.ID, res.Report.Series[0].Candles, log, user)
		return []int64{res.Append.ID}, res, err
	}
	var sets []store.NewDataset
	var cs [][]candle.Candle
	for _, s := range res.Report.Series {
		name := req.Name
		if name == "" {
			name = fmt.Sprintf("%s %s", s.Instrument, res.Mapping.Interval)
		} else if len(res.Report.Series) > 1 {
			name = req.Name + " " + s.Instrument
		}
		sets = append(sets, store.NewDataset{Name: name, ConnectorConfigID: req.Config.ID,
			SourceID: connector.Config{ID: req.Config.ID}.SourceID(req.Config.Type), SourceName: req.Config.Name,
			AssetType: res.Mapping.AssetType, SourceTZ: res.Mapping.TZ})
		cs = append(cs, s.Candles)
	}
	ids, err := st.CreateDatasets(ctx, sets, cs, log, user)
	return ids, res, err
}
