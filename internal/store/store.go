// Package store is swing-lab's own Postgres data: users, connector
// configurations, uploads, datasets and candles. Writes that belong
// together (a dataset and its candles) happen in one transaction.
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/lib/pq"

	"swing-lab/internal/candle"
	"swing-lab/internal/connector"
	"swing-lab/internal/schema"
	"swing-lab/internal/secret"
)

var ErrNotFound = errors.New("not found")

type Store struct {
	DB  *sql.DB
	box *secret.Box
}

func New(db *sql.DB, box *secret.Box) *Store { return &Store{DB: db, box: box} }

// ---- users ----

// EnsureUser records a user on first sight.
func (s *Store) EnsureUser(ctx context.Context, username string) error {
	_, err := s.DB.ExecContext(ctx, `INSERT INTO users (username) VALUES ($1) ON CONFLICT DO NOTHING`, username)
	return err
}

// ---- connector configs ----

type ConnectorConfig struct {
	ID        int64
	Type      string
	Name      string
	Settings  schema.Values
	HasSecret bool
	Enabled   bool
	Active    bool
	CreatedBy string
	CreatedAt time.Time
	UpdatedAt time.Time
	Datasets  int
}

const configCols = `c.id, c.type, c.name, c.settings, c.secret IS NOT NULL, c.enabled, c.active, c.created_by, c.created_at, c.updated_at,
	(SELECT count(*) FROM datasets d WHERE d.connector_config_id = c.id)`

func scanConfig(sc interface{ Scan(...any) error }) (*ConnectorConfig, error) {
	c := &ConnectorConfig{}
	var raw []byte
	if err := sc.Scan(&c.ID, &c.Type, &c.Name, &raw, &c.HasSecret, &c.Enabled, &c.Active, &c.CreatedBy, &c.CreatedAt, &c.UpdatedAt, &c.Datasets); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, &c.Settings); err != nil {
		return nil, err
	}
	return c, nil
}

// ConnectorConfigs lists a user's configurations; they are private to
// their creator because they can hold passwords (TASK-005).
func (s *Store) ConnectorConfigs(ctx context.Context, owner string) ([]*ConnectorConfig, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+configCols+` FROM connector_configs c WHERE $1 = '*' OR c.created_by = $1 ORDER BY c.name`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*ConnectorConfig
	for rows.Next() {
		c, err := scanConfig(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) ConnectorConfig(ctx context.Context, id int64) (*ConnectorConfig, error) {
	c, err := scanConfig(s.DB.QueryRowContext(ctx, `SELECT `+configCols+` FROM connector_configs c WHERE c.id = $1`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("connector configuration %d: %w", id, ErrNotFound)
	}
	return c, err
}

// SaveConnectorConfig inserts (ID 0) or updates a configuration. A
// non-empty secret replaces the stored one; an empty one keeps it.
func (s *Store) SaveConnectorConfig(ctx context.Context, c *ConnectorConfig, secretText, user string) error {
	c.Name = strings.TrimSpace(c.Name)
	if c.Name == "" {
		return errors.New("give the configuration a name")
	}
	if _, ok := connector.Get(c.Type); !ok {
		return fmt.Errorf("unknown connector type %q", c.Type)
	}
	settings, err := json.Marshal(c.Settings)
	if err != nil {
		return err
	}
	var sealed []byte
	if secretText != "" {
		if sealed, err = s.box.Seal(secretText); err != nil {
			return err
		}
	}
	if c.ID == 0 {
		err = s.DB.QueryRowContext(ctx, `INSERT INTO connector_configs (type, name, settings, secret, created_by)
			VALUES ($1, $2, $3, $4, $5) RETURNING id`, c.Type, c.Name, settings, sealed, user).Scan(&c.ID)
	} else {
		_, err = s.DB.ExecContext(ctx, `UPDATE connector_configs SET name = $2, settings = $3,
			secret = COALESCE($4, secret), updated_at = now() WHERE id = $1`, c.ID, c.Name, settings, sealed)
	}
	if pqErr, ok := err.(*pq.Error); ok && pqErr.Code == "23505" {
		return fmt.Errorf("a configuration named %q already exists", c.Name)
	}
	return err
}

// ConnectorSecret decrypts a configuration's secret ("" if none).
func (s *Store) ConnectorSecret(ctx context.Context, id int64) (string, error) {
	var sealed []byte
	if err := s.DB.QueryRowContext(ctx, `SELECT secret FROM connector_configs WHERE id = $1`, id).Scan(&sealed); err != nil {
		return "", err
	}
	if sealed == nil {
		return "", nil
	}
	return s.box.Open(sealed)
}

func (s *Store) SetConnectorEnabled(ctx context.Context, id int64, enabled bool) error {
	// A disabled connector can't stay the active one.
	return one(s.DB.ExecContext(ctx, `UPDATE connector_configs SET enabled = $2, active = active AND $2, updated_at = now() WHERE id = $1`, id, enabled))
}

// SetActive makes one enabled configuration the owner's active one.
func (s *Store) SetActive(ctx context.Context, id int64, owner string) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE connector_configs SET active = false WHERE active AND created_by = $1`, owner); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE connector_configs SET active = true WHERE id = $1 AND enabled AND created_by = $2`, id, owner)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return errors.New("only an enabled configuration can be the active one")
	}
	return tx.Commit()
}

