// Package ui is the server-rendered interface behind the Remote Access
// Gate: connector configurations, imports with preview and validation
// report, and datasets. Forms are built from connector schemas, so a new
// connector type needs no change here.
package ui

import (
	"bytes"
	"context"
	"embed"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"swing-lab/internal/candle"
	"swing-lab/internal/connector"
	"swing-lab/internal/connector/file"
	"swing-lab/internal/importer"
	"swing-lab/internal/schema"
	"swing-lab/internal/store"
	"swing-lab/internal/user"
	"swing-lab/internal/validate"
)

//go:embed templates/*.html
var templateFS embed.FS

//go:embed static/*
var staticFS embed.FS

type UI struct {
	st    *store.Store
	pages map[string]*template.Template
}

var funcs = template.FuncMap{
	"ts": func(t any) string {
		switch x := t.(type) {
		case time.Time:
			return fmtTime(x)
		case *time.Time:
			if x == nil {
				return "—"
			}
			return fmtTime(*x)
		}
		return ""
	},
	"num": func(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) },
	"vol": func(p *float64) string {
		if p == nil {
			return "—"
		}
		return strconv.FormatFloat(*p, 'f', -1, 64)
	},
	"add": func(a, b int) int { return a + b },
	// tz formats a time in a dataset's source timezone (date only at local midnight).
	"tz": func(t any, zone string) string {
		var x time.Time
		switch v := t.(type) {
		case time.Time:
			x = v
		case *time.Time:
			if v == nil {
				return "—"
			}
			x = *v
		default:
			return ""
		}
		loc, err := time.LoadLocation(zone)
		if err != nil {
			loc = time.UTC
		}
		x = x.In(loc)
		if x.Hour() == 0 && x.Minute() == 0 && x.Second() == 0 {
			return x.Format("2006-01-02")
		}
		return x.Format("2006-01-02 15:04")
	},
	// param bundles what the "param" template needs; inputs are named <prefix><field>.
	"param": func(f schema.Field, prefix string, v schema.Values) map[string]any {
		val := v.Get(f.Name)
		if val == "" {
			val = f.Default
		}
		return map[string]any{"F": f, "Name": prefix + f.Name, "Value": val}
	},
	"money": func(x float64) string { return strconv.FormatFloat(x, 'f', 2, 64) },
	"pct":   func(x float64) string { return strconv.FormatFloat(x, 'f', 2, 64) + "%" },
	"neg":   func(x float64) bool { return x < 0 },
	// candleOf names the candle that ends at t (a swing's confirming candle).
	"candleOf": func(t time.Time, iv candle.Interval, zone string) string {
		loc, err := time.LoadLocation(zone)
		if err != nil {
			loc = time.UTC
		}
		s := iv.Prev(t, loc).In(loc)
		if s.Hour() == 0 && s.Minute() == 0 && s.Second() == 0 {
			return s.Format("2006-01-02")
		}
		return s.Format("2006-01-02 15:04")
	},
	"json":   func(v any) string { b, _ := json.Marshal(v); return string(b) },
	"lower":  strings.ToLower,
	"status": func(s validate.Status) string { return strings.ToLower(string(s)) },
	// field bundles what the "field" template needs.
	"field": func(f schema.Field, v schema.Values, header []string, hasSecret bool) map[string]any {
		return map[string]any{"F": f, "Value": v.Get(f.Name), "Header": header, "HasSecret": hasSecret}
	},
	"groups": groups,
	"hint":   hint,
	"tip":    tip,
	"howto":  helpFor,
	"caps":   capList,
	"dict": func(kv ...any) map[string]any {
		m := map[string]any{}
		for i := 0; i+1 < len(kv); i += 2 {
			m[kv[i].(string)] = kv[i+1]
		}
		return m
	},
	"inList": func(v string, list []string) bool {
		for _, s := range list {
			if strings.EqualFold(s, v) {
				return true
			}
		}
		return false
	},
	// ends keeps the first and last five candles for a preview.
	"ends": func(cs []candle.Candle) []candle.Candle {
		if len(cs) <= 10 {
			return cs
		}
		return append(append([]candle.Candle{}, cs[:5]...), cs[len(cs)-5:]...)
	},
}

