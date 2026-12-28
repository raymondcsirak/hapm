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
	return State{HTTPPort: 80, Hosts: []ProxyHost{
		{ID: 1, Domains: []string{"app.example.com", "*.wild.example.com"},
			Upstreams: []Upstream{{"my_app", 8080}, {"10.0.0.5", 80}}},
		{ID: 7, Domains: []string{"v6.example.com"}, Upstreams: []Upstream{{"2001:db8::1", 80}}},
	}}
}

func TestRenderGolden(t *testing.T) {
	files, err := Render(sample())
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
	files, err := Render(sample())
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
	host := func(domain, address string, port int) State {
		return State{HTTPPort: 80, Hosts: []ProxyHost{{ID: 1, Domains: []string{domain}, Upstreams: []Upstream{{address, port}}}}}
	}
	if err := host("ok.example.com", "app", 80).Validate(); err != nil {
		t.Fatalf("valid state rejected: %v", err)
	}
	for name, s := range map[string]State{
		"no HTTP port":         {},
		"newline in domain":    host("a.com x\nb.com", "app", 80),
		"trailing newline":     host("a.com\n", "app", 80),
		"space in domain":      host("a.com be_other", "app", 80),
		"upper-case domain":    host("A.com", "app", 80),
		"wildcard in middle":   host("a.*.com", "app", 80),
		"empty domain":         host("", "app", 80),
		"bare wildcard":        host("*.", "app", 80),
		"options in address":   host("a.com", "app:80 check", 80),
		"newline in address":   host("a.com", "app\nfrontend evil", 80),
		"environment variable": host("a.com", "$HOME", 80),
		"unix socket address":  host("a.com", "unix@/run/x.sock", 80),
		"port too high":        host("a.com", "app", 70000),
		"no upstream":          {HTTPPort: 80, Hosts: []ProxyHost{{ID: 1, Domains: []string{"a.com"}}}},
		"no domain":            {HTTPPort: 80, Hosts: []ProxyHost{{ID: 1, Upstreams: []Upstream{{"app", 80}}}}},
		"duplicate domain": {HTTPPort: 80, Hosts: []ProxyHost{
			{ID: 1, Domains: []string{"a.com"}, Upstreams: []Upstream{{"app", 80}}},
			{ID: 2, Domains: []string{"a.com"}, Upstreams: []Upstream{{"app", 80}}}}},
	} {
		if err := s.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
