package ui_test

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	_ "swing-lab/internal/connector/file"
	_ "swing-lab/internal/connector/pgsource"

	"swing-lab/internal/store"
	"swing-lab/internal/testutil"
	"swing-lab/internal/ui"
	"swing-lab/internal/user"
)

type client struct {
	st   *store.Store
	t    *testing.T
	srv  *httptest.Server
	c    *http.Client
	user string // sent as X-Test-User; empty = the default user
}

// as returns a client acting as another user on the same server.
func (c *client) as(user string) *client {
	cp := *c
	cp.user = user
	return &cp
}

func newClient(t *testing.T) *client {
	st, _ := testutil.Store(t)
	mux := http.NewServeMux()
	ui.New(st).Register(mux)
	users := &user.Resolver{Header: "X-Test-User", Default: testutil.User, Ensure: st.EnsureUser}
	srv := httptest.NewServer(ui.RejectCrossSite(users.Middleware(mux)))
	t.Cleanup(srv.Close)
	return &client{st: st, t: t, srv: srv, c: &http.Client{}}
}

func (c *client) do(req *http.Request) (string, string) {
	c.t.Helper()
	body, loc, status := c.try(req)
	if status >= 400 {
		c.t.Fatalf("%s %s: %d %s", req.Method, req.URL.Path, status, body)
	}
	return body, loc
}

// try sends a request and returns the body, final URL and status.
func (c *client) try(req *http.Request) (string, string, int) {
	c.t.Helper()
	if c.user != "" {
		req.Header.Set("X-Test-User", c.user)
	}
	// Redirects keep the user header.
	cl := *c.c
	cl.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		if c.user != "" {
			r.Header.Set("X-Test-User", c.user)
		}
		return nil
	}
	res, err := cl.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return string(b), res.Request.URL.String(), res.StatusCode
}

func (c *client) get(path string) (string, string) {
	req, _ := http.NewRequest("GET", c.srv.URL+path, nil)
	return c.do(req)
}

func (c *client) post(path string, form url.Values) (string, string) {
	req, _ := http.NewRequest("POST", c.srv.URL+path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return c.do(req)
}

const csvData = `Date;Open;High;Low;Close
02.01.2024;10;12;9;11
03.01.2024;11;13;10;12
04.01.2024;12;14;11;13
05.01.2024;13;15;12;14
`

func TestConnectorUploadCheckSave(t *testing.T) {
	c := newClient(t)
	body, _ := c.get("/ui/connectors")
	if !strings.Contains(body, "Excel / CSV file") || !strings.Contains(body, "Postgres database") {
		t.Fatal("installed types not listed")
	}
	// Create a file connector.
	form := url.Values{"type": {"file"}, "name": {"smi daily"}, "s_col_timestamp": {"Date"}, "s_col_open": {"Open"},
		"s_col_high": {"High"}, "s_col_low": {"Low"}, "s_col_close": {"Close"}, "s_instrument": {"SMI"},
		"s_interval": {"1d"}, "s_time_format": {"dmy_dot"}, "s_header_row": {"1"}}
	body, loc := c.post("/ui/connectors/new", form)
	if !strings.Contains(body, "Saved.") {
		t.Fatalf("not saved: %s", loc)
	}
	id := strings.TrimPrefix(strings.SplitN(loc[len(c.srv.URL):], "?", 2)[0], "/ui/connectors/")

	// Upload.
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", "smi.csv")
	fw.Write([]byte(csvData))
	mw.Close()
	req, _ := http.NewRequest("POST", c.srv.URL+"/ui/connectors/"+id+"/upload", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	body, loc = c.do(req)
	if !strings.Contains(body, "Source preview") || !strings.Contains(body, "02.01.2024") {
		t.Fatal("no preview after upload")
	}
	upload := strings.Split(loc, "upload=")[1]

	// Check, then save.
	form.Set("overrides", "1")
	form.Set("upload", upload)
	body, _ = c.post("/ui/connectors/"+id+"/check", form)
	if !strings.Contains(body, "ready to save") || !strings.Contains(body, "Save dataset") {
		t.Fatalf("check failed: %s", body)
	}
	body, loc = c.post("/ui/connectors/"+id+"/save", form)
	if !strings.Contains(loc, "/ui/datasets/") || !strings.Contains(body, "Saved 4 candles") {
		t.Fatalf("save: %s", loc)
	}
	csv, _ := c.get(strings.Split(loc[len(c.srv.URL):], "?")[0] + "/candles.csv")
	if !strings.Contains(csv, "SMI,1d,2024-01-02T00:00:00Z,2024-01-03T00:00:00Z,10,12,9,11,,file:") {
		t.Fatalf("export: %s", csv)
	}
	body, _ = c.get("/")
	if !strings.Contains(body, "SMI 1d") || !strings.Contains(body, testutil.User) {
		t.Fatal("dataset not on home page: " + body)
	}

	// A failing check offers no save button.
	form.Set("s_time_format", "ymd")
	body, _ = c.post("/ui/connectors/"+id+"/check", form)
	if !strings.Contains(body, "errors — can") || strings.Contains(body, "Save dataset</button>") {
		t.Fatal("bad dates not reported")
	}
}

func TestPostgresConnectorNeedsURLAndHidesIt(t *testing.T) {
	c := newClient(t)
	body, _ := c.post("/ui/connectors/new", url.Values{"type": {"postgres"}, "name": {"db"}, "s_table": {"x"}})
	if !strings.Contains(body, "Connection URL is required") {
		t.Fatal("missing URL accepted")
	}
	body, _ = c.post("/ui/connectors/new", url.Values{"type": {"postgres"}, "name": {"db"}, "s_table": {"x"},
		"s_url": {"postgres://u:topsecret@h/db"}, "s_instrument": {"X"}})
	if strings.Contains(body, "topsecret") || !strings.Contains(body, "saved — leave empty to keep") {
		t.Fatal("secret shown or not saved")
	}
}

func TestCrossSitePostRejected(t *testing.T) {
	c := newClient(t)
	req, _ := http.NewRequest("POST", c.srv.URL+"/ui/connectors/new", strings.NewReader("type=file&name=x"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "https://evil.example")
	res, err := c.c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("status %d", res.StatusCode)
	}
}
