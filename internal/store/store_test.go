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
		app := s.AddApp(config.App{Name: name})
		id := s.AddBackend(config.Backend{AppID: app, Name: name, Servers: []config.Server{{Address: "App", Port: 80}, {Address: "10.0.0.1", Port: 81, Weight: 9}}})
		s.AddHost(config.ProxyHost{AppID: app, Enabled: true, Domains: []string{domain, "a." + domain}, BackendID: id})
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
	want := config.State{HTTPPort: 80, HTTPSPort: 443, Revision: 1, NextAppID: 2, NextBackendID: 2, NextHostID: 2, NextServiceID: 1, NextAccessListID: 1, AccessLists: []config.AccessList{}, NextCertificateID: 1, Certificates: []config.Certificate{},
		Apps:     []config.App{{ID: 1, Name: "one"}},
		Backends: []config.Backend{{ID: 1, AppID: 1, Name: "one", Balance: "roundrobin", Servers: []config.Server{{Address: "app", Port: 80, Weight: 1, State: "active"}, {Address: "10.0.0.1", Port: 81, Weight: 9, State: "active"}}}},
		Hosts:    []config.ProxyHost{{ID: 1, AppID: 1, Enabled: true, Domains: []string{"one.test", "a.one.test"}, BackendID: 1}}, Services: []config.Service{}}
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
		st.AddBackend(config.Backend{AppID: 1, Name: "new", Servers: []config.Server{{Address: "app", Port: 80}}})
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
		INSERT INTO applies (created_at, username, action, error, state) VALUES (1, 'me', 'old', '',
			'{"backends": [{"id": 3, "name": "Before", "balance": "random", "servers": [{"address": "app", "port": 80, "weight": 1, "state": "active"}]}],
			  "hosts": [{"id": 4, "enabled": true, "domains": ["a.test"], "backend_id": 3}], "services": []}');
		DELETE FROM proxy_hosts WHERE id = 9;`} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()

	s := open(t, path)
	got := state(t, s)
	if len(got.Hosts) != 1 || strings.Join(got.Hosts[0].Domains, " ") != "a.test b.test" || got.Hosts[0].BackendID != 3 || got.Hosts[0].AppID != 3 || got.Backends[0].AppID != 3 || got.Apps[0] != (config.App{ID: 3, Name: "App"}) || got.NextHostID != 10 {
		t.Errorf("got %+v", got)
	}
	if err := got.Validate(); err != nil {
		t.Error(err)
	}
	err = s.Change(t.Context(), "me", func(st *config.State) (string, error) {
		st.AddHost(config.ProxyHost{AppID: 3, Domains: []string{"c.test"}, Redirect: &config.Redirect{URL: "https://a.test"}})
		return "x", nil
	}, func(_ context.Context, _ config.State, commit func() error) error { return commit() })
	if err != nil {
		t.Fatal(err)
	}
	if h := state(t, s).Hosts; len(h) != 2 || h[1].ID != 10 || h[1].Redirect.URL != "https://a.test" {
		t.Errorf("got %+v", h)
	}
	// Back to a snapshot that knows no apps.
	if err := s.Undo(t.Context(), "me", 2, applyOK); err != nil {
		t.Fatal(err)
	}
	if got := state(t, s); len(got.Hosts) != 1 || got.Hosts[0].AppID != 3 || got.Backends[0].Name != "Before" || got.Apps[0].Name != "App" {
		t.Errorf("got %+v", got)
	}
}

// Everything that shares a backend becomes one app.
func TestUpgradeToApps(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hapm.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{schema, schema2, schema3, schema4, schema5, "PRAGMA user_version = 5", `
		INSERT INTO backends (id, name, balance) VALUES (2, 'Shop', 'roundrobin'), (5, 'Database', 'leastconn'), (8, 'Unused', 'random');
		INSERT INTO servers (backend_id, position, address, port, weight) VALUES (2, 0, 'shop', 80, 1), (5, 0, 'db', 5432, 1), (8, 0, 'x', 1, 1);
		INSERT INTO access_lists (id, name, rules, users, skip_password) VALUES (1, 'Home', '[{"action": "allow", "source": "10.0.0.0/8"}]', '[]', 0);
		INSERT INTO proxy_hosts (id, enabled, backend_id, force_https, hsts, access_list_id, redirect) VALUES
			(1, 1, 2, 0, 0, NULL, NULL), (3, 0, 2, 0, 0, 1, NULL), (4, 1, NULL, 0, 0, NULL, '{"url": "https://shop.test", "code": 301, "keep_path": true}');
		INSERT INTO domains VALUES ('shop.test', 1, 0), ('www.shop.test', 3, 0), ('old.test', 4, 0), ('older.test', 4, 1);
		INSERT INTO services (id, enabled, name, port, domains, backend_id, proxy_protocol, access_list_id) VALUES
			(6, 1, 'Raw shop', 9000, '[]', 2, 0, NULL), (7, 1, 'Postgres', 5432, '[]', 5, 1, 1), (9, 1, 'x', 1, '[]', 5, 0, NULL);
		DELETE FROM services WHERE id = 9;`} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()

	s := open(t, path)
	got := state(t, s)
	if err := got.Validate(); err != nil {
		t.Error(err)
	}
	if want := []config.App{{ID: 2, Name: "Shop"}, {ID: 5, Name: "Database"}, {ID: 8, Name: "Unused"}, {ID: 12, Name: "old.test"}}; !reflect.DeepEqual(got.Apps, want) {
		t.Errorf("apps: got %+v, want %+v", got.Apps, want)
	}
	apps := []int{}
	for _, h := range got.Hosts {
		apps = append(apps, h.AppID)
	}
	for _, v := range got.Services {
		apps = append(apps, v.AppID)
	}
	if want := []int{2, 2, 12, 2, 5}; !reflect.DeepEqual(apps, want) {
		t.Errorf("got %v, want %v", apps, want)
	}
	if want := (config.Service{ID: 7, AppID: 5, Enabled: true, Name: "Postgres", Port: 5432, Domains: []string{}, BackendID: 5, ProxyProtocol: true, AccessListID: 1}); !reflect.DeepEqual(got.Services[1], want) {
		t.Errorf("got %+v, want %+v", got.Services[1], want)
	}
	if got.NextAppID != 13 || got.NextServiceID != 10 {
		t.Errorf("next ids: %d, %d", got.NextAppID, got.NextServiceID)
	}
}

func TestUndo(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "hapm.db"))
	change := func(edit func(*config.State) (string, error)) {
		t.Helper()
		if err := s.Change(t.Context(), "me", edit, applyOK); err != nil {
			t.Fatal(err)
		}
	}
	// check returns the ID that can be undone, or 0.
	check := func(newest string, apps ...string) (id int) {
		t.Helper()
		names := []string{}
		for _, a := range state(t, s).Apps {
			names = append(names, a.Name)
		}
		list, err := s.Applies(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if strings.Join(names, " ") != strings.Join(apps, " ") || list[0].Action != newest {
			t.Errorf("after %q: apps are %q, want %q", list[0].Action, names, apps)
		}
		for _, a := range list {
			if a.Undo {
				id = a.ID
			}
		}
		return id
	}
	undo := func(id int) {
		t.Helper()
		if err := s.Undo(t.Context(), "me", id, applyOK); err != nil {
			t.Fatal(err)
		}
	}
	fails := func(context.Context, config.State, func() error) error { return errors.New("port in use") }
	if err := s.Change(t.Context(), "me", add("zero", "zero.test"), fails); err == nil {
		t.Fatal("want an error")
	}
	if id := check("add zero"); id != 0 {
		t.Errorf("can undo %d after a failed first change", id)
	}
	change(add("one", "one.test"))
	change(add("two", "two.test"))
	// Not in the snapshot, so undo passes over it.
	change(func(st *config.State) (string, error) {
		st.AddAccessList(config.AccessList{Name: "Home", Rules: []config.AccessRule{{Action: "allow", Source: "10.0.0.1"}}})
		return "list", nil
	})
	if err := s.Undo(t.Context(), "me", 1, applyOK); !errors.Is(err, ErrNothingToUndo) {
		t.Errorf("undid an older change: %v", err)
	}
	if err := s.SetLayout(t.Context(), 2, map[string]Position{"h2": {1, 2}}); err != nil {
		t.Fatal(err)
	}
	undo(check("list", "one", "two"))
	undo(check("Undo: add two", "one"))
	if id := check("Undo: add one"); id != 0 {
		t.Errorf("change %d can be undone, but nothing is left", id)
	}
	if n := len(state(t, s).AccessLists); n != 1 {
		t.Errorf("%d access lists", n)
	}
	change(add("three", "three.test"))
	change(func(st *config.State) (string, error) { st.RemoveApp(3); return "remove", nil })
	undo(check("remove"))
	undo(check("Undo: remove", "three"))
	check("Undo: add three")
	if err := s.Undo(t.Context(), "me", 0, applyOK); !errors.Is(err, ErrNothingToUndo) {
		t.Errorf("got %v", err)
	}
	if l, err := s.Layouts(t.Context()); err != nil || l[2]["h2"] != (Position{1, 2}) {
		t.Errorf("the layout of a deleted app is gone: %v, %v", l, err)
	}
	if err := s.SetLayout(t.Context(), 2, nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("got %v", err)
	}
}

// Accounts from when HAPM had other DNS providers stay, and can get a token.
func TestOldDNSAccounts(t *testing.T) {
	s, err := Open(t.Context(), filepath.Join(t.TempDir(), "hapm.db"), config.State{HTTPPort: 80, HTTPSPort: 443})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for provider, settings := range map[string]string{"cloudflare": `{"CF_DNS_API_TOKEN": "old"}`, "hetzner": `{"HETZNER_API_TOKEN": "x"}`} {
		if _, err := s.db.Exec("INSERT INTO dns_credentials (name, provider, config) VALUES (?, ?, ?)", provider, provider, s.box.seal([]byte(settings))); err != nil {
			t.Fatal(err)
		}
	}
	tokens := func() map[string]string {
		t.Helper()
		list, err := s.DNSCredentials(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		tokens := map[string]string{}
		for _, c := range list {
			tokens[c.Name] = c.Token
			if _, err := s.SaveDNSCredential(t.Context(), DNSCredential{ID: c.ID, Name: c.Name, Token: "new"}); err != nil {
				t.Fatal(err)
			}
		}
		return tokens
	}
	if got := tokens(); got["cloudflare"] != "old" || got["hetzner"] != "" {
		t.Errorf("before: %v", got)
	}
	if got := tokens(); got["cloudflare"] != "new" || got["hetzner"] != "new" {
		t.Errorf("after: %v", got)
	}
}
