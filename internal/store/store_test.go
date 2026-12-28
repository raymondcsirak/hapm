package store

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/raymondcsirak/hapm/internal/config"
)

var base = config.State{HTTPPort: 80, HTTPSPort: 443}

func open(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(t.Context(), path, base)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func applyOK(_ context.Context, _ config.State, commit func() error) error { return commit() }

func add(name, domain string) func(*config.State) (string, error) {
	return func(s *config.State) (string, error) {
		id := s.AddBackend(config.Backend{Name: name, Servers: []config.Server{{Address: "App", Port: 80}, {Address: "10.0.0.1", Port: 81, Weight: 9}}})
		s.AddHost(config.ProxyHost{Enabled: true, Domains: []string{domain, "a." + domain}, BackendID: id})
		return "add " + name, nil
	}
}

func state(t *testing.T, s *Store) config.State {
	t.Helper()
	st, err := s.State(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func TestStateSurvivesReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hapm.db")
	s := open(t, path)
	if err := s.Change(t.Context(), "me", add("one", "One.test"), applyOK); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateFirstUser(t.Context(), "me", "correct horse"); err != nil {
		t.Fatal(err)
	}
	token, err := s.Login(t.Context(), "me", "correct horse")
	if err != nil {
		t.Fatal(err)
	}
	s.Close()

	s = open(t, path)
	want := config.State{HTTPPort: 80, HTTPSPort: 443, NextBackendID: 2, NextHostID: 2, NextServiceID: 1, NextAccessListID: 1, AccessLists: []config.AccessList{}, NextCertificateID: 1, Certificates: []config.Certificate{},
		Backends: []config.Backend{{ID: 1, Name: "one", Balance: "roundrobin", Servers: []config.Server{{Address: "app", Port: 80, Weight: 1, State: "active"}, {Address: "10.0.0.1", Port: 81, Weight: 9, State: "active"}}}},
		Hosts:    []config.ProxyHost{{ID: 1, Enabled: true, Domains: []string{"one.test", "a.one.test"}, BackendID: 1}}, Services: []config.Service{}}
	if got := state(t, s); !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
	if name, err := s.SessionUser(t.Context(), token); name != "me" || err != nil {
		t.Errorf("session: got %q, %v", name, err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("database mode: %v, %v", info.Mode(), err)
	}
}

func TestFailedChangeIsNotSaved(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "hapm.db"))
	if err := s.Change(t.Context(), "me", add("one", "one.test"), applyOK); err != nil {
		t.Fatal(err)
	}
	before := state(t, s)

	boom := errors.New("haproxy said no")
	err := s.Change(t.Context(), "me", add("two", "two.test"), func(context.Context, config.State, func() error) error { return boom })
	if !errors.Is(err, boom) {
		t.Errorf("got %v, want %v", err, boom)
	}
	var invalid *InvalidError
	err = s.Change(t.Context(), "me", add("three", "one.test"), func(context.Context, config.State, func() error) error {
		t.Error("an invalid state reached HAProxy")
		return nil
	})
	if !errors.As(err, &invalid) {
		t.Errorf("got %v, want an InvalidError", err)
	}

	if got := state(t, s); !reflect.DeepEqual(got, before) {
		t.Errorf("got %+v, want %+v", got, before)
	}
	list, err := s.Applies(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].Error != boom.Error() || list[1].Error != "" {
		t.Errorf("history: %+v", list)
	}
	if _, err := s.Snapshot(t.Context(), list[0].ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("a failed change has a snapshot: %v", err)
	}
}

// A caller that goes away must not leave HAProxy and the database different.
func TestChangeOutlivesItsCaller(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "hapm.db"))
	ctx, cancel := context.WithCancel(t.Context())
	err := s.Change(ctx, "me", add("one", "one.test"), func(_ context.Context, _ config.State, commit func() error) error {
		cancel()
		return commit()
	})
	if err != nil || len(state(t, s).Hosts) != 1 {
		t.Errorf("change lost: %v", err)
	}
}

func TestIDsAreNotReused(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "hapm.db"))
	empty := func(st *config.State) (string, error) { st.Hosts, st.Backends = nil, nil; return "empty", nil }
	for _, edit := range []func(*config.State) (string, error){add("one", "one.test"), empty} {
		if err := s.Change(t.Context(), "me", edit, applyOK); err != nil {
			t.Fatal(err)
		}
	}
	err := s.Change(t.Context(), "me", func(st *config.State) (string, error) {
		st.AddBackend(config.Backend{Name: "new", Servers: []config.Server{{Address: "app", Port: 80}}})
		return "new", nil
	}, applyOK)
	if err != nil {
		t.Fatal(err)
	}
	if id := state(t, s).Backends[0].ID; id != 2 {
		t.Errorf("got id %d, want 2", id)
	}
}

func TestRefusesNewerDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hapm.db")
	s := open(t, path)
	if _, err := s.db.Exec("PRAGMA user_version = 999"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if _, err := Open(t.Context(), path, base); err == nil || !strings.Contains(err.Error(), "newer") {
		t.Errorf("got %v", err)
	}
}

func TestUsers(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "hapm.db"))
	if err := s.CreateFirstUser(t.Context(), "me", "correct horse"); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateFirstUser(t.Context(), "you", "correct horse"); !errors.Is(err, ErrSetupDone) {
		t.Errorf("second first user: %v", err)
	}
	for _, c := range [][2]string{{"me", "wrong"}, {"you", "correct horse"}} {
		if _, err := s.Login(t.Context(), c[0], c[1]); !errors.Is(err, ErrBadLogin) {
			t.Errorf("%v: %v", c, err)
		}
	}
	token, err := s.Login(t.Context(), "me", "correct horse")
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.Login(t.Context(), "me", "correct horse")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ChangePassword(t.Context(), "me", "wrong", "battery staple", token); !errors.Is(err, ErrBadLogin) {
		t.Errorf("password changed without the old one: %v", err)
	}
	if err := s.ChangePassword(t.Context(), "me", "correct horse", "battery staple", token); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Login(t.Context(), "me", "correct horse"); !errors.Is(err, ErrBadLogin) {
		t.Errorf("the old password still works: %v", err)
	}
	if _, err := s.SessionUser(t.Context(), other); !errors.Is(err, ErrNotFound) {
		t.Errorf("another session survived the change: %v", err)
	}
	if name, err := s.SessionUser(t.Context(), token); name != "me" {
		t.Errorf("the current session ended: %v", err)
	}
	if err := s.Logout(t.Context(), token); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SessionUser(t.Context(), token); !errors.Is(err, ErrNotFound) {
		t.Errorf("session works after logout: %v", err)
	}
}

func TestResetPassword(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "hapm.db"))
	if _, _, err := s.ResetPassword(t.Context(), ""); !errors.Is(err, ErrNotFound) {
		t.Errorf("reset without a user: %v", err)
	}
	if err := s.CreateFirstUser(t.Context(), "me", "correct horse"); err != nil {
		t.Fatal(err)
	}
	token, err := s.Login(t.Context(), "me", "correct horse")
	if err != nil {
		t.Fatal(err)
	}
	name, password, err := s.ResetPassword(t.Context(), "")
	if err != nil || name != "me" {
		t.Fatalf("got %q, %v", name, err)
	}
	if _, err := s.SessionUser(t.Context(), token); !errors.Is(err, ErrNotFound) {
		t.Errorf("a session survived the reset: %v", err)
	}
	if _, err := s.Login(t.Context(), name, password); err != nil {
		t.Errorf("the new password does not work: %v", err)
	}
}

// A login that checked the old password must not get a session after a reset.
func TestLoginDuringReset(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "hapm.db"))
	if err := s.CreateFirstUser(t.Context(), "me", "correct horse"); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock() // holds the login back after its password check
	result := make(chan error)
	go func() {
		_, err := s.Login(t.Context(), "me", "correct horse")
		result <- err
	}()
	time.Sleep(time.Second)
	if _, err := s.db.Exec("UPDATE users SET password_hash = 'new'"); err != nil {
		t.Error(err)
	}
	s.mu.Unlock()
	if err := <-result; !errors.Is(err, ErrBadLogin) {
		t.Errorf("got %v, want %v", err, ErrBadLogin)
	}
}

// Opens a database as the first version left it.
func TestUpgrade(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hapm.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{schema, "PRAGMA user_version = 1", `
		INSERT INTO backends (id, name, balance) VALUES (3, 'App', 'roundrobin');
		INSERT INTO servers VALUES (3, 0, 'app', 80, 1);
		INSERT INTO proxy_hosts (id, enabled, backend_id) VALUES (4, 1, 3), (9, 1, 3);
		INSERT INTO domains VALUES ('a.test', 4, 0), ('b.test', 4, 1);
		DELETE FROM proxy_hosts WHERE id = 9;`} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()

	s := open(t, path)
	got := state(t, s)
	if len(got.Hosts) != 1 || strings.Join(got.Hosts[0].Domains, " ") != "a.test b.test" || got.Hosts[0].BackendID != 3 || got.NextHostID != 10 {
		t.Errorf("got %+v", got)
	}
	if err := got.Validate(); err != nil {
		t.Error(err)
	}
	err = s.Change(t.Context(), "me", func(st *config.State) (string, error) {
		st.AddHost(config.ProxyHost{Domains: []string{"c.test"}, Redirect: &config.Redirect{URL: "https://a.test"}})
		return "x", nil
	}, func(_ context.Context, _ config.State, commit func() error) error { return commit() })
	if err != nil {
		t.Fatal(err)
	}
	if h := state(t, s).Hosts; len(h) != 2 || h[1].ID != 10 || h[1].Redirect.URL != "https://a.test" {
		t.Errorf("got %+v", h)
	}
}