func New(st *store.Store) *UI {
	pages := map[string]*template.Template{}
	for _, name := range []string{"home", "connectors", "connector", "import", "dataset", "run", "chart", "configs", "help"} {
		pages[name] = template.Must(template.New("layout").Funcs(funcs).ParseFS(templateFS,
			"templates/layout.html", "templates/fields.html", "templates/"+name+".html"))
	}
	return &UI{st: st, pages: pages}
}

func (u *UI) Register(mux *http.ServeMux) {
	static, _ := fs.Sub(staticFS, "static")
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(static)))
	mux.HandleFunc("GET /{$}", u.home)
	mux.HandleFunc("GET /ui/connectors", u.connectors)
	mux.HandleFunc("GET /ui/connectors/new", u.newConnector)
	mux.HandleFunc("POST /ui/connectors/new", u.saveConnector)
	mux.HandleFunc("GET /ui/connectors/{id}", u.connector)
	mux.HandleFunc("POST /ui/connectors/{id}", u.saveConnector)
	mux.HandleFunc("POST /ui/connectors/{id}/test", u.testConnector)
	mux.HandleFunc("POST /ui/connectors/{id}/enabled", u.setEnabled)
	mux.HandleFunc("POST /ui/connectors/{id}/activate", u.activate)
	mux.HandleFunc("POST /ui/connectors/{id}/delete", u.deleteConnector)
	mux.HandleFunc("GET /ui/connectors/{id}/import", u.importPage)
	mux.HandleFunc("POST /ui/connectors/{id}/upload", u.upload)
	mux.HandleFunc("POST /ui/connectors/{id}/check", u.check)
	mux.HandleFunc("POST /ui/connectors/{id}/save", u.save)
	mux.HandleFunc("GET /ui/datasets/{id}", u.dataset)
	mux.HandleFunc("GET /ui/datasets/{id}/candles.csv", u.exportCandles)
	mux.HandleFunc("POST /ui/datasets/{id}/delete", u.deleteDataset)
	mux.HandleFunc("POST /ui/datasets/{id}/sharing", u.setSharing)
	mux.HandleFunc("POST /ui/datasets/{id}/analyse", u.analyse)
	mux.HandleFunc("GET /ui/datasets/{id}/chart", u.chartDataset)
	mux.HandleFunc("GET /ui/datasets/{id}/candles.json", u.candlesJSON)
	mux.HandleFunc("GET /ui/runs/{id}", u.run)
	mux.HandleFunc("GET /ui/runs/{id}/chart", u.chartRun)
	mux.HandleFunc("GET /ui/runs/{id}/swings.json", u.swingsJSON)
	mux.HandleFunc("GET /ui/runs/{id}/swings.csv", u.exportSwings)
	mux.HandleFunc("POST /ui/runs/{id}/delete", u.deleteRun)
	mux.HandleFunc("GET /ui/runs/{id}/events.json", u.eventsJSON)
	mux.HandleFunc("GET /ui/runs/{id}/signals.csv", u.exportSignals)
	mux.HandleFunc("GET /ui/runs/{id}/trades.csv", u.exportTrades)
	mux.HandleFunc("GET /ui/runs/{id}/run.json", u.exportJSON)
	mux.HandleFunc("GET /ui/runs/{id}/run.xlsx", u.exportXLSX)
	mux.HandleFunc("GET /ui/configs", u.configs)
	mux.HandleFunc("GET /ui/help", u.help)
	mux.HandleFunc("POST /ui/configs/{id}/delete", u.deleteConfig)
}

