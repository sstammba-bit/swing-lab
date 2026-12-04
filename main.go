// swing-lab loads OHLC candles from interchangeable connectors, detects
// swings, applies strategies and backtests them (analysis only, no order
// execution). See the project's tasks/TASK-001 in Google Drive.
//
//	swing-lab [-addr :8080] [-db postgres://...]   run the server
//	swing-lab status                               print connectors and datasets
//
// Environment: DATABASE_URL, SL_SECRET_KEY (encrypts connector secrets),
// SL_DEFAULT_USER (default "sam"), SL_USER_HEADER (read the username from
// this request header, e.g. X-Remote-User, once the Gate sends it).
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"time"

	// Installed connector types (each registers itself).
	_ "swing-lab/internal/connector/file"
	_ "swing-lab/internal/connector/pgsource"
	_ "swing-lab/internal/strategy/higherswinglow"

	"swing-lab/internal/db"
	"swing-lab/internal/secret"
	"swing-lab/internal/store"
	"swing-lab/internal/ui"
	"swing-lab/internal/user"
)

func main() {
	addr := flag.String("addr", ":8080", "listen address")
	dbURL := flag.String("db", os.Getenv("DATABASE_URL"), "Postgres URL (or DATABASE_URL)")
	flag.Parse()

	conn, err := db.Open(*dbURL)
	if err != nil {
		log.Fatal(err)
	}
	if err := db.Migrate(conn); err != nil {
		log.Fatal(err)
	}
	box, err := secret.New(os.Getenv("SL_SECRET_KEY"))
	if err != nil {
		log.Fatal(err)
	}
	if box == nil {
		log.Print("SL_SECRET_KEY not set: connector secrets (database URLs) can't be saved or used")
	}
	st := store.New(conn, box)

	if flag.Arg(0) == "status" {
		if err := printStatus(st); err != nil {
			log.Fatal(err)
		}
		return
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		if err := conn.Ping(); err != nil {
			http.Error(w, "database unreachable", http.StatusServiceUnavailable)
			return
		}
		fmt.Fprintln(w, "ok")
	})
	ui.New(st).Register(mux)

	users := &user.Resolver{Header: os.Getenv("SL_USER_HEADER"), Secret: os.Getenv("SL_GATE_SECRET"),
		Default: envOr("SL_DEFAULT_USER", "sam"), Ensure: st.EnsureUser}
	if users.Header != "" && users.Secret == "" {
		log.Printf("warning: %s is trusted without SL_GATE_SECRET", users.Header)
	}
	srv := &http.Server{Addr: *addr, Handler: ui.RejectCrossSite(users.Middleware(mux)),
		ReadHeaderTimeout: 10 * time.Second}
	log.Printf("swing-lab listening on %s", *addr)
	log.Fatal(srv.ListenAndServe())
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func printStatus(st *store.Store) error {
	ctx := context.Background()
	cfgs, err := st.ConnectorConfigs(ctx, store.Everyone)
	if err != nil {
		return err
	}
	fmt.Println("Connector configurations:")
	if len(cfgs) == 0 {
		fmt.Println("  none")
	}
	for _, c := range cfgs {
		state := "enabled"
		if !c.Enabled {
			state = "disabled"
		}
		if c.Active {
			state += ", active"
		}
		fmt.Printf("  %-30s %-10s %-18s %d dataset(s)\n", c.Name, c.Type, state, c.Datasets)
	}
	ds, err := st.Datasets(ctx, store.Everyone)
	if err != nil {
		return err
	}
	fmt.Println("Datasets:")
	if len(ds) == 0 {
		fmt.Println("  none")
	}
	for _, d := range ds {
		period := ""
		if d.FirstStart != nil && d.LastStart != nil {
			period = d.FirstStart.UTC().Format("2006-01-02") + " – " + d.LastStart.UTC().Format("2006-01-02")
		}
		fmt.Printf("  #%-4d %-28s %-12s %-4s %8d candles  %s\n", d.ID, d.Name, d.Instrument, d.Interval, d.Count, period)
	}
	return nil
}
