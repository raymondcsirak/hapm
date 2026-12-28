// Package store keeps HAPM's state in SQLite, the source of truth.
package store

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"github.com/raymondcsirak/hapm/internal/config"
)

//go:embed schema.sql
var schema string

//go:embed schema2.sql
var schema2 string

//go:embed schema3.sql
var schema3 string

//go:embed schema4.sql
var schema4 string

//go:embed schema5.sql
var schema5 string

// migrations run in order, once each. Append to the list; never edit an entry
// that was released.
var migrations = []string{schema, schema2, schema3, schema4, schema5}

const keepApplies = 100

// ErrNotFound means that the requested row does not exist.
var ErrNotFound = errors.New("not found")

// InvalidError is a change that was refused before it reached HAProxy.
type InvalidError struct{ Err error }

func (e *InvalidError) Error() string { return e.Err.Error() }
func (e *InvalidError) Unwrap() error { return e.Err }

// Store is safe for concurrent use.
type Store struct {
	db   *sql.DB
	dir  string // of the database
	box  *box
	base config.State // what does not come from the database, such as ports
	// Serialises writes. A config change holds its transaction during a reload,
	// which can take longer than SQLite's busy timeout.
	mu sync.Mutex
}

// Open opens or creates the database and brings its schema up to date.
// The key for secrets is next to it. Base has the settings of this machine.
func Open(ctx context.Context, path string, base config.State) (*Store, error) {
	// SQLite would create the file readable for everyone.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	f.Close()
	dsn := url.URL{Scheme: "file", Path: path, RawQuery: url.Values{
		"_txlock": {"immediate"},
		"_pragma": {"busy_timeout(5000)", "foreign_keys(1)"},
	}.Encode()}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return nil, err
	}
	s := &Store{db: db, dir: filepath.Dir(path), base: base}
	var secrets bool
	err = s.write(ctx, func(tx *sql.Tx) (err error) {
		if err := migrate(tx); err != nil {
			return err
		}
		secrets, err = hasSecrets(tx)
		return err
	})
	if err == nil {
		s.box, err = openBox(filepath.Join(s.dir, keyFile), !secrets)
	}
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("cannot prepare the database: %w", err)
	}
	return s, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

func migrate(tx *sql.Tx) error {
	var version int
	if err := tx.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version > len(migrations) {
		return fmt.Errorf("it was written by a newer HAPM (schema %d, this version knows %d)", version, len(migrations))
	}
	for _, m := range migrations[version:] {
		if _, err := tx.Exec(m); err != nil {
			return err
		}
	}
	_, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", len(migrations)))
	return err
}

