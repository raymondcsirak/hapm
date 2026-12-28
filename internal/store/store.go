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
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"github.com/raymondcsirak/hapm/internal/config"
)

//go:embed schema.sql
var schema string

// migrations run in order, once each. Append to the list; never edit an entry
// that was released.
var migrations = []string{schema}

const keepApplies = 100

// ErrNotFound means that the requested row does not exist.
var ErrNotFound = errors.New("not found")

// InvalidError is a change that was refused before it reached HAProxy.
type InvalidError struct{ Err error }

func (e *InvalidError) Error() string { return e.Err.Error() }
func (e *InvalidError) Unwrap() error { return e.Err }

// Store is safe for concurrent use.
type Store struct {
	db       *sql.DB
	httpPort int
	// Serialises writes. A config change holds its transaction during a reload,
	// which can take longer than SQLite's busy timeout.
	mu sync.Mutex
}

// Open opens or creates the database and brings its schema up to date.
func Open(ctx context.Context, path string, httpPort int) (*Store, error) {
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
	s := &Store{db: db, httpPort: httpPort}
	if err := s.write(ctx, migrate); err != nil {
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
// apply must call commit at the end. The result has the IDs of new objects.
func (s *Store) Change(ctx context.Context, username, action string, edit func(*config.State) error,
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
	if err := edit(&state); err != nil {
		return err
	}
	state.Normalize()
	if err := assignIDs(tx, &state); err != nil {
		return err
	}
	if err := state.Validate(); err != nil {
		return &InvalidError{err}
	}
	if err := save(tx, state); err != nil {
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

// assignIDs numbers new objects. IDs of deleted objects are not used again, so
// a stale client cannot change the wrong one.
func assignIDs(tx *sql.Tx, state *config.State) error {
	last := func(table string) (id int, err error) {
		err = tx.QueryRow("SELECT seq FROM sqlite_sequence WHERE name = ?", table).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			err = nil
		}
		return id, err
	}
	backend, err := last("backends")
	if err != nil {
		return err
	}
	for i := range state.Backends {
		if state.Backends[i].ID == 0 {
			backend++
			state.Backends[i].ID = backend
		}
	}
	host, err := last("proxy_hosts")
	if err != nil {
		return err
	}
	for i := range state.Hosts {
		if state.Hosts[i].ID == 0 {
			host++
			state.Hosts[i].ID = host
		}
	}
	return nil
}

func (s *Store) load(tx *sql.Tx) (config.State, error) {
	state := config.State{HTTPPort: s.httpPort, Backends: []config.Backend{}, Hosts: []config.ProxyHost{}}
	err := each(tx, "SELECT id, name, balance FROM backends ORDER BY id", func(rows *sql.Rows) error {
		var b config.Backend
		err := rows.Scan(&b.ID, &b.Name, &b.Balance)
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
	err = each(tx, "SELECT backend_id, address, port, weight FROM servers ORDER BY backend_id, position", func(rows *sql.Rows) error {
		var id int
		var srv config.Server
		if err := rows.Scan(&id, &srv.Address, &srv.Port, &srv.Weight); err != nil {
			return err
		}
		backends[id].Servers = append(backends[id].Servers, srv)
		return nil
	})
	if err != nil {
		return state, err
	}

	err = each(tx, "SELECT id, enabled, backend_id FROM proxy_hosts ORDER BY id", func(rows *sql.Rows) error {
		var h config.ProxyHost
		err := rows.Scan(&h.ID, &h.Enabled, &h.BackendID)
		state.Hosts = append(state.Hosts, h)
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
func save(tx *sql.Tx, state config.State) error {
	var err error
	exec := func(query string, args ...any) {
		if err == nil {
			_, err = tx.Exec(query, args...)
		}
	}
	exec("DELETE FROM proxy_hosts")
	exec("DELETE FROM backends")
	for _, b := range state.Backends {
		exec("INSERT INTO backends (id, name, balance) VALUES (?, ?, ?)", b.ID, b.Name, b.Balance)
		for i, srv := range b.Servers {
			exec("INSERT INTO servers (backend_id, position, address, port, weight) VALUES (?, ?, ?, ?, ?)",
				b.ID, i, srv.Address, srv.Port, srv.Weight)
		}
	}
	for _, h := range state.Hosts {
		exec("INSERT INTO proxy_hosts (id, enabled, backend_id) VALUES (?, ?, ?)", h.ID, h.Enabled, h.BackendID)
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

// Snapshot returns the state right after a successful change.
func (s *Store) Snapshot(ctx context.Context, applyID int) (config.State, error) {
	var data string
	err := s.db.QueryRowContext(ctx, "SELECT state FROM applies WHERE id = ? AND state IS NOT NULL", applyID).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return config.State{}, ErrNotFound
	} else if err != nil {
		return config.State{}, err
	}
	state := config.State{HTTPPort: s.httpPort}
	return state, json.Unmarshal([]byte(data), &state)
}
