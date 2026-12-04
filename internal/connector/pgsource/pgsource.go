// Package pgsource is the database connector (requirements §7): candles
// from a table or a SELECT query in any Postgres database. It only reads,
// inside a read-only transaction with a statement timeout and a row cap.
package pgsource

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/lib/pq"

	"swing-lab/internal/connector"
	"swing-lab/internal/schema"
	"swing-lab/internal/tabular"
)

const Type = "postgres"

type conn struct{}

func init() { connector.Register(conn{}) }

func (conn) Type() string  { return Type }
func (conn) Label() string { return "Postgres database" }
func (conn) Description() string {
	return "Read candles from a table or SELECT query in a Postgres database: complete, one instrument, a date range, or only records added since the previous import."
}

func (conn) Capabilities() connector.Capabilities {
	return connector.Capabilities{History: true, CompleteLoad: true, Incremental: true, Volume: true,
		AssetTypes: []string{"any"}}
}

func (conn) Settings() []schema.Field {
	const g = "Database"
	return append([]schema.Field{
		{Name: "url", Label: "Connection URL", Kind: schema.Secret, Required: true, Group: g,
			Help: "postgres://user:password@host:5432/dbname?sslmode=require. Stored encrypted and never shown again; leave empty to keep the saved one."},
		{Name: "source", Help: "Read a whole table/view, or the result of your own SELECT query (to filter or join).", Label: "Read from", Kind: schema.Select, Default: "table", Group: g,
			Options: []schema.Option{schema.O("table", "a table or view"), schema.O("query", "a SELECT query")}},
		{Name: "table", Label: "Table or view", Kind: schema.Text, Group: g, Help: "Table or view name, optionally with schema, e.g. candles or market.ohlc."},
		{Name: "query", Label: "SELECT query", Kind: schema.TextArea, Group: g, Help: "One SELECT (or WITH … SELECT) statement without semicolons. Its columns are then mapped like a table's."},
		{Name: "timeout_s", Help: "The database stops a query that runs longer than this.", Label: "Statement timeout (seconds)", Kind: schema.Number, Default: "60", Group: g},
		{Name: "row_limit", Label: "Row limit", Kind: schema.Number, Default: "2000000", Group: g, Help: "Safety limit: a load returning more rows is refused instead of filling memory."},
	}, tabular.Fields()...)
}