func (s *Store) DeleteConnectorConfig(ctx context.Context, id int64) error {
	err := one(s.DB.ExecContext(ctx, `DELETE FROM connector_configs WHERE id = $1`, id))
	if pqErr, ok := err.(*pq.Error); ok && pqErr.Code == "23503" {
		return errors.New("datasets were imported with this configuration; delete them first or disable the configuration instead")
	}
	return err
}

func one(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ---- uploads ----

type Upload struct {
	ID        int64
	Filename  string
	Content   []byte
	CreatedBy string
	CreatedAt time.Time
}

func (s *Store) SaveUpload(ctx context.Context, name string, data []byte, user string) (int64, error) {
	// Old uploads are only needed between preview and save.
	if _, err := s.DB.ExecContext(ctx, `DELETE FROM uploads WHERE created_at < now() - interval '24 hours'`); err != nil {
		return 0, err
	}
	var id int64
	err := s.DB.QueryRowContext(ctx, `INSERT INTO uploads (filename, content, created_by) VALUES ($1, $2, $3) RETURNING id`,
		name, data, user).Scan(&id)
	return id, err
}

func (s *Store) Upload(ctx context.Context, id int64) (*Upload, error) {
	u := &Upload{ID: id}
	err := s.DB.QueryRowContext(ctx, `SELECT filename, content, created_by, created_at FROM uploads WHERE id = $1`, id).
		Scan(&u.Filename, &u.Content, &u.CreatedBy, &u.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("upload %d (uploads are kept for 24 hours — upload the file again): %w", id, ErrNotFound)
	}
	return u, err
}

// ---- datasets ----

type Dataset struct {
	ID                int64
	Name              string
	ConnectorConfigID *int64
	SourceID          string
	SourceName        string
	Instrument        string
	AssetType         string
	Interval          candle.Interval
	SourceTZ          string
	FirstStart        *time.Time
	LastStart         *time.Time
	Count             int
	CreatedBy         string
	CreatedAt         time.Time
	Visibility        string // private | all
}

// Everyone, as a viewer or owner, lists all users' items (admin status
// output only; it is not a valid username).
const Everyone = "*"

// Visibility values of a dataset.
const (
	Private  = "private"
	AllUsers = "all"
)

// VisibleTo tells whether a user may see the dataset.
func (d *Dataset) VisibleTo(user string) bool { return d.Visibility == AllUsers || d.CreatedBy == user }

// Shared tells whether the dataset is visible to all users.
func (d *Dataset) Shared() bool { return d.Visibility == AllUsers }

const datasetCols = `id, name, connector_config_id, source_id, source_name, instrument, asset_type, interval, source_tz,
	first_start, last_start, candle_count, created_by, created_at, visibility`

func scanDataset(sc interface{ Scan(...any) error }) (*Dataset, error) {
	d := &Dataset{}
	err := sc.Scan(&d.ID, &d.Name, &d.ConnectorConfigID, &d.SourceID, &d.SourceName, &d.Instrument, &d.AssetType,
		&d.Interval, &d.SourceTZ, &d.FirstStart, &d.LastStart, &d.Count, &d.CreatedBy, &d.CreatedAt, &d.Visibility)
	return d, err
}

// Datasets lists the datasets a user may see: their own and those shared
// with all users.
func (s *Store) Datasets(ctx context.Context, viewer string) ([]*Dataset, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+datasetCols+` FROM datasets
		WHERE $1 = '*' OR visibility = 'all' OR created_by = $1 ORDER BY created_at DESC, id DESC`, viewer)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Dataset
	for rows.Next() {
		d, err := scanDataset(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) Dataset(ctx context.Context, id int64) (*Dataset, error) {
	d, err := scanDataset(s.DB.QueryRowContext(ctx, `SELECT `+datasetCols+` FROM datasets WHERE id = $1`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("dataset %d: %w", id, ErrNotFound)
	}
	return d, err
}

func (s *Store) DeleteDataset(ctx context.Context, id int64) error {
	return one(s.DB.ExecContext(ctx, `DELETE FROM datasets WHERE id = $1`, id))
}

// SetVisibility shares a dataset with all users or makes it private again;
// only its creator may do so.
func (s *Store) SetVisibility(ctx context.Context, id int64, owner, visibility string) error {
	if visibility != Private && visibility != AllUsers {
		return fmt.Errorf("unknown sharing %q", visibility)
	}
	return one(s.DB.ExecContext(ctx, `UPDATE datasets SET visibility = $3 WHERE id = $1 AND created_by = $2`, id, owner, visibility))
}

type Import struct {
	ID        int64
	Mode      string
	Params    json.RawMessage
	Report    json.RawMessage
	RowsAdded int
	CreatedBy string
	CreatedAt time.Time
}

func (s *Store) Imports(ctx context.Context, datasetID int64) ([]*Import, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, mode, params, report, rows_added, created_by, created_at
		FROM dataset_imports WHERE dataset_id = $1 ORDER BY created_at DESC, id DESC`, datasetID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Import
	for rows.Next() {
		im := &Import{}
		if err := rows.Scan(&im.ID, &im.Mode, &im.Params, &im.Report, &im.RowsAdded, &im.CreatedBy, &im.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, im)
	}
	return out, rows.Err()
}

// NewDataset is a dataset to create with its first import.
type NewDataset struct {
	Name              string
	ConnectorConfigID int64
	SourceID          string
	SourceName        string
	AssetType         string
	SourceTZ          string
}

// ImportRecord is what gets logged for an import.
type ImportRecord struct {
	Params any
	Report any
}

// CreateDatasets stores several datasets (one per instrument) with their
// candles in one transaction: either all are saved or none.
func (s *Store) CreateDatasets(ctx context.Context, sets []NewDataset, candles [][]candle.Candle, log ImportRecord, user string) ([]int64, error) {
	params, report, err := marshalLog(log)
	if err != nil {
		return nil, err
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var ids []int64
	for i, d := range sets {
		cs := candles[i]
		if len(cs) == 0 {
			continue
		}
		var id int64
		if err := tx.QueryRowContext(ctx, `INSERT INTO datasets (name, connector_config_id, source_id, source_name, instrument,
			asset_type, interval, source_tz, created_by) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9) RETURNING id`,
			d.Name, d.ConnectorConfigID, d.SourceID, d.SourceName, cs[0].Instrument, d.AssetType, string(cs[0].Interval),
			d.SourceTZ, user).Scan(&id); err != nil {
			return nil, err
		}
		if err := insertCandles(ctx, tx, id, cs); err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO dataset_imports (dataset_id, mode, params, report, rows_added, created_by)
			VALUES ($1, 'complete', $2, $3, $4, $5)`, id, params, report, len(cs), user); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return nil, errors.New("nothing to save: no valid candles")
	}
	return ids, tx.Commit()
}

