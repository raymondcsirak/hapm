package config

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "rewrite the golden files")

func sample() State {
	return State{HTTPPort: 80,
		Backends: []Backend{
			{ID: 1, Name: "App", Balance: "roundrobin", Servers: []Server{{"my_app", 8080, 3}, {"10.0.0.5", 80, 1}}},
			{ID: 2, Name: "IPv6", Balance: "leastconn", Servers: []Server{{"2001:db8::1", 80, 1}}},
			{ID: 5, Name: "Sticky by address", Balance: "source", Servers: []Server{{"10.0.0.6", 80, 1}}},
			{ID: 6, Name: "Cache", Balance: "uri", Servers: []Server{{"10.0.0.7", 80, 1}}},
			{ID: 7, Name: "Unused", Balance: "random", Servers: []Server{{"10.0.0.8", 80, 1}, {"missing", 80, 1}}},
		},
		Hosts: []ProxyHost{
			{ID: 1, Enabled: true, Domains: []string{"app.example.com", "*.wild.example.com"}, BackendID: 1},
			{ID: 2, Enabled: true, Domains: []string{"same-backend.example.com"}, BackendID: 1},
			{ID: 3, Enabled: true, Domains: []string{"v6.example.com"}, BackendID: 2},
			{ID: 4, Enabled: false, Domains: []string{"off.example.com"}, BackendID: 2},
		}}
}

func TestRenderGolden(t *testing.T) {
	files, err := Render(sample(), map[string]bool{"missing": true})
	if err != nil {
		t.Fatal(err)
	}
	for name, got := range files {
		path := filepath.Join("testdata", name)
		if *update {
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		want, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if got != string(want) {
			t.Errorf("%s differs from the golden file; run with -update and review the diff\n%s", name, got)
		}
	}
}

// haproxy -c accepts maps that point to missing backends, so check it here.
func TestMapTargetsExist(t *testing.T) {
	files, err := Render(sample(), map[string]bool{"missing": true})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"maps/hosts.map", "maps/wildcards.map"} {
		for line := range strings.Lines(files[name]) {
			backend := strings.Fields(line)[1]
			if !strings.Contains(files["haproxy.cfg"], "\nbackend "+backend+"\n") {
				t.Errorf("%s points to missing backend %s", name, backend)
			}
		}
	}
}

func TestValidateRejects(t *testing.T) {
	if err := sample().Validate(); err != nil {
		t.Fatalf("valid state rejected: %v", err)
	}
	backend := func(change func(*Backend)) func(*State) { return func(s *State) { change(&s.Backends[0]) } }
	address := func(a string) func(*State) { return backend(func(b *Backend) { b.Servers[0].Address = a }) }
	domain := func(d string) func(*State) { return func(s *State) { s.Hosts[0].Domains = []string{d} } }
	for name, change := range map[string]func(*State){
		"no HTTP port":           func(s *State) { s.HTTPPort = 0 },
		"newline in domain":      domain("a.com x\nb.com"),
		"trailing newline":       domain("a.com\n"),
		"space in domain":        domain("a.com be_other"),
		"upper-case domain":      domain("A.com"),
		"wildcard in middle":     domain("a.*.com"),
		"empty domain":           domain(""),
		"bare wildcard":          domain("*."),
		"options in address":     address("app:80 check"),
		"newline in address":     address("app\nfrontend evil"),
		"environment variable":   address("$HOME"),
		"unix socket address":    address("unix@/run/x.sock"),
		"port too high":          backend(func(b *Backend) { b.Servers[0].Port = 70000 }),
		"weight too high":        backend(func(b *Backend) { b.Servers[0].Weight = 257 }),
		"no weight":              backend(func(b *Backend) { b.Servers[0].Weight = 0 }),
		"no server":              backend(func(b *Backend) { b.Servers = nil }),
		"unknown balance":        backend(func(b *Backend) { b.Balance = "roundrobin\n    option evil" }),
		"no backend name":        backend(func(b *Backend) { b.Name = "" }),
		"newline in name":        backend(func(b *Backend) { b.Name = "a\nb" }),
		"duplicate backend name": backend(func(b *Backend) { b.Name = "IPv6" }),
		"duplicate backend id":   backend(func(b *Backend) { b.ID = 2 }),
		"no domain":              func(s *State) { s.Hosts[0].Domains = nil },
		"missing backend":        func(s *State) { s.Hosts[0].BackendID = 99 },
		"duplicate domain":       domain("v6.example.com"),
		"domain of disabled one": domain("off.example.com"),
	} {
		s := sample()
		change(&s)
		if err := s.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
