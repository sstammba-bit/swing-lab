package ui_test

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"swing-lab/internal/testutil"
)

// status GETs a path and returns only the HTTP status.
func (c *client) status(path string) int {
	c.t.Helper()
	req, _ := http.NewRequest("GET", c.srv.URL+path, nil)
	_, _, st := c.try(req)
	return st
}

func TestDatasetSharing(t *testing.T) {
	sam := newClient(t)
	bob := sam.as("bob")
	d := testutil.Dataset(t, sam.st, testutil.Wave(60)) // owned by the default user
	ds := fmt.Sprintf("/ui/datasets/%d", d.ID)

	// A new dataset is private: the owner sees a dropdown, bob sees nothing.
	if body, _ := sam.get("/"); !strings.Contains(body, ds+"/sharing") || !strings.Contains(body, `value="private" selected`) {
		t.Fatal("owner has no sharing dropdown / not private by default")
	}
	if body, _ := bob.get("/"); strings.Contains(body, ds) {
		t.Fatal("private dataset listed for another user")
	}
	run := func() string {
		_, loc := sam.post(ds+"/analyse", url.Values{"before": {"3"}, "after": {"3"}, "method": {"strict"}, "types": {"both"},
			"low_price": {"low"}, "high_price": {"high"}})
		return strings.Split(loc[len(sam.srv.URL):], "?")[0]
	}
	samRun := run()
	hidden := []string{ds, ds + "/chart", ds + "/candles.json", ds + "/candles.csv", samRun, samRun + "/chart",
		samRun + "/events.json", samRun + "/swings.csv", samRun + "/run.xlsx", samRun + "/run.json"}
	for _, p := range hidden {
		if st := bob.status(p); st != http.StatusNotFound {
			t.Fatalf("bob GET %s on a private dataset: %d, want 404", p, st)
		}
	}

	// Only the owner can change sharing.
	req, _ := http.NewRequest("POST", bob.srv.URL+ds+"/sharing", strings.NewReader("visibility=all"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if _, _, st := bob.try(req); st != http.StatusNotFound {
		t.Fatalf("bob changing sharing of a private dataset: %d", st)
	}
	if d2, _ := sam.st.Dataset(t.Context(), d.ID); d2.Shared() {
		t.Fatal("another user shared the dataset")
	}
	body, _ := sam.post(ds+"/sharing", url.Values{"visibility": {"all"}, "back": {"/"}})
	if !strings.Contains(body, "shared with all users") || !strings.Contains(body, `value="all" selected`) {
		t.Fatal("sharing not saved")
	}

	// Shared: bob sees, charts and analyses it, but can't delete or reshare.
	body, _ = bob.get("/")
	if !strings.Contains(body, ds) || strings.Contains(body, ds+"/sharing") || !strings.Contains(body, "All users") {
		t.Fatal("shared dataset not listed read-only for bob")
	}
	for _, p := range hidden {
		if st := bob.status(p); st != http.StatusOK {
			t.Fatalf("bob GET %s on a shared dataset: %d", p, st)
		}
	}
	body, _ = bob.get(ds)
	if strings.Contains(body, "Delete dataset") || !strings.Contains(body, samRun) {
		t.Fatal("bob sees the delete box or not sam's run")
	}
	_, loc := bob.post(ds+"/analyse", url.Values{"before": {"2"}, "after": {"2"}, "method": {"pivot"}, "types": {"both"},
		"low_price": {"low"}, "high_price": {"high"}, "run_name": {"bob run"}})
	bobRun := strings.Split(loc[len(bob.srv.URL):], "?")[0]
	if body, _ = sam.get(ds); !strings.Contains(body, "bob run") {
		t.Fatal("bob's run not in the shared comparison table")
	}
	if body, _ = bob.post(ds+"/delete", url.Values{"confirm": {"yes"}}); !strings.Contains(body, "only the dataset&#39;s owner") {
		t.Fatal("bob could delete sam's dataset")
	}
	if body, _ = bob.post(samRun+"/delete", url.Values{"confirm": {"yes"}}); !strings.Contains(body, "only the run&#39;s creator") {
		t.Fatal("bob could delete sam's run")
	}
	if body, _ = bob.post(bobRun+"/delete", url.Values{"confirm": {"yes"}}); !strings.Contains(body, "Run deleted") {
		t.Fatal("bob can't delete his own run")
	}

	// Private again: hidden from bob, runs kept.
	sam.post(ds+"/sharing", url.Values{"visibility": {"private"}})
	if st := bob.status(samRun); st != http.StatusNotFound {
		t.Fatalf("run visible after unsharing: %d", st)
	}
	if st := sam.status(samRun); st != http.StatusOK {
		t.Fatal("owner lost the run")
	}
}

func TestPrivateConnectorsAndConfigs(t *testing.T) {
	sam := newClient(t)
	bob := sam.as("bob")
	_, loc := sam.post("/ui/connectors/new", url.Values{"type": {"file"}, "name": {"sam file"}, "s_col_timestamp": {"Date"},
		"s_col_open": {"Open"}, "s_col_high": {"High"}, "s_col_low": {"Low"}, "s_col_close": {"Close"}, "s_interval": {"1d"}})
	cfg := strings.Split(loc[len(sam.srv.URL):], "?")[0]
	if body, _ := bob.get("/ui/connectors"); strings.Contains(body, "sam file") {
		t.Fatal("connector configuration listed for another user")
	}
	for _, p := range []string{cfg, cfg + "/import"} {
		if st := bob.status(p); st != http.StatusNotFound {
			t.Fatalf("bob GET %s: %d", p, st)
		}
	}
	// Saved analysis configurations: visible to all, changed only by their creator.
	d := testutil.Dataset(t, sam.st, testutil.Wave(60))
	sam.post(fmt.Sprintf("/ui/datasets/%d/sharing", d.ID), url.Values{"visibility": {"all"}})
	form := url.Values{"before": {"3"}, "after": {"3"}, "method": {"strict"}, "types": {"both"}, "low_price": {"low"},
		"high_price": {"high"}, "save_as": {"shared cfg"}}
	sam.post(fmt.Sprintf("/ui/datasets/%d/analyse", d.ID), form)
	body, _ := bob.get("/ui/configs")
	if !strings.Contains(body, "shared cfg") || strings.Contains(body, "/delete") {
		t.Fatal("bob should see the config without a delete button")
	}
	if body, _ = bob.post(fmt.Sprintf("/ui/datasets/%d/analyse", d.ID), form); !strings.Contains(body, "used by another user") {
		t.Fatal("bob replaced sam's configuration")
	}
}

func TestHelpEverywhere(t *testing.T) {
	c := newClient(t)
	d := testutil.Dataset(t, c.st, testutil.Wave(450)) // more than one page of candles
	ds := fmt.Sprintf("/ui/datasets/%d", d.ID)
	if body, _ := c.get(ds + "?page=2"); !strings.Contains(body, "page 2 of 3") {
		t.Fatal("candle pages")
	}
	_, loc := c.post(ds+"/analyse", url.Values{"before": {"3"}, "after": {"3"}, "method": {"strict"}, "types": {"both"},
		"low_price": {"low"}, "high_price": {"high"}})
	run := strings.Split(loc[len(c.srv.URL):], "?")[0]
	_, loc = c.post("/ui/connectors/new", url.Values{"type": {"file"}, "name": {"f"}, "s_col_timestamp": {"Date"},
		"s_col_open": {"Open"}, "s_col_high": {"High"}, "s_col_low": {"Low"}, "s_col_close": {"Close"}, "s_interval": {"1d"}})
	cfg := strings.Split(loc[len(c.srv.URL):], "?")[0]
	pages := map[string]string{"/": "home", "/ui/connectors": "connectors", cfg: "connector", "/ui/connectors/new?type=file": "connector",
		cfg + "/import": "import", ds: "dataset", ds + "/chart": "chart", run: "run", run + "/chart": "chart",
		"/ui/configs": "configs", "/ui/help": "help"}
	for p, key := range pages {
		body, _ := c.get(p)
		if !strings.Contains(body, `data-howto="`+key+`"`) || !strings.Contains(body, `href="/ui/help#`+key+`"`) ||
			!strings.Contains(body, `href="/ui/help"`) || !strings.Contains(body, "help.js") {
			t.Fatalf("%s: no how-to box / help links", p)
		}
		if key != "help" && !strings.Contains(body, `class="hint"`) {
			t.Fatalf("%s: no hints", p)
		}
	}
	body, _ := c.get(cfg)
	if !strings.Contains(body, "IANA name") || !strings.Contains(body, "Row number of the column titles") {
		t.Fatal("connector fields have no hints")
	}
	body, _ = c.get("/ui/help")
	for _, want := range []string{`id="dataset"`, `id="glossary"`, "Pivot method", "Trailing stop", "Close above the previous swing high"} {
		if !strings.Contains(body, want) {
			t.Fatalf("help page lacks %q", want)
		}
	}
	if body, _ = c.get("/static/help.js"); !strings.Contains(body, "hint-box") {
		t.Fatal("help.js not served")
	}
}