// write runs f in a transaction.
func (s *Store) write(ctx context.Context, f func(*sql.Tx) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() // no effect after a commit
	if err := f(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// State returns the saved proxy state.
func (s *Store) State(ctx context.Context) (config.State, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return config.State{}, err
	}
	defer tx.Rollback()
	return s.load(tx)
}

// Change edits the state. The edit is saved only if apply makes HAProxy run it;
// apply must call commit at the end. edit returns the action for the history.
func (s *Store) Change(ctx context.Context, username string, edit func(*config.State) (action string, err error),
	apply func(ctx context.Context, next config.State, commit func() error) error) error {
	// Once started, finish or undo the change even if the caller goes away.
	ctx = context.WithoutCancel(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	state, err := s.load(tx)
	if err != nil {
		return err
	}
	action, err := edit(&state)
	if err != nil {
		return err
	}
	state.Normalize()
	if err := state.Validate(); err != nil {
		return &InvalidError{err}
	}
	if err := s.save(tx, state); err != nil {
		return err
	}
	snapshot, err := json.Marshal(state)
	if err != nil {
		return err
	}
	if err := record(ctx, tx, username, action, "", string(snapshot)); err != nil {
		return err
	}
	if err := apply(ctx, state, tx.Commit); err != nil {
		tx.Rollback()
		return errors.Join(err, record(ctx, s.db, username, action, err.Error(), nil))
	}
	return nil
}

func (s *Store) load(tx *sql.Tx) (config.State, error) {
	state := s.base
	state.Backends, state.Hosts, state.Services = []config.Backend{}, []config.ProxyHost{}, []config.Service{}
	err := tx.QueryRow(`SELECT
		1 + coalesce((SELECT seq FROM sqlite_sequence WHERE name = 'backends'), 0),
		1 + coalesce((SELECT seq FROM sqlite_sequence WHERE name = 'proxy_hosts'), 0),
		1 + coalesce((SELECT seq FROM sqlite_sequence WHERE name = 'services'), 0),
		1 + coalesce((SELECT seq FROM sqlite_sequence WHERE name = 'access_lists'), 0),
		1 + coalesce((SELECT seq FROM sqlite_sequence WHERE name = 'certificates'), 0)`).
		Scan(&state.NextBackendID, &state.NextHostID, &state.NextServiceID, &state.NextAccessListID, &state.NextCertificateID)
	if err != nil {
		return state, err
	}
	if state.Certificates, err = s.loadCertificates(tx); err != nil {
		return state, err
	}
	if state.AccessLists, err = loadAccessLists(tx); err != nil {
		return state, err
	}
	err = each(tx, "SELECT id, name, balance, sticky, check_path, advanced FROM backends ORDER BY id", func(rows *sql.Rows) error {
		var b config.Backend
		err := rows.Scan(&b.ID, &b.Name, &b.Balance, &b.Sticky, &b.CheckPath, &b.Advanced)
		state.Backends = append(state.Backends, b)
		return err
	})
	if err != nil {
		return state, err
	}
	backends := map[int]*config.Backend{}
	for i := range state.Backends {
		backends[state.Backends[i].ID] = &state.Backends[i]
	}
	err = each(tx, "SELECT backend_id, address, port, weight, tls, tls_skip_verify, state FROM servers ORDER BY backend_id, position", func(rows *sql.Rows) error {
		var id int
		var srv config.Server
		if err := rows.Scan(&id, &srv.Address, &srv.Port, &srv.Weight, &srv.TLS, &srv.TLSSkipVerify, &srv.State); err != nil {
			return err
		}
		backends[id].Servers = append(backends[id].Servers, srv)
		return nil
	})
	if err != nil {
		return state, err
	}

	err = each(tx, "SELECT id, enabled, coalesce(backend_id, 0), coalesce(certificate_id, 0), force_https, hsts, coalesce(access_list_id, 0), redirect FROM proxy_hosts ORDER BY id", func(rows *sql.Rows) error {
		var h config.ProxyHost
		var redirect *string
		if err := rows.Scan(&h.ID, &h.Enabled, &h.BackendID, &h.CertificateID, &h.ForceHTTPS, &h.HSTS, &h.AccessListID, &redirect); err != nil {
			return err
		}
		if redirect != nil {
			if err := json.Unmarshal([]byte(*redirect), &h.Redirect); err != nil {
				return err
			}
		}
		state.Hosts = append(state.Hosts, h)
		return nil
	})
	if err != nil {
		return state, err
	}
	err = each(tx, "SELECT id, enabled, name, port, domains, backend_id, proxy_protocol, coalesce(access_list_id, 0) FROM services ORDER BY id", func(rows *sql.Rows) error {
		var t config.Service
		var domains string
		if err := rows.Scan(&t.ID, &t.Enabled, &t.Name, &t.Port, &domains, &t.BackendID, &t.ProxyProtocol, &t.AccessListID); err != nil {
			return err
		}
		err := json.Unmarshal([]byte(domains), &t.Domains)
		state.Services = append(state.Services, t)
		return err
	})
	if err != nil {
		return state, err
	}
	hosts := map[int]*config.ProxyHost{}
	for i := range state.Hosts {
		hosts[state.Hosts[i].ID] = &state.Hosts[i]
	}
	err = each(tx, "SELECT host_id, name FROM domains ORDER BY host_id, position", func(rows *sql.Rows) error {
		var id int
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return err
		}
		hosts[id].Domains = append(hosts[id].Domains, name)
		return nil
	})
	return state, err
}

func each(tx *sql.Tx, query string, f func(*sql.Rows) error) error {
	rows, err := tx.Query(query)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := f(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

// save replaces everything. The state is small, and this way an edit and a
// rollback are the same operation.
func (s *Store) save(tx *sql.Tx, state config.State) error {
	var err error
	exec := func(query string, args ...any) {
		if err == nil {
			_, err = tx.Exec(query, args...)
		}
	}
	exec("DELETE FROM proxy_hosts")
	exec("DELETE FROM services")
	exec("DELETE FROM backends")
	exec("DELETE FROM certificates")
	exec("DELETE FROM access_lists")
	for _, l := range state.AccessLists {
		if err == nil {
			err = saveAccessList(tx, l)
		}
	}
	for _, c := range state.Certificates {
		if err == nil {
			err = s.saveCertificate(tx, c)
		}
	}
	for _, b := range state.Backends {
		exec("INSERT INTO backends (id, name, balance, sticky, check_path, advanced) VALUES (?, ?, ?, ?, ?, ?)",
			b.ID, b.Name, b.Balance, b.Sticky, b.CheckPath, b.Advanced)
		for i, srv := range b.Servers {
			exec("INSERT INTO servers (backend_id, position, address, port, weight, tls, tls_skip_verify, state) VALUES (?, ?, ?, ?, ?, ?, ?, ?)",
				b.ID, i, srv.Address, srv.Port, srv.Weight, srv.TLS, srv.TLSSkipVerify, srv.State)
		}
	}
	for _, t := range state.Services {
		domains, e := json.Marshal(t.Domains)
		err = errors.Join(err, e)
		exec("INSERT INTO services (id, enabled, name, port, domains, backend_id, proxy_protocol, access_list_id) VALUES (?, ?, ?, ?, ?, ?, ?, nullif(?, 0))",
			t.ID, t.Enabled, t.Name, t.Port, string(domains), t.BackendID, t.ProxyProtocol, t.AccessListID)
	}
	for _, h := range state.Hosts {
		var redirect any
		if h.Redirect != nil {
			data, e := json.Marshal(h.Redirect)
			err = errors.Join(err, e)
			redirect = string(data)
		}
		exec("INSERT INTO proxy_hosts (id, enabled, backend_id, certificate_id, force_https, hsts, access_list_id, redirect) VALUES (?, ?, nullif(?, 0), nullif(?, 0), ?, ?, nullif(?, 0), ?)",
			h.ID, h.Enabled, h.BackendID, h.CertificateID, h.ForceHTTPS, h.HSTS, h.AccessListID, redirect)
		for i, d := range h.Domains {
			exec("INSERT INTO domains (name, host_id, position) VALUES (?, ?, ?)", d, h.ID, i)
		}
	}
	return err
}

// Apply is one entry in the history of config changes.
type Apply struct {
	ID       int       `json:"id"`
	Time     time.Time `json:"time"`
	Username string    `json:"username"`
	Action   string    `json:"action"`
	Error    string    `json:"error"` // empty if the change went live
}

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func record(ctx context.Context, db execer, username, action, failure string, snapshot any) error {
	_, err := db.ExecContext(ctx, "INSERT INTO applies (created_at, username, action, error, state) VALUES (?, ?, ?, ?, ?)",
		time.Now().Unix(), username, action, failure, snapshot)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, "DELETE FROM applies WHERE id <= (SELECT max(id) FROM applies) - ?", keepApplies)
	return err
}

// Applies returns the history, newest first.
func (s *Store) Applies(ctx context.Context) ([]Apply, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id, created_at, username, action, error FROM applies ORDER BY id DESC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []Apply{}
	for rows.Next() {
		var a Apply
		var created int64
		if err := rows.Scan(&a.ID, &created, &a.Username, &a.Action, &a.Error); err != nil {
			return nil, err
		}
		a.Time = time.Unix(created, 0).UTC()
		list = append(list, a)
	}
	return list, rows.Err()
}

// Snapshot returns the hosts and backends right after a successful change.
func (s *Store) Snapshot(ctx context.Context, applyID int) (config.State, error) {
	var data string
	err := s.db.QueryRowContext(ctx, "SELECT state FROM applies WHERE id = ? AND state IS NOT NULL", applyID).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return config.State{}, ErrNotFound
	} else if err != nil {
		return config.State{}, err
	}
	state := s.base
	return state, json.Unmarshal([]byte(data), &state)
}
