package config

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"flag"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

var update = flag.Bool("update", false, "rewrite the golden files")

func sample() State {
	s := State{HTTPPort: 80, HTTPSPort: 443, IPv6: true,
		Certificates: []Certificate{
			{ID: 1, Source: SourceACME, Challenge: HTTP01, Domains: []string{"secure.example.com"}, PEM: "(certificate 1)\n"},
			{ID: 2, Source: SourceACME, Challenge: HTTP01, Domains: []string{"pending.example.com"}},
			{ID: 3, Source: SourceCustom, Domains: []string{"*.example.com", "*.wild.example.com"}, PEM: "(certificate 3)\n"},
			{ID: 4, Source: SourceCustom, Domains: []string{"unused.example.com"}, PEM: "(certificate 4)\n"},
			{ID: 5, Source: SourceACME, Challenge: TLSALPN01, Domains: []string{"tls.example.com"}},
		},
		Backends: []Backend{
			{ID: 1, Name: "App", Balance: "roundrobin", Servers: []Server{{Address: "my_app", Port: 8080, Weight: 3}, {Address: "10.0.0.5", Port: 80, Weight: 1}}},
			{ID: 2, Name: "IPv6", Balance: "leastconn", Sticky: true, CheckPath: "/health?full=1", Servers: []Server{
				{Address: "2001:db8::1", Port: 80, Weight: 1}, {Address: "10.0.0.2", Port: 80, Weight: 2, State: Drain}, {Address: "10.0.0.3", Port: 80, Weight: 2, State: Maintenance}}},
			{ID: 5, Name: "Sticky by address", Balance: "source", Servers: []Server{{Address: "10.0.0.6", Port: 80, Weight: 1}}},
			{ID: 6, Name: "Cache", Balance: "uri", Advanced: "# a comment\nhttp-request set-header X-Name \"it's me\"\n  timeout server 5m # long", Servers: []Server{{Address: "10.0.0.7", Port: 80, Weight: 1}}},
			{ID: 8, Name: "HTTPS", Balance: "roundrobin", Servers: []Server{
				{Address: "app.internal", Port: 443, Weight: 1, TLS: true}, {Address: "10.0.0.9", Port: 443, Weight: 1, TLS: true, TLSSkipVerify: true}}},
			{ID: 7, Name: "Unused", Balance: "random", Servers: []Server{{Address: "10.0.0.8", Port: 80, Weight: 1}, {Address: "missing", Port: 80, Weight: 1}}},
		},
		Hosts: []ProxyHost{
			{ID: 1, Enabled: true, Domains: []string{"app.example.com", "*.apps.example.com"}, BackendID: 1},
			{ID: 2, Enabled: true, Domains: []string{"same-backend.example.com"}, BackendID: 1},
			{ID: 3, Enabled: true, Domains: []string{"v6.example.com"}, BackendID: 2},
			{ID: 4, Enabled: false, Domains: []string{"off.example.com"}, BackendID: 2},
			{ID: 5, Enabled: true, Domains: []string{"secure.example.com"}, BackendID: 8, CertificateID: 1, ForceHTTPS: true, HSTS: true},
			{ID: 6, Enabled: true, Domains: []string{"pending.example.com"}, BackendID: 1, CertificateID: 2, ForceHTTPS: true},
			{ID: 7, Enabled: true, Domains: []string{"both.example.com", "*.wild.example.com"}, BackendID: 1, CertificateID: 3, AccessListID: 2},
			{ID: 8, Enabled: true, Domains: []string{"old.example.com"}, CertificateID: 3, Redirect: &Redirect{URL: "https://new.example.com/a%20b/", Code: 301, KeepPath: true}},
			{ID: 9, Enabled: true, Domains: []string{"page.example.com"}, AccessListID: 1, Redirect: &Redirect{URL: "https://new.example.com/?a=b#c"}},
		},
		AccessLists: []AccessList{
			{ID: 1, Name: "Home", Rules: []AccessRule{{Deny, "192.168.1.66"}, {Allow, "192.168.0.0/16"}, {Allow, "fd00::/8"}}},
			{ID: 2, Name: "Home or password", SkipPassword: true, Rules: []AccessRule{{Allow, "192.168.0.0/16"}},
				Users: []AccessUser{{"ann", "$2a$05$abcdefghijklmnopqrstuuKTVcPD8Zp3zUuhMRzMyPMnW0bzL9T8C"}}},
		},
		Services: []Service{
			{ID: 1, Enabled: true, Name: "Database", Port: 5432, BackendID: 5, AccessListID: 1},
			{ID: 2, Enabled: true, Name: "Passed on", Domains: []string{"raw.example.com", "*.raw.example.com"}, BackendID: 8, ProxyProtocol: true},
			{ID: 3, Enabled: false, Name: "Off", Port: 5433, BackendID: 5},
			{ID: 4, Enabled: true, Name: "Not connected", Port: 5434},
		},
		Apps: []App{{ID: 1, Name: "Everything", Icon: "cloud"}, {ID: 2, Name: "Empty"}}}
	s.Hosts = append(s.Hosts, ProxyHost{ID: 10, Enabled: true, Domains: []string{"alone.example.com"}, CertificateID: 3})
	for i := range s.Backends {
		s.Backends[i].AppID = 1
	}
	for i := range s.Hosts {
		s.Hosts[i].AppID = 1
	}
	for i := range s.Services {
		s.Services[i].AppID = 1
	}
	s.Normalize()
	return s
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
	for line := range strings.Lines(files["maps/domains.map"] + files["maps/wildcards.map"]) {
		if host := strings.Fields(line)[1]; !strings.Contains(files["maps/backends.map"], host+" ") && !strings.Contains(files["haproxy.cfg"], "-m str "+host+" }") {
			t.Errorf("%s has no backend", host)
		}
	}
	for line := range strings.Lines(files["maps/backends.map"] + files["maps/passthrough.map"] + files["maps/passthrough-wildcards.map"]) {
		if backend := strings.Fields(line)[1]; !strings.Contains(files["haproxy.cfg"], "\nbackend "+backend+"\n") {
			t.Errorf("missing backend %s", backend)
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
		"no HTTP port":                      func(s *State) { s.HTTPPort = 0 },
		"newline in domain":                 domain("a.com x\nb.com"),
		"trailing newline":                  domain("a.com\n"),
		"space in domain":                   domain("a.com be_other"),
		"upper-case domain":                 domain("A.com"),
		"wildcard in middle":                domain("a.*.com"),
		"empty domain":                      domain(""),
		"bare wildcard":                     domain("*."),
		"options in address":                address("app:80 check"),
		"newline in address":                address("app\nfrontend evil"),
		"environment variable":              address("$HOME"),
		"unix socket address":               address("unix@/run/x.sock"),
		"port too high":                     backend(func(b *Backend) { b.Servers[0].Port = 70000 }),
		"weight too high":                   backend(func(b *Backend) { b.Servers[0].Weight = 257 }),
		"no weight":                         backend(func(b *Backend) { b.Servers[0].Weight = 0 }),
		"no server":                         backend(func(b *Backend) { b.Servers = nil }),
		"unknown balance":                   backend(func(b *Backend) { b.Balance = "roundrobin\n    option evil" }),
		"no backend name":                   backend(func(b *Backend) { b.Name = "" }),
		"newline in name":                   backend(func(b *Backend) { b.Name = "a\nb" }),
		"duplicate backend name":            backend(func(b *Backend) { b.Name = "IPv6" }),
		"duplicate backend id":              backend(func(b *Backend) { b.ID = 2 }),
		"no domain":                         func(s *State) { s.Hosts[0].Domains = nil },
		"missing app":                       func(s *State) { s.Hosts[0].AppID = 9 },
		"backend of another app":            func(s *State) { s.Hosts[0].AppID = 2 },
		"service of another app":            func(s *State) { s.Services[0].AppID = 2 },
		"no app name":                       func(s *State) { s.Apps[0].Name = "" },
		"app icon":                          func(s *State) { s.Apps[0].Icon = "<svg>" },
		"duplicate app id":                  func(s *State) { s.Apps[1].ID = 1 },
		"missing backend":                   func(s *State) { s.Hosts[0].BackendID = 99 },
		"duplicate domain":                  domain("v6.example.com"),
		"domain of disabled one":            domain("off.example.com"),
		"unknown server state":              backend(func(b *Backend) { b.Servers[0].State = "disabled" }),
		"space in check path":               backend(func(b *Backend) { b.CheckPath = "/ ver" }),
		"variable in check path":            backend(func(b *Backend) { b.CheckPath = "/$HOME" }),
		"relative check path":               backend(func(b *Backend) { b.CheckPath = "health" }),
		"service on a host port":            func(s *State) { s.Services[0].Port = 443 },
		"port used twice":                   func(s *State) { s.Services[2].Port = 5432 },
		"service with port and domain":      func(s *State) { s.Services[1].Port = 9 },
		"service with neither":              func(s *State) { s.Services[0].Port = 0 },
		"service without backend":           func(s *State) { s.Services[0].BackendID = 99 },
		"service balanced by URL":           func(s *State) { s.Services[0].BackendID = 6 },
		"passed-on domain of a secure host": func(s *State) { s.Services[1].Domains = []string{"secure.example.com"} },
		"both backend and redirect":         func(s *State) { s.Hosts[7].BackendID = 1 },
		"relative redirect":                 func(s *State) { s.Hosts[7].Redirect.URL = "/x" },
		"quote in redirect":                 func(s *State) { s.Hosts[7].Redirect.URL = "https://a.com/' code 200" },
		"space in redirect":                 func(s *State) { s.Hosts[7].Redirect.URL = "https://a.com/ x" },
		"redirect status":                   func(s *State) { s.Hosts[7].Redirect.Code = 200 },
		"kept path after a query":           func(s *State) { s.Hosts[7].Redirect.URL = "https://a.com/?b" },
		"missing access list":               func(s *State) { s.Hosts[0].AccessListID = 9 },
		"service with a password":           func(s *State) { s.Services[0].AccessListID = 2 },
		"empty access list":                 func(s *State) { s.AccessLists[0].Rules = nil },
		"access rule action":                func(s *State) { s.AccessLists[0].Rules[0].Action = "x) if TRUE" },
		"access rule source":                func(s *State) { s.AccessLists[0].Rules[0].Source = "10.0.0.0/8 }" },
		"access rule name":                  func(s *State) { s.AccessLists[0].Rules[0].Source = "example.com" },
		"space in access user":              func(s *State) { s.AccessLists[1].Users[0].Name = "a b" },
		"plain password":                    func(s *State) { s.AccessLists[1].Users[0].PasswordHash = "secret" },
		"section in advanced field":         backend(func(b *Backend) { b.Advanced = "frontend evil" }),
		"missing certificate":               func(s *State) { s.Hosts[0].CertificateID = 99 },
		"uncovered domain":                  func(s *State) { s.Hosts[0].CertificateID = 1 },
		"forced without HTTPS":              func(s *State) { s.Hosts[0].ForceHTTPS = true },
		"HSTS without force":                func(s *State) { s.Hosts[4].ForceHTTPS = false },
		"wildcard by HTTP":                  func(s *State) { s.Certificates[1].Domains = []string{"*.example.com"} },
		"wildcard by HTTPS":                 func(s *State) { s.Certificates[4].Domains = []string{"*.example.com"} },
		"DNS without account":               func(s *State) { s.Certificates[1].Challenge = DNS01 },
		"unknown challenge":                 func(s *State) { s.Certificates[1].Challenge = "x" },
		"newline in certificate domain":     func(s *State) { s.Certificates[1].Domains = []string{"a.com 1\nb.com"} },
	} {
		s := sample()
		change(&s)
		if err := s.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestChallengeDomains(t *testing.T) {
	s := sample()
	s.Certificates[1].Domains = []string{"www.pending.example.com", "pending.example.com", "secure.example.com"}
	files, err := Render(s, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := files["maps/acme.map"], "secure.example.com 1\nwww.pending.example.com 1\npending.example.com 1\n"; got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	if got, want := files["maps/acme-tls.map"], "tls.example.com 1\n"; got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

// The HTTPS port must be open for the challenge before anything is served there.
func TestTLSChallengeOpensPort(t *testing.T) {
	s := State{HTTPPort: 80, HTTPSPort: 443, Certificates: []Certificate{{ID: 1, Source: SourceACME, Challenge: TLSALPN01, Domains: []string{"a.test"}}}}
	files, err := Render(s, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(s.Ports(), 443) || !strings.Contains(files["haproxy.cfg"], "bind :443\n") {
		t.Errorf("port 443 is closed: %v\n%s", s.Ports(), files["haproxy.cfg"])
	}
	s.Certificates[0].Challenge = HTTP01
	if slices.Contains(s.Ports(), 443) {
		t.Error("port 443 is open for nothing")
	}
}

func TestCovers(t *testing.T) {
	c := Certificate{Domains: []string{"example.com", "*.example.com"}}
	for domain, want := range map[string]bool{"example.com": true, "a.example.com": true, "*.example.com": true, "a.b.example.com": false, "*.a.example.com": false, "com": false} {
		if c.Covers(domain) != want {
			t.Errorf("Covers(%q) = %v", domain, !want)
		}
	}
}

func TestSetPEM(t *testing.T) {
	chain, key := selfSigned(t, "Shop.example.com", "*.example.com")
	_, otherKey := selfSigned(t, "other.example.com")
	var c Certificate
	for name, pair := range map[string][2]string{"wrong key": {chain, otherKey}, "no key": {chain, ""}, "no certificate": {"", key}, "swapped": {key, chain}} {
		if err := c.SetPEM(pair[0], pair[1]); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := c.SetPEM("some text\n"+chain, key); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(c.PEM, "some text") || strings.Join(c.Domains, " ") != "shop.example.com *.example.com" {
		t.Errorf("got %v\n%s", c.Domains, c.PEM)
	}
	if left := time.Until(c.RenewAt()); left < 59*24*time.Hour || left > 61*24*time.Hour {
		t.Errorf("a certificate for 90 days is renewed after %v", left)
	}
}

func selfSigned(t *testing.T, domains ...string) (chain, key string) {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	c := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: domains, NotBefore: time.Now(), NotAfter: time.Now().Add(90 * 24 * time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, c, c, k.Public(), k)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})), string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}))
}

func TestAdvancedLines(t *testing.T) {
	for in, want := range map[string]string{
		"":                                  "",
		"  # only a comment":                "",
		"timeout  server\t30s":              "timeout server 30s",
		`http-request set-header X "a b"`:   `http-request set-header X 'a b'`,
		`http-request set-header X it\'s`:   `http-request set-header X 'it'\''s'`,
		`http-request set-header X '$HOME'`: `http-request set-header X '$HOME'`,
		`"timeout" server 1s # x`:           "timeout server 1s",
		"http-request set-header X-IP %[src] if { path_beg /a }": "http-request set-header X-IP %[src] if { path_beg /a }",
		"http-request set-var(txn.x) path":                       "http-request set-var(txn.x) path",
		"acl heatmap path_beg /heatmap(1)":                       "acl heatmap path_beg /heatmap(1)",
	} {
		lines, err := advancedLines(in)
		if got := strings.Join(lines, "\n"); err != nil || got != want {
			t.Errorf("%q: got %q, %v", in, got, err)
		}
	}
	for _, in := range []string{
		"frontend evil", `"frontend" evil`, `f\rontend evil`, `fr"onten"d evil`, "bind :99", "server x 1.2.3.4:5", "stats enable",
		"http-request lua.x", "http-request use-service prometheus-exporter", "http-request return file /data/secret.key",
		"http-request deny content-type a/b file /data/secret.key", `http-request deny "fi"le /x`, "http-request deny errorfile /x",
		"acl a src -f /etc/passwd", "acl a path,map(/etc/passwd) x", "acl a path,map_reg_int(/etc/passwd) x", "acl a lua.x() 1",
		"http-request set-header X %[env(HAPM_METRICS_TOKEN)]", `http-request set-header X "$HOME"`, `http-request set-header X "${HOME}"`,
		`http-request set-header X "a`, `http-request set-header X a\`, `http-request set-header X a\nb`, "http-request", "timeout server 1s\x00",
		"http-request set-var(proc.x) path", "timeout server 1s\rfrontend evil", "option httplog",
	} {
		if lines, err := advancedLines(in); err == nil {
			t.Errorf("%q was accepted as %q", in, lines)
		}
	}
}

func TestBackendNames(t *testing.T) {
	s := State{Apps: []App{{ID: 1, Name: "Shop"}}, Backends: []Backend{{ID: 1, AppID: 1, Name: "Shop"}, {ID: 2, AppID: 1}, {ID: 3, AppID: 1}, {ID: 4}}}
	s.Normalize()
	if got := []string{s.Backends[1].Name, s.Backends[2].Name, s.Backends[3].Name}; strings.Join(got, ",") != "Shop 2,Shop 3,Backend" {
		t.Errorf("got %q", got)
	}
}

func TestChangedApp(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*State)
		want   int
	}{
		"nothing":     {func(*State) {}, 0},
		"certificate": {func(s *State) { s.Certificates = nil }, 0},
		"backend":     {func(s *State) { s.Backends[0].Balance = "source" }, 1},
		"name":        {func(s *State) { s.Apps[1].Name = "x" }, 2},
		"new app":     {func(s *State) { s.Apps = append(s.Apps, App{ID: 3, Name: "x"}) }, 3},
		"deleted app": {func(s *State) { s.RemoveApp(1) }, 1},
		"two apps":    {func(s *State) { s.Apps[0].Name, s.Apps[1].Name = "x", "y" }, 0},
	} {
		s := sample()
		c.change(&s)
		if got := ChangedApp(sample(), s); got != c.want {
			t.Errorf("%s: got %d, want %d", name, got, c.want)
		}
	}
}

// Snapshots from before there were apps have none.
func TestRestoreWithoutApps(t *testing.T) {
	old := State{
		Backends: []Backend{{ID: 1, Name: "Kept"}, {ID: 2, Name: "Gone since"}, {ID: 3, Name: "Kept too"}},
		Hosts: []ProxyHost{{ID: 1, Domains: []string{"a.test"}, BackendID: 2}, {ID: 2, Domains: []string{"b.test"}, BackendID: 2},
			{ID: 3, Domains: []string{"old.test"}, Redirect: &Redirect{}}, {ID: 4, Domains: []string{"older.test"}, Redirect: &Redirect{}}},
		Services: []Service{{ID: 1, BackendID: 2}},
	}
	s := State{NextAppID: 9, Apps: []App{{ID: 5, Name: "Renamed", Icon: "cloud"}, {ID: 6, Name: "Page"}, {ID: 7, Name: "New"}},
		Backends: []Backend{{ID: 1, AppID: 5}, {ID: 3, AppID: 5}}, Hosts: []ProxyHost{{ID: 3, AppID: 6}}}
	s.Restore(old)
	if want := []App{{ID: 5, Name: "Renamed", Icon: "cloud"}, {ID: 9, Name: "Gone since"}, {ID: 6, Name: "Page"}, {ID: 10, Name: "older.test"}}; !slices.Equal(s.Apps, want) {
		t.Errorf("apps: got %+v, want %+v", s.Apps, want)
	}
	got := []int{s.Backends[0].AppID, s.Backends[1].AppID, s.Backends[2].AppID, s.Hosts[0].AppID, s.Hosts[1].AppID, s.Hosts[2].AppID, s.Hosts[3].AppID, s.Services[0].AppID}
	if !slices.Equal(got, []int{5, 9, 5, 9, 9, 6, 10, 9}) {
		t.Errorf("got %v", got)
	}
}