// AppendCandles adds candles to an existing dataset (incremental load).
// They must all start after its last candle.
func (s *Store) AppendCandles(ctx context.Context, datasetID int64, cs []candle.Candle, log ImportRecord, user string) error {
	params, report, err := marshalLog(log)
	if err != nil {
		return err
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var last sql.NullTime
	// Lock the dataset so two appends can't interleave.
	if err := tx.QueryRowContext(ctx, `SELECT last_start FROM datasets WHERE id = $1 FOR UPDATE`, datasetID).Scan(&last); err != nil {
		return err
	}
	if len(cs) > 0 && last.Valid && !cs[0].Start.After(last.Time) {
		return errors.New("the dataset changed since the check; run the check again")
	}
	if err := insertCandles(ctx, tx, datasetID, cs); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO dataset_imports (dataset_id, mode, params, report, rows_added, created_by)
		VALUES ($1, 'append', $2, $3, $4, $5)`, datasetID, params, report, len(cs), user); err != nil {
		return err
	}
	return tx.Commit()
}

func marshalLog(log ImportRecord) ([]byte, []byte, error) {
	p, err := json.Marshal(log.Params)
	if err != nil {
		return nil, nil, err
	}
	r, err := json.Marshal(log.Report)
	return p, r, err
}

// insertCandles bulk-loads candles with COPY and refreshes the dataset's
// period and count.
func insertCandles(ctx context.Context, tx *sql.Tx, datasetID int64, cs []candle.Candle) error {
	if len(cs) > 0 {
		stmt, err := tx.PrepareContext(ctx, pq.CopyIn("candles", "dataset_id", "start_time", "end_time", "open", "high", "low", "close", "volume"))
		if err != nil {
			return err
		}
		for _, c := range cs {
			var vol any
			if c.Volume != nil {
				vol = *c.Volume
			}
			if _, err := stmt.ExecContext(ctx, datasetID, c.Start.UTC(), c.End.UTC(), c.Open, c.High, c.Low, c.Close, vol); err != nil {
				stmt.Close()
				return err
			}
		}
		if _, err := stmt.ExecContext(ctx); err != nil {
			stmt.Close()
			return err
		}
		if err := stmt.Close(); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, `UPDATE datasets d SET first_start = c.mn, last_start = c.mx, candle_count = c.n
		FROM (SELECT min(start_time) mn, max(start_time) mx, count(*) n FROM candles WHERE dataset_id = $1) c
		WHERE d.id = $1`, datasetID)
	return err
}

// Candles returns a dataset's candles in time order; limit 0 = all.
func (s *Store) Candles(ctx context.Context, d *Dataset, offset, limit int) ([]candle.Candle, error) {
	q := `SELECT start_time, end_time, open::float8, high::float8, low::float8, close::float8, volume::float8
		FROM candles WHERE dataset_id = $1 ORDER BY start_time OFFSET $2`
	args := []any{d.ID, offset}
	if limit > 0 {
		q += ` LIMIT $3`
		args = append(args, limit)
	}
	rows, err := s.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []candle.Candle
	for rows.Next() {
		c := candle.Candle{Instrument: d.Instrument, Interval: d.Interval, Status: candle.Closed, Source: d.SourceID}
		var vol sql.NullFloat64
		if err := rows.Scan(&c.Start, &c.End, &c.Open, &c.High, &c.Low, &c.Close, &vol); err != nil {
			return nil, err
		}
		c.Start, c.End = c.Start.UTC(), c.End.UTC()
		if vol.Valid {
			v := vol.Float64
			c.Volume = &v
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// DatasetsFor lists a user's datasets imported through a configuration
// (targets for an incremental load; only the owner adds data).
func (s *Store) DatasetsFor(ctx context.Context, configID int64, owner string) ([]*Dataset, error) {
	all, err := s.Datasets(ctx, owner)
	if err != nil {
		return nil, err
	}
	var out []*Dataset
	for _, d := range all {
		if d.CreatedBy == owner && d.ConnectorConfigID != nil && *d.ConnectorConfigID == configID {
			out = append(out, d)
		}
	}
	return out, nil
}