// RejectCrossSite blocks form POSTs from other sites: the UI is protected by
// a login cookie (the Gate), so a foreign page could otherwise submit
// changes. (Copied from market-history.)
func RejectCrossSite(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
				http.Error(w, "cross-site request rejected", http.StatusForbidden)
				return
			}
			if origin := r.Header.Get("Origin"); origin != "" {
				if o, err := url.Parse(origin); err != nil || o.Host != r.Host {
					http.Error(w, "cross-origin request rejected", http.StatusForbidden)
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (u *UI) render(w http.ResponseWriter, r *http.Request, page string, data map[string]any) {
	data["User"] = user.Name(r.Context())
	data["HelpKey"] = page // the help section of this page
	if _, ok := data["OK"]; !ok {
		data["OK"] = r.URL.Query().Get("ok")
	}
	if _, ok := data["Err"]; !ok {
		data["Err"] = r.URL.Query().Get("err")
	}
	var buf bytes.Buffer
	if err := u.pages[page].ExecuteTemplate(&buf, "layout", data); err != nil {
		log.Printf("render %s: %v", page, err)
		http.Error(w, "page error: "+err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(buf.Bytes())
}

func (u *UI) fail(w http.ResponseWriter, err error) {
	status := http.StatusBadRequest
	if errors.Is(err, store.ErrNotFound) {
		status = http.StatusNotFound
	}
	http.Error(w, err.Error(), status)
}

// back redirects to a page with a flash message (?ok= or ?err=).
func back(w http.ResponseWriter, r *http.Request, to string, okMsg string, err error) {
	q := url.Values{}
	if err != nil {
		q.Set("err", err.Error())
	} else if okMsg != "" {
		q.Set("ok", okMsg)
	}
	sep := "?"
	if strings.Contains(to, "?") {
		sep = "&"
	}
	http.Redirect(w, r, to+sep+q.Encode(), http.StatusSeeOther)
}

// me is the requesting user.
func me(r *http.Request) string { return user.Name(r.Context()) }

// notFound hides what a user may not see (TASK-005): private datasets of
// others, other users' connector configurations and uploads.
func notFound(what string, id int64) error {
	return fmt.Errorf("%s %d: %w", what, id, store.ErrNotFound)
}

// loadDataset reads the {id} dataset if the user may see it.
func (u *UI) loadDataset(w http.ResponseWriter, r *http.Request) (*store.Dataset, bool) {
	id, err := pathID(r)
	if err != nil {
		u.fail(w, err)
		return nil, false
	}
	d, err := u.st.Dataset(r.Context(), id)
	if err == nil && !d.VisibleTo(me(r)) {
		err = notFound("dataset", id)
	}
	if err != nil {
		u.fail(w, err)
		return nil, false
	}
	return d, true
}

func pathID(r *http.Request) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("bad id %q: %w", r.PathValue("id"), store.ErrNotFound)
	}
	return id, nil
}

// ---- home ----

func (u *UI) home(w http.ResponseWriter, r *http.Request) {
	ds, err := u.st.Datasets(r.Context(), me(r))
	if err != nil {
		u.fail(w, err)
		return
	}
	cfgs, err := u.st.ConnectorConfigs(r.Context(), me(r))
	if err != nil {
		u.fail(w, err)
		return
	}
	var active *store.ConnectorConfig
	var enabled []*store.ConnectorConfig
	for _, c := range cfgs {
		if c.Active {
			active = c
		}
		if c.Enabled {
			enabled = append(enabled, c)
		}
	}
	u.render(w, r, "home", map[string]any{"Datasets": ds, "Active": active, "Enabled": enabled})
}

// ---- connectors ----

type typeInfo struct {
	Type, Label, Description string
	Caps                     []string
}

func types() []typeInfo {
	var out []typeInfo
	for _, c := range connector.All() {
		out = append(out, typeInfo{c.Type(), c.Label(), c.Description(), capList(c.Capabilities())})
	}
	return out
}

// capList names the declared capabilities (§5).
func capList(c connector.Capabilities) []string {
	var out []string
	add := func(ok bool, s string) {
		if ok {
			out = append(out, s)
		}
	}
	add(c.InstrumentSearch, "instrument search")
	add(c.History, "historical data")
	add(c.CompleteLoad, "complete dataset")
	add(c.Incremental, "new records since last import")
	add(c.Live, "live subscription")
	add(c.Updates, "candle updates")
	add(c.CloseNotifications, "candle-close notifications")
	add(c.Volume, "volume")
	add(c.Replay, "replay")
	add(c.Reconnect, "reconnection")
	add(c.MissingData, "missing-data retrieval")
	add(c.Upload, "file upload")
	if len(c.AssetTypes) > 0 {
		out = append(out, "asset types: "+strings.Join(c.AssetTypes, ", "))
	}
	if len(c.Intervals) > 0 {
		out = append(out, "intervals: "+strings.Join(c.Intervals, ", "))
	}
	return out
}

func (u *UI) connectors(w http.ResponseWriter, r *http.Request) {
	cfgs, err := u.st.ConnectorConfigs(r.Context(), me(r))
	if err != nil {
		u.fail(w, err)
		return
	}
	labels := map[string]string{}
	for _, t := range types() {
		labels[t.Type] = t.Label
	}
	u.render(w, r, "connectors", map[string]any{"Configs": cfgs, "Types": types(), "Labels": labels})
}

type group struct {
	Name   string
	Fields []schema.Field
}

func groups(fields []schema.Field) []group {
	var out []group
	for _, f := range fields {
		if len(out) == 0 || out[len(out)-1].Name != f.Group {
			out = append(out, group{Name: f.Group})
		}
		out[len(out)-1].Fields = append(out[len(out)-1].Fields, f)
	}
	return out
}

func (u *UI) newConnector(w http.ResponseWriter, r *http.Request) {
	c, ok := connector.Get(r.URL.Query().Get("type"))
	if !ok {
		back(w, r, "/ui/connectors", "", errors.New("choose a connector type"))
		return
	}
	cfg := &store.ConnectorConfig{Type: c.Type(), Enabled: true, Settings: schema.WithDefaults(c.Settings(), nil)}
	u.render(w, r, "connector", map[string]any{"C": cfg, "Conn": c, "Fields": c.Settings(), "New": true,
		"Settings": cfg.Settings, "Caps": capList(c.Capabilities())})
}

func (u *UI) connector(w http.ResponseWriter, r *http.Request) {
	cfg, c, ok := u.loadConfig(w, r)
	if !ok {
		return
	}
	u.render(w, r, "connector", map[string]any{"C": cfg, "Conn": c, "Fields": c.Settings(),
		"Settings": schema.WithDefaults(c.Settings(), cfg.Settings), "Caps": capList(c.Capabilities())})
}

// formSettings reads the s_<name> inputs of a settings form.
func formSettings(r *http.Request, fields []schema.Field) (schema.Values, string) {
	v := schema.Values{}
	for _, f := range fields {
		v[f.Name] = r.FormValue("s_" + f.Name)
	}
	secret := ""
	for _, f := range fields {
		if f.Kind == schema.Secret {
			secret = strings.TrimSpace(r.FormValue("s_" + f.Name))
		}
	}
	return schema.Pick(fields, v), secret
}

func (u *UI) saveConnector(w http.ResponseWriter, r *http.Request) {
	cfg := &store.ConnectorConfig{}
	if r.PathValue("id") != "" {
		id, err := pathID(r)
		if err != nil {
			u.fail(w, err)
			return
		}
		if cfg, err = u.st.ConnectorConfig(r.Context(), id); err == nil && cfg.CreatedBy != me(r) {
			err = notFound("connector configuration", id)
		}
		if err != nil {
			u.fail(w, err)
			return
		}
	} else {
		cfg.Type = r.FormValue("type")
	}
	c, ok := connector.Get(cfg.Type)
	if !ok {
		back(w, r, "/ui/connectors", "", fmt.Errorf("unknown connector type %q", cfg.Type))
		return
	}
	cfg.Name = r.FormValue("name")
	var secret string
	cfg.Settings, secret = formSettings(r, c.Settings())
	for _, f := range c.Settings() {
		if f.Kind == schema.Secret && f.Required && secret == "" && !cfg.HasSecret {
			u.render(w, r, "connector", map[string]any{"C": cfg, "Conn": c, "Fields": c.Settings(), "New": cfg.ID == 0,
				"Settings": cfg.Settings, "Err": f.Label + " is required"})
			return
		}
	}
	if err := u.st.SaveConnectorConfig(r.Context(), cfg, secret, user.Name(r.Context())); err != nil {
		u.render(w, r, "connector", map[string]any{"C": cfg, "Conn": c, "Fields": c.Settings(), "New": cfg.ID == 0,
			"Settings": cfg.Settings, "Err": err.Error()})
		return
	}
	back(w, r, "/ui/connectors/"+strconv.FormatInt(cfg.ID, 10), "Saved.", nil)
}

func (u *UI) loadConfig(w http.ResponseWriter, r *http.Request) (*store.ConnectorConfig, connector.Connector, bool) {
	id, err := pathID(r)
	if err != nil {
		u.fail(w, err)
		return nil, nil, false
	}
	cfg, err := u.st.ConnectorConfig(r.Context(), id)
	if err == nil && cfg.CreatedBy != me(r) {
		err = notFound("connector configuration", id)
	}
	if err != nil {
		u.fail(w, err)
		return nil, nil, false
	}
	c, ok := connector.Get(cfg.Type)
	if !ok {
		u.fail(w, fmt.Errorf("connector type %q is not installed", cfg.Type))
		return nil, nil, false
	}
	return cfg, c, true
}

func (u *UI) testConnector(w http.ResponseWriter, r *http.Request) {
	cfg, c, ok := u.loadConfig(w, r)
	if !ok {
		return
	}
	to := "/ui/connectors/" + strconv.FormatInt(cfg.ID, 10)
	l, isLoader := c.(connector.Loader)
	if !isLoader {
		back(w, r, to, "", errors.New("this connector type has no test yet"))
		return
	}
	in, _, _, err := importer.Input(r.Context(), u.st, importer.Request{Config: cfg, Settings: cfg.Settings})
	if err != nil {
		back(w, r, to, "", err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	msg, err := l.Test(ctx, in, connector.LoadInput{})
	if err != nil {
		back(w, r, to, "", fmt.Errorf("test failed: %w", err))
		return
	}
	back(w, r, to, "Test OK — "+msg, nil)
}

func (u *UI) setEnabled(w http.ResponseWriter, r *http.Request) {
	cfg, _, ok := u.loadConfig(w, r)
	if !ok {
		return
	}
	on := r.FormValue("enabled") == "1"
	msg := "Disabled."
	if on {
		msg = "Enabled."
	}
	back(w, r, "/ui/connectors", msg, u.st.SetConnectorEnabled(r.Context(), cfg.ID, on))
}

func (u *UI) activate(w http.ResponseWriter, r *http.Request) {
	cfg, _, ok := u.loadConfig(w, r)
	if !ok {
		return
	}
	back(w, r, "/ui/connectors", "Active connector changed.", u.st.SetActive(r.Context(), cfg.ID, me(r)))
}

func (u *UI) deleteConnector(w http.ResponseWriter, r *http.Request) {
	cfg, _, ok := u.loadConfig(w, r)
	if !ok {
		return
	}
	id := cfg.ID
	if r.FormValue("confirm") != "yes" {
		back(w, r, "/ui/connectors/"+r.PathValue("id"), "", errors.New("tick the confirmation box to delete"))
		return
	}
	if err := u.st.DeleteConnectorConfig(r.Context(), id); err != nil {
		back(w, r, "/ui/connectors/"+r.PathValue("id"), "", err)
		return
	}
	back(w, r, "/ui/connectors", "Configuration deleted.", nil)
}

// ---- import ----

// importRequest reads the import form: settings overrides (s_*), the
// upload and the load parameters.
func importRequest(r *http.Request, cfg *store.ConnectorConfig, c connector.Connector) importer.Request {
	req := importer.Request{Config: cfg, Settings: schema.WithDefaults(c.Settings(), cfg.Settings)}
	if r.FormValue("overrides") == "1" {
		over, _ := formSettings(r, c.Settings())
		req.Settings = schema.WithDefaults(c.Settings(), over)
	}
	req.UploadID, _ = strconv.ParseInt(r.FormValue("upload"), 10, 64)
	req.Instrument = strings.TrimSpace(r.FormValue("instrument"))
	req.From = strings.TrimSpace(r.FormValue("from"))
	req.To = strings.TrimSpace(r.FormValue("to"))
	req.AppendTo, _ = strconv.ParseInt(r.FormValue("append_to"), 10, 64)
	req.Name = strings.TrimSpace(r.FormValue("dataset_name"))
	return req
}

// ownImport checks that the upload and the dataset to add to belong to
// the user (only a dataset's owner imports into it).
func (u *UI) ownImport(r *http.Request, req importer.Request) error {
	if req.UploadID != 0 {
		up, err := u.st.Upload(r.Context(), req.UploadID)
		if err != nil {
			return err
		}
		if up.CreatedBy != me(r) {
			return notFound("upload", req.UploadID)
		}
	}
	if req.AppendTo != 0 {
		d, err := u.st.Dataset(r.Context(), req.AppendTo)
		if err == nil && d.CreatedBy != me(r) {
			err = errors.New("only the dataset's owner can add data to it")
		}
		return err
	}
	return nil
}

func (u *UI) importPage(w http.ResponseWriter, r *http.Request) {
	cfg, c, ok := u.loadConfig(w, r)
	if !ok {
		return
	}
	req := importRequest(r, cfg, c)
	if err := u.ownImport(r, req); err != nil {
		u.fail(w, err)
		return
	}
	u.renderImport(w, r, cfg, c, req, nil, nil)
}

func (u *UI) renderImport(w http.ResponseWriter, r *http.Request, cfg *store.ConnectorConfig, c connector.Connector,
	req importer.Request, res *importer.Result, actionErr error) {
	data := map[string]any{"C": cfg, "Conn": c, "Fields": c.Settings(), "Req": req, "Settings": req.Settings,
		"Caps": c.Capabilities(), "Result": res}
	if actionErr != nil {
		data["ActionErr"] = actionErr.Error()
	}
	l, isLoader := c.(connector.Loader)
	if !isLoader || !c.Capabilities().CompleteLoad {
		data["Err"] = c.Label() + " connectors can't import datasets"
		u.render(w, r, "import", data)
		return
	}
	if !cfg.Enabled {
		data["Err"] = "This configuration is disabled; enable it on the Connectors page to import."
	}
	if req.UploadID != 0 {
		if up, err := u.st.Upload(r.Context(), req.UploadID); err == nil {
			data["FileName"] = up.Filename
		}
	}
	if c.Capabilities().Incremental {
		ds, err := u.st.DatasetsFor(r.Context(), cfg.ID, me(r))
		if err != nil {
			u.fail(w, err)
			return
		}
		data["AppendTargets"] = ds
	}
	// Raw preview of the source, when there is something to read.
	if !c.Capabilities().Upload || req.UploadID != 0 {
		in, lin, _, err := importer.Input(r.Context(), u.st, req)
		var p *connector.Preview
		if err == nil {
			ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
			lin.Instrument = req.Instrument
			p, err = l.Preview(ctx, in, lin, 15)
			cancel()
		}
		if err != nil {
			data["PreviewErr"] = err.Error()
		} else {
			data["Preview"] = p
			data["Header"] = p.Table.Header
		}
	}
	u.render(w, r, "import", data)
}

func (u *UI) upload(w http.ResponseWriter, r *http.Request) {
	cfg, _, ok := u.loadConfig(w, r)
	if !ok {
		return
	}
	to := "/ui/connectors/" + strconv.FormatInt(cfg.ID, 10) + "/import"
	r.Body = http.MaxBytesReader(w, r.Body, file.MaxSize+1<<20)
	f, h, err := r.FormFile("file")
	if err != nil {
		back(w, r, to, "", errors.New("choose a file to upload (max 64 MB)"))
		return
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil {
		back(w, r, to, "", err)
		return
	}
	id, err := u.st.SaveUpload(r.Context(), h.Filename, data, user.Name(r.Context()))
	if err != nil {
		back(w, r, to, "", err)
		return
	}
	http.Redirect(w, r, to+"?upload="+strconv.FormatInt(id, 10), http.StatusSeeOther)
}

// saveOverrides stores the import page's settings in the configuration
// when "remember these settings" is ticked.
func (u *UI) saveOverrides(r *http.Request, cfg *store.ConnectorConfig, req importer.Request) error {
	if r.FormValue("remember") != "1" {
		return nil
	}
	c, _ := connector.Get(cfg.Type)
	cfg.Settings = schema.Pick(c.Settings(), req.Settings)
	return u.st.SaveConnectorConfig(r.Context(), cfg, "", user.Name(r.Context()))
}

func (u *UI) check(w http.ResponseWriter, r *http.Request) {
	cfg, c, ok := u.loadConfig(w, r)
	if !ok {
		return
	}
	req := importRequest(r, cfg, c)
	if err := u.ownImport(r, req); err != nil {
		u.fail(w, err)
		return
	}
	res, err := importer.Check(r.Context(), u.st, req)
	if err == nil {
		err = u.saveOverrides(r, cfg, req)
	}
	u.renderImport(w, r, cfg, c, req, res, err)
}

func (u *UI) save(w http.ResponseWriter, r *http.Request) {
	cfg, c, ok := u.loadConfig(w, r)
	if !ok {
		return
	}
	req := importRequest(r, cfg, c)
	if err := u.ownImport(r, req); err != nil {
		u.fail(w, err)
		return
	}
	ids, res, err := importer.Save(r.Context(), u.st, req, user.Name(r.Context()))
	if err == nil {
		err = u.saveOverrides(r, cfg, req)
	}
	if err != nil {
		u.renderImport(w, r, cfg, c, req, res, err)
		return
	}
	msg := fmt.Sprintf("Saved %d candles.", res.Report.Candles())
	if req.AppendTo != 0 {
		msg = fmt.Sprintf("Added %d candles.", res.Report.Candles())
	} else if len(ids) > 1 {
		msg = fmt.Sprintf("Saved %d datasets (%d candles).", len(ids), res.Report.Candles())
		back(w, r, "/", msg, nil)
		return
	}
	back(w, r, "/ui/datasets/"+strconv.FormatInt(ids[0], 10), msg, nil)
}

// ---- datasets ----

const pageSize = 200

type importView struct {
	*store.Import
	Report validate.Report
}

func (u *UI) dataset(w http.ResponseWriter, r *http.Request) {
	d, ok := u.loadDataset(w, r)
	if !ok {
		return
	}
	imports, err := u.st.Imports(r.Context(), d.ID)
	if err != nil {
		u.fail(w, err)
		return
	}
	var views []importView
	for _, im := range imports {
		v := importView{Import: im}
		json.Unmarshal(im.Report, &v.Report)
		views = append(views, v)
	}
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	pages := (d.Count + pageSize - 1) / pageSize
	if page < 1 {
		page = 1
	}
	if page > pages {
		page = max(pages, 1)
	}
	cs, err := u.st.Candles(r.Context(), d, (page-1)*pageSize, pageSize)
	if err != nil {
		u.fail(w, err)
		return
	}
	data := map[string]any{"D": d, "Imports": views, "Candles": cs, "Page": page, "Pages": pages}
	if err := u.datasetRuns(r, d, data); err != nil {
		u.fail(w, err)
		return
	}
	u.render(w, r, "dataset", data)
}

func (u *UI) exportCandles(w http.ResponseWriter, r *http.Request) {
	d, ok := u.loadDataset(w, r)
	if !ok {
		return
	}
	cs, err := u.st.Candles(r.Context(), d, 0, 0)
	if err != nil {
		u.fail(w, err)
		return
	}
	name := strings.NewReplacer(" ", "_", "/", "-").Replace(fmt.Sprintf("%s_%s_%d", d.Instrument, d.Interval, d.ID))
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`.csv"`)
	cw := csv.NewWriter(w)
	cw.Write([]string{"instrument", "interval", "start_utc", "end_utc", "open", "high", "low", "close", "volume", "source"})
	for _, c := range cs {
		vol := ""
		if c.Volume != nil {
			vol = strconv.FormatFloat(*c.Volume, 'f', -1, 64)
		}
		cw.Write([]string{c.Instrument, string(c.Interval), c.Start.Format(time.RFC3339), c.End.Format(time.RFC3339),
			strconv.FormatFloat(c.Open, 'f', -1, 64), strconv.FormatFloat(c.High, 'f', -1, 64),
			strconv.FormatFloat(c.Low, 'f', -1, 64), strconv.FormatFloat(c.Close, 'f', -1, 64), vol, c.Source})
	}
	cw.Flush()
}

func (u *UI) deleteDataset(w http.ResponseWriter, r *http.Request) {
	d, ok := u.loadDataset(w, r)
	if !ok {
		return
	}
	self := "/ui/datasets/" + r.PathValue("id")
	if d.CreatedBy != me(r) {
		back(w, r, self, "", errors.New("only the dataset's owner ("+d.CreatedBy+") can delete it"))
		return
	}
	if r.FormValue("confirm") != "yes" {
		back(w, r, self, "", errors.New("tick the confirmation box to delete"))
		return
	}
	back(w, r, "/", "Dataset deleted.", u.st.DeleteDataset(r.Context(), d.ID))
}

// setSharing makes a dataset private or visible to all users (owner only).
func (u *UI) setSharing(w http.ResponseWriter, r *http.Request) {
	d, ok := u.loadDataset(w, r)
	if !ok {
		return
	}
	to := r.FormValue("back")
	if to != "/" {
		to = "/ui/datasets/" + strconv.FormatInt(d.ID, 10)
	}
	if d.CreatedBy != me(r) {
		back(w, r, to, "", errors.New("only the dataset's owner ("+d.CreatedBy+") can change its sharing"))
		return
	}
	v := r.FormValue("visibility")
	msg := d.Name + " is now private."
	if v == store.AllUsers {
		msg = d.Name + " is now shared with all users."
	}
	back(w, r, to, msg, u.st.SetVisibility(r.Context(), d.ID, me(r), v))
}

func fmtTime(t time.Time) string {
	t = t.UTC()
	if t.Hour() == 0 && t.Minute() == 0 && t.Second() == 0 {
		return t.Format("2006-01-02")
	}
	return t.Format("2006-01-02 15:04")
}
