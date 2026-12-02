// Package testutil gives tests a fresh, migrated database (copied from
// market-history). Tests that need Postgres are skipped unless
// TEST_DATABASE_URL points at a server where the test may create and drop
// databases.
package testutil

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"testing"
	"time"

	"swing-lab/internal/db"
	"swing-lab/internal/secret"
	"swing-lab/internal/store"
)

// User is the user tests act as.
const User = "tester"

// Store returns a store on a new database, plus that database's URL (the
// pgsource tests read source tables from it).
func Store(t *testing.T) (*store.Store, string) {
	t.Helper()
	admin := os.Getenv("TEST_DATABASE_URL")
	if admin == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	adminDB, err := sql.Open("postgres", admin)
	if err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("sl_test_%d", time.Now().UnixNano())
	if _, err := adminDB.Exec("CREATE DATABASE " + name); err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(admin)
	u.Path = "/" + name
	conn, err := db.Open(u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		conn.Close()
		adminDB.Exec("DROP DATABASE " + name + " WITH (FORCE)")
		adminDB.Close()
	})
	if err := db.Migrate(conn); err != nil {
		t.Fatal(err)
	}
	box, err := secret.New("test-secret-key-0123456789")
	if err != nil {
		t.Fatal(err)
	}
	st := store.New(conn, box)
	if err := st.EnsureUser(context.Background(), User); err != nil {
		t.Fatal(err)
	}
	return st, u.String()
}