var identPart = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_$]*$`)

// fromClause is the FROM part for the configured table or query.
func fromClause(v schema.Values) (string, error) {
	switch v.Get("source") {
	case "", "table":
		t := v.Get("table")
		if t == "" {
			return "", fmt.Errorf("enter a table or view name")
		}
		parts := strings.Split(t, ".")
		if len(parts) > 2 {
			return "", fmt.Errorf("table %q: use table or schema.table", t)
		}
		for i, p := range parts {
			if !identPart.MatchString(p) {
				return "", fmt.Errorf("table %q: %q is not a plain identifier", t, p)
			}
			parts[i] = pq.QuoteIdentifier(p)
		}
		return strings.Join(parts, "."), nil
	case "query":
		q := strings.TrimSpace(v.Get("query"))
		q = strings.TrimSpace(strings.TrimSuffix(q, ";"))
		low := strings.ToLower(q)
		if !strings.HasPrefix(low, "select") && !strings.HasPrefix(low, "with") {
			return "", fmt.Errorf("the query must start with SELECT or WITH")
		}
		if strings.Contains(q, ";") {
			return "", fmt.Errorf("the query must be a single statement (no semicolons)")
		}
		return "(" + q + ") AS src", nil
	}
	return "", fmt.Errorf("read from must be table or query")
}

type session struct {
	db *sql.DB
	tx *sql.Tx
}

func (s *session) close() {
	if s.tx != nil {
		s.tx.Rollback()
	}
	s.db.Close()
}

func open(ctx context.Context, cfg connector.Config) (*session, error) {
	if cfg.Secret == "" {
		return nil, fmt.Errorf("no connection URL saved for this connector")
	}
	db, err := sql.Open("postgres", cfg.Secret)
	if err != nil {
		return nil, fmt.Errorf("connection URL: %w", err)
	}
	db.SetMaxOpenConns(1)
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("connecting: %s", redact(err.Error(), cfg.Secret))
	}
	timeout, _ := strconv.Atoi(schema.WithDefaults(conn{}.Settings(), cfg.Settings).Get("timeout_s"))
	if timeout <= 0 {
		timeout = 60
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf("SET LOCAL statement_timeout = %d", timeout*1000)); err != nil {
		tx.Rollback()
		db.Close()
		return nil, err
	}
	return &session{db: db, tx: tx}, nil
}

// redact keeps a connection URL's password out of error messages.
func redact(msg, url string) string {
	if url != "" {
		msg = strings.ReplaceAll(msg, url, "<connection URL>")
	}
	return msg
}

// query runs SELECT * FROM <source> [WHERE instrument = $1] [LIMIT n] and
// returns the rows as text, plus each column's database type.
func (s *session) query(ctx context.Context, v schema.Values, instrument string, limit int) (*tabular.Table, map[string]string, error) {
	from, err := fromClause(v)
	if err != nil {
		return nil, nil, err
	}
	// Column names as the source spells them (the mapping is
	// case-insensitive, SQL identifiers are not).
	cols, err := s.columns(ctx, from)
	if err != nil {
		return nil, nil, err
	}
	q := "SELECT * FROM " + from
	var args []any
	if instrument != "" && v.Get("col_instrument") != "" {
		name, ok := lookup(cols, v.Get("col_instrument"))
		if !ok {
			return nil, nil, fmt.Errorf("instrument column %q not found (columns: %s)", v.Get("col_instrument"), strings.Join(cols, ", "))
		}
		q += " WHERE " + pq.QuoteIdentifier(name) + "::text = $1"
		args = append(args, instrument)
	}
	if limit > 0 {
		q += " LIMIT " + strconv.Itoa(limit)
	}
	rows, err := s.tx.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	types, err := rows.ColumnTypes()
	if err != nil {
		return nil, nil, err
	}
	t := &tabular.Table{NumericCells: true}
	dbTypes := map[string]string{}
	for _, ct := range types {
		t.Header = append(t.Header, ct.Name())
		dbTypes[strings.ToLower(ct.Name())] = ct.DatabaseTypeName()
	}
	vals := make([]any, len(types))
	ptrs := make([]any, len(types))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	n := 0
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return nil, nil, err
		}
		n++
		row := make([]string, len(vals))
		for i, val := range vals {
			row[i] = text(val, types[i].DatabaseTypeName())
		}
		t.Rows = append(t.Rows, row)
		t.Lines = append(t.Lines, n)
	}
	return t, dbTypes, rows.Err()
}

func (s *session) columns(ctx context.Context, from string) ([]string, error) {
	rows, err := s.tx.QueryContext(ctx, "SELECT * FROM "+from+" LIMIT 0")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return rows.Columns()
}

func lookup(cols []string, label string) (string, bool) {
	for _, c := range cols {
		if strings.EqualFold(c, strings.TrimSpace(label)) {
			return c, true
		}
	}
	return "", false
}

// text renders a scanned value the way tabular expects it: timestamps
// with a zone as RFC 3339 (the offset wins), timestamps without a zone as
// wall-clock text (the source timezone applies), numbers plainly.
func text(v any, dbType string) string {
	switch x := v.(type) {
	case nil:
		return ""
	case time.Time:
		switch dbType {
		case "TIMESTAMPTZ":
			return x.UTC().Format(time.RFC3339Nano)
		case "DATE":
			return x.Format("2006-01-02")
		case "TIME", "TIMETZ":
			return x.Format("15:04:05.999999999")
		default:
			return x.Format("2006-01-02 15:04:05.999999999")
		}
	case []byte:
		return string(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(x)
	case string:
		return x
	}
	return fmt.Sprint(v)
}

func isTimeType(t string) bool {
	switch t {
	case "TIMESTAMPTZ", "TIMESTAMP", "DATE":
		return true
	}
	return false
}

func (c conn) Test(ctx context.Context, cfg connector.Config, in connector.LoadInput) (string, error) {
	if _, err := tabular.ParseMapping(cfg.Settings); err != nil {
		return "", err
	}
	s, err := open(ctx, cfg)
	if err != nil {
		return "", err
	}
	defer s.close()
	var version string
	if err := s.tx.QueryRowContext(ctx, "SHOW server_version").Scan(&version); err != nil {
		return "", err
	}
	from, err := fromClause(cfg.Settings)
	if err != nil {
		return "", err
	}
	cols, err := s.columns(ctx, from)
	if err != nil {
		return "", err
	}
	var missing []string
	for _, f := range tabular.Fields() {
		if f.Kind != schema.Column || cfg.Settings.Get(f.Name) == "" {
			continue
		}
		if _, ok := lookup(cols, cfg.Settings.Get(f.Name)); !ok {
			missing = append(missing, fmt.Sprintf("%s %q", strings.ToLower(f.Label), cfg.Settings.Get(f.Name)))
		}
	}
	if len(missing) > 0 {
		return "", fmt.Errorf("connected (Postgres %s), but not found: %s; columns are %s", version, strings.Join(missing, ", "), strings.Join(cols, ", "))
	}
	var n int64
	if err := s.tx.QueryRowContext(ctx, "SELECT count(*) FROM "+from).Scan(&n); err != nil {
		return "", err
	}
	return fmt.Sprintf("Connected (Postgres %s): %d rows, columns %s", version, n, strings.Join(cols, ", ")), nil
}

func (c conn) Preview(ctx context.Context, cfg connector.Config, in connector.LoadInput, n int) (*connector.Preview, error) {
	s, err := open(ctx, cfg)
	if err != nil {
		return nil, err
	}
	defer s.close()
	t, _, err := s.query(ctx, cfg.Settings, in.Instrument, n)
	if err != nil {
		return nil, err
	}
	return &connector.Preview{Table: t, Total: -1, Note: "first rows as the database returns them"}, nil
}

func (c conn) Load(ctx context.Context, cfg connector.Config, in connector.LoadInput) (*connector.Loaded, error) {
	m, err := tabular.ParseMapping(cfg.Settings)
	if err != nil {
		return nil, err
	}
	limit, _ := strconv.Atoi(schema.WithDefaults(c.Settings(), cfg.Settings).Get("row_limit"))
	if limit <= 0 {
		limit = 2_000_000
	}
	s, err := open(ctx, cfg)
	if err != nil {
		return nil, err
	}
	defer s.close()
	t, types, err := s.query(ctx, cfg.Settings, in.Instrument, limit+1)
	if err != nil {
		return nil, err
	}
	if len(t.Rows) > limit {
		return nil, fmt.Errorf("the source returned more than %d rows; narrow it (instrument, query) or raise the row limit", limit)
	}
	// Date/time columns arrive as ISO text whatever the configured format
	// (that setting is for text columns).
	if isTimeType(types[strings.ToLower(m.Timestamp)]) {
		m.TimeFormat = "ymd"
	}
	return &connector.Loaded{Mapping: m, Parsed: m.Parse(t)}, nil
}
