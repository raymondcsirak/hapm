package api

import (
	"cmp"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/raymondcsirak/hapm/internal/apply"
	"github.com/raymondcsirak/hapm/internal/config"
	"github.com/raymondcsirak/hapm/internal/store"
	"github.com/raymondcsirak/hapm/internal/traffic"
)

// caller sends requests as one browser.
type caller struct {
	t    *testing.T
	url  string
	http *http.Client
	// revision is the last one that an answer showed.
	revision string
}

func newCaller(t *testing.T, s *Server) *caller {
	t.Helper()
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &caller{t, srv.URL + "/api/v1", &http.Client{Jar: jar, Timeout: 30 * time.Second}, ""}
}

func (c *caller) do(want int, method, path, body string, headers ...string) string {
	c.t.Helper()
	req, err := http.NewRequest(method, c.url+path, strings.NewReader(body))
	if err != nil {
		c.t.Fatal(err)
	}
	for i := 0; i < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	res, err := c.http.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	c.revision = cmp.Or(res.Header.Get(revisionHeader), c.revision)
	out, _ := io.ReadAll(res.Body)
	if res.StatusCode != want {
		c.t.Errorf("%s %s: got %d %s, want %d", method, path, res.StatusCode, out, want)
	}
	return string(out)
}

const (
	setupBody = `{"token": "secret", "username": "me", "password": "correct horse"}`
	loginBody = `{"username": "me", "password": "correct horse"}`
)

func newServer(t *testing.T, httpPort int, p *apply.Pipeline) *Server {
	t.Helper()
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "hapm.db"), config.State{HTTPPort: httpPort, HTTPSPort: httpPort + 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return &Server{Store: db, Pipeline: p, SetupToken: "secret", Certificates: new(wakes), Traffic: &traffic.Recorder{},
		UI: fstest.MapFS{"index.html": {Data: []byte("the UI")}}}
}

func TestSetupAndLogin(t *testing.T) {
	c := newCaller(t, newServer(t, 80, nil))
	if got := c.do(200, "GET", "/setup", ""); !strings.Contains(got, "true") {
		t.Errorf("setup not needed: %s", got)
	}
	c.do(403, "POST", "/setup", strings.Replace(setupBody, "secret", "guess", 1))
	c.do(422, "POST", "/setup", strings.Replace(setupBody, "correct horse", "short", 1))
	c.do(401, "GET", "/me", "")
	c.do(200, "POST", "/setup", setupBody)
	c.do(200, "GET", "/me", "")
	c.do(403, "PUT", "/password", `{"current": "wrong", "new": "battery staple"}`)
	c.do(422, "PUT", "/password", `{"current": "correct horse", "new": "short"}`)
	c.do(204, "PUT", "/password", `{"current": "correct horse", "new": "battery staple"}`)
	c.do(204, "PUT", "/password", `{"current": "battery staple", "new": "correct horse"}`)
	c.do(409, "POST", "/setup", setupBody)
	if got := c.do(200, "GET", "/setup", ""); !strings.Contains(got, "false") {
		t.Errorf("setup still needed: %s", got)
	}
	c.do(403, "POST", "/logout", "", "Sec-Fetch-Site", "cross-site")
	c.do(204, "POST", "/logout", "")
	c.do(401, "GET", "/me", "")

	c.do(200, "POST", "/login", loginBody)
	for range loginAttempts {
		c.do(401, "POST", "/login", `{"username": "me", "password": "wrong"}`)
	}
	c.do(429, "POST", "/login", loginBody)
}

func TestEveryRouteNeedsLoginAndIsDocumented(t *testing.T) {
	s := newServer(t, 80, nil)
	c := newCaller(t, s)
	documented := 0
	for line := range strings.Lines(string(spec)) {
		for _, method := range []string{"get", "post", "put", "delete"} {
			if line == "    "+method+":\n" {
				documented++
			}
		}
	}
	if documented != len(s.routes()) {
		t.Errorf("openapi.yaml has %d operations, the server has %d", documented, len(s.routes()))
	}
	for _, rt := range s.routes() {
		method, path, _ := strings.Cut(rt.pattern, " ")
		_, rest, found := strings.Cut(string(spec), "\n  "+path+":\n")
		if next := strings.Index(rest, "\n  /"); next >= 0 {
			rest = rest[:next]
		}
		if !found || !strings.Contains(rest, "    "+strings.ToLower(method)+":\n") {
			t.Errorf("%s is not in openapi.yaml", rt.pattern)
		}
		if !rt.public {
			c.do(401, method, strings.ReplaceAll(path, "{id}", "1"), "{}")
		}
	}
}

var nextPort = 20000

// freePorts returns the first of three free ports in a row. The system gives
// ports from 32768 up to outgoing connections, so it stays below them.
func freePorts() int {
	for {
		first, free := nextPort, true
		nextPort += 3
		for port := first; port < nextPort; port++ {
			l, err := net.Listen("tcp4", fmt.Sprintf(":%d", port))
			if err != nil {
				free = false
				continue
			}
			l.Close()
		}
		if free {
			return first
		}
	}
}

// startHAProxy runs a real HAProxy. Like the pipeline tests, it needs
// /run/hapm, so it cannot run at the same time as they do.
func startHAProxy(t *testing.T) (*apply.Pipeline, int) {
	t.Helper()
	bin, err := exec.LookPath("haproxy")
	if err != nil {
		if os.Getenv("HAPM_REQUIRE_HAPROXY") != "" {
			t.Fatal(err)
		}
		t.Skip("haproxy is not installed")
	}
	if err := os.MkdirAll("/run/hapm", 0o700); err != nil {
		t.Fatal(err)
	}
	port := freePorts()
	dir := t.TempDir()
	p := &apply.Pipeline{Dir: dir, HAProxy: bin, MasterSocket: filepath.Join(dir, "m.sock"), StatsSocket: "/run/hapm/haproxy.sock"}
	if err := p.Init(t.Context(), config.State{HTTPPort: port, HTTPSPort: port + 1}); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "-W", "-S", p.MasterSocket, "-f", filepath.Join(dir, "current", "haproxy.cfg"))
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cmd.Process.Signal(os.Interrupt)
		cmd.Wait()
	})
	for range 100 {
		if visit(port, "x") == "Not found\n" {
			return p, port
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("haproxy did not start")
	return nil, 0
}

func visit(port int, host string) string {
	req, _ := http.NewRequest("GET", fmt.Sprintf("http://127.0.0.1:%d/", port), nil)
	req.Host, req.Close = host, true
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err.Error()
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	return string(body)
}

// upstream answers every path but /missing.
func upstream(t *testing.T, body string) int {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/missing" {
			w.WriteHeader(http.StatusNotFound)
		}
		fmt.Fprint(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv.Listener.Addr().(*net.TCPAddr).Port
}

func TestHostsAndBackends(t *testing.T) {
	p, port := startHAProxy(t)
	c := newCaller(t, newServer(t, port, p))
	c.do(200, "POST", "/setup", setupBody)
	serves := func(host, want string) {
		t.Helper()
		if got := visit(port, host); got != want {
			t.Errorf("%s: got %q, want %q", host, got, want)
		}
	}
	blue, green := upstream(t, "blue"), upstream(t, "green")
	backend := func(name string, port int) string {
		return fmt.Sprintf(`{"name": %q, "servers": [{"address": "127.0.0.1", "port": %d}]}`, name, port)
	}

	var created config.Backend
	if err := json.Unmarshal([]byte(c.do(200, "POST", "/backends", backend("App", blue))), &created); err != nil {
		t.Fatal(err)
	}
	if created.ID != 1 || created.Balance != "roundrobin" || created.Servers[0].Weight != 1 {
		t.Errorf("created %+v", created)
	}
	// Two frontends linked to one backend.
	c.do(200, "POST", "/hosts", `{"domains": ["One.test"], "backend_id": 1}`)
	c.do(200, "POST", "/hosts", `{"domains": ["two.test", "*.two.test"], "backend_id": 1}`)
	for _, host := range []string{"one.test", "two.test", "x.two.test"} {
		serves(host, "blue")
	}
	c.do(200, "PUT", "/backends/1", backend("App", green))
	serves("one.test", "green")
	serves("two.test", "green")

	// Refused changes have no effect.
	c.do(422, "POST", "/hosts", `{"domains": ["one.test"], "backend_id": 1}`)
	c.do(422, "POST", "/hosts", `{"domains": ["three.test"], "backend_id": 9}`)
	c.do(422, "POST", "/hosts", `{"domains": ["one.test"], "backend": `+backend("Orphan", blue)+`}`)
	if got := c.do(200, "GET", "/backends", ""); strings.Contains(got, "Orphan") {
		t.Errorf("a refused host left its backend behind: %s", got)
	}
	c.do(422, "PUT", "/backends/1", `{"name": "App", "balance": "magic", "servers": [{"address": "a", "port": 1}]}`)
	c.do(400, "POST", "/hosts", `{"domains": ["three.test"], "backend": 1}`)
	c.do(404, "PUT", "/hosts/9", `{"domains": ["three.test"], "backend_id": 1}`)

	// A host with its own new backend, in one step.
	c.do(200, "POST", "/hosts", `{"domains": ["three.test"], "backend": `+backend("Own", blue)+`}`)
	serves("three.test", "blue")
	c.do(204, "DELETE", "/hosts/3", "")
	c.do(204, "DELETE", "/backends/2", "")

	c.do(200, "PUT", "/hosts/1", `{"domains": ["one.test"], "backend_id": 1, "enabled": false}`)
	serves("one.test", "Not found\n")
	c.do(204, "DELETE", "/hosts/1", "")
	c.do(204, "DELETE", "/backends/1", "") // disconnects the other host
	serves("two.test", "Not found\n")
	if got := c.do(200, "GET", "/hosts", ""); !strings.Contains(got, `"id":2,"app_id":1,"enabled":true,"domains":["two.test","*.two.test"],"backend_id":0`) {
		t.Errorf("hosts: %s", got)
	}
	c.do(204, "DELETE", "/hosts/2", "")
	if got := c.do(200, "GET", "/hosts", "") + c.do(200, "GET", "/backends", ""); got != "[]\n[]\n" {
		t.Errorf("left over: %s", got)
	}

	if got := c.do(200, "GET", "/applies", ""); !strings.Contains(got, `"action":"Remove two.test, *.two.test"`) {
		t.Errorf("the history does not name the deleted host: %s", got)
	}
	// Change 3 created the second host, when the backend was still blue.
	c.do(404, "POST", "/applies/99/rollback", "")
	c.do(204, "POST", "/applies/3/rollback", "")
	serves("one.test", "blue")
	serves("x.two.test", "blue")
	if got := c.do(200, "GET", "/applies", ""); !strings.Contains(got, `"action":"Roll back to change 3","error":""`) {
		t.Errorf("rollback is not in the history: %s", got)
	}
	if got := c.do(200, "GET", "/status", ""); !strings.Contains(got, `"backends":[{"backend_id":1,"servers":[{"address":"127.0.0.1"`) {
		t.Errorf("status: %s", got)
	}
}

func TestApps(t *testing.T) {
	p, port := startHAProxy(t)
	c := newCaller(t, newServer(t, port, p))
	c.do(200, "POST", "/setup", setupBody)
	serves := func(host, want string) {
		t.Helper()
		if got := visit(port, host); got != want {
			t.Errorf("%s: got %q, want %q", host, got, want)
		}
	}
	has := func(path, want string) {
		t.Helper()
		if got := c.do(200, "GET", path, ""); !strings.Contains(got, want) {
			t.Errorf("%s has no %s: %s", path, want, got)
		}
	}
	server := func(name string) string {
		return fmt.Sprintf(`{"address": "127.0.0.1", "port": %d}`, upstream(t, name))
	}
	blue, green := server("blue"), server("green")

	// Build an app the way the map does: a frontend, its backend, then the rest.
	c.do(422, "POST", "/apps", `{"name": " "}`)
	c.do(422, "POST", "/apps", `{"name": "Shop", "icon": "<svg>"}`)
	c.do(200, "POST", "/apps", `{"name": "Shop", "icon": "cart"}`)
	c.do(422, "POST", "/hosts", `{"app_id": 7, "domains": ["shop.test"]}`)
	c.do(422, "POST", "/backends", `{"app_id": 7, "servers": [`+blue+`]}`)
	c.do(200, "POST", "/hosts", `{"app_id": 1, "domains": ["shop.test"]}`)
	serves("shop.test", "Not found\n")
	c.do(200, "PUT", "/hosts/1", `{"domains": ["shop.test"], "backend": {"servers": [`+blue+`]}}`)
	serves("shop.test", "blue")
	has("/apps", `"backends":[{"id":1,"app_id":1,"name":"Shop","balance":"roundrobin"`)
	c.do(200, "PUT", "/backends/1", `{"servers": [`+blue+`, `+green+`]}`)
	if got := visit(port, "shop.test") + visit(port, "shop.test"); got != "bluegreen" && got != "greenblue" {
		t.Errorf("not balanced: %s", got)
	}
	// An unconnected service does not open its port.
	c.do(200, "POST", "/services", fmt.Sprintf(`{"app_id": 1, "name": "Raw", "port": %d}`, port+2))
	if got := visit(port+2, "x"); !strings.Contains(got, "refused") {
		t.Errorf("got %s", got)
	}
	c.do(200, "PUT", "/services/1", fmt.Sprintf(`{"name": "Raw", "port": %d, "backend_id": 1}`, port+2))
	if got := visit(port+2, "x"); got != "blue" && got != "green" {
		t.Errorf("got %s", got)
	}

	// Without an app, a host gets that of its backend, or a new one.
	c.do(200, "POST", "/hosts", `{"domains": ["www.shop.test"], "backend_id": 1}`)
	c.do(200, "POST", "/hosts", `{"domains": ["blog.test"], "backend": {"name": "Blog", "servers": [`+blue+`]}}`)
	c.do(200, "POST", "/hosts", `{"domains": ["old.test"], "redirect": {"url": "https://shop.test"}}`)
	has("/apps", `{"id":2,"name":"Blog","icon":"","hosts":[{"id":3,"app_id":2`)
	has("/apps", `{"id":3,"name":"old.test","icon":"","hosts":[{"id":4,"app_id":3`)
	has("/hosts", `{"id":2,"app_id":1`)
	if got := c.do(422, "PUT", "/hosts/3", `{"domains": ["blog.test"], "backend_id": 1}`); !strings.Contains(got, "another app") {
		t.Errorf("error: %s", got)
	}

	c.do(204, "PUT", "/apps/1/layout", `{"h1": {"x": 10.5, "y": -3}}`)
	c.do(400, "PUT", "/apps/1/layout", `{"h1": "x"}`)
	c.do(404, "PUT", "/apps/9/layout", `{}`)
	has("/apps", `"layout":{"h1":{"x":10.5,"y":-3}}`)

	c.do(200, "PUT", "/apps/1", `{"name": "Store", "icon": "cart"}`)
	c.do(404, "PUT", "/apps/9", `{"name": "Store"}`)
	c.do(204, "DELETE", "/apps/1", "")
	c.do(404, "DELETE", "/apps/1", "")
	serves("shop.test", "Not found\n")
	serves("blog.test", "blue")

	// Undo, twice.
	var list []store.Apply
	last := func() store.Apply {
		t.Helper()
		if err := json.Unmarshal([]byte(c.do(200, "GET", "/applies", "")), &list); err != nil {
			t.Fatal(err)
		}
		for _, a := range list {
			if a.Undo {
				return a
			}
		}
		return store.Apply{}
	}
	deleted := last()
	if deleted.Action != "Delete app Store" || deleted.AppID != 1 {
		t.Errorf("got %+v", deleted)
	}
	c.do(409, "POST", fmt.Sprintf("/applies/%d/undo", deleted.ID-1), "")
	c.do(204, "POST", fmt.Sprintf("/applies/%d/undo", deleted.ID), "")
	c.do(409, "POST", fmt.Sprintf("/applies/%d/undo", deleted.ID), "")
	if got := visit(port, "www.shop.test"); got != "blue" && got != "green" {
		t.Errorf("after undo: %s", got)
	}
	has("/apps", `"layout":{"h1":{"x":10.5,"y":-3}}`)
	if got := last(); got.Action != "Rename Shop to Store" {
		t.Errorf("got %+v", got)
	} else {
		c.do(204, "POST", fmt.Sprintf("/applies/%d/undo", got.ID), "")
	}
	has("/apps", `"name":"Shop"`)

	visit(port, "blog.test")
	has("/status", `"hosts":[{"id":1,"requests":`)
	if got := c.do(200, "GET", "/status", ""); !strings.Contains(got, `{"id":3,"requests":1,"errors":0,"bytes":`) || !strings.Contains(got, `"sessions":0,"requests":1,"errors":0,`) {
		t.Errorf("status: %s", got)
	}
	var actions []string
	for _, a := range list {
		actions = append(actions, a.Action)
	}
	blueName, greenName := strings.NewReplacer(`{"address": "`, "", `", "port": `, ":", "}", "").Replace(blue), strings.NewReplacer(`{"address": "`, "", `", "port": `, ":", "}", "").Replace(green)
	raw := fmt.Sprintf("Raw (port %d)", port+2)
	want := []string{"Undo: Delete app Store", "Delete app Store", "Rename Shop to Store", "Add old.test", "Add blog.test", "Add www.shop.test",
		"Connect " + raw + " to 2 backends", "Add " + raw, "Add " + greenName + " to shop.test", "Connect shop.test to " + blueName, "Add shop.test", "Create app Shop"}
	if strings.Join(actions, "\n") != strings.Join(want, "\n") {
		t.Errorf("history: got\n%s\nwant\n%s", strings.Join(actions, "\n"), strings.Join(want, "\n"))
	}

	// A change that is based on an old state is refused.
	c.do(200, "GET", "/apps", "")
	old := c.revision
	c.do(200, "PUT", "/apps/3", `{"name": "One"}`, revisionHeader, old)
	if c.revision == old {
		t.Error("the answer does not show the new revision")
	}
	has("/status", `"revision":`+c.revision)
	c.do(409, "PUT", "/apps/3", `{"name": "Two"}`, revisionHeader, old)
	has("/apps", `"name":"One"`)
	c.do(204, "POST", "/applies/"+c.revision+"/undo", "")
	c.do(204, "DELETE", "/apps/3", "", revisionHeader, c.revision)
}

func TestDescribe(t *testing.T) {
	b := config.Backend{ID: 1, Name: "App", Servers: []config.Server{{Address: "a", Port: 1, Weight: 1, State: "active"}, {Address: "::1", Port: 2, Weight: 1, State: "active"}}}
	h := config.ProxyHost{Enabled: true, Domains: []string{"a.test"}, BackendID: 1}
	st := &config.State{Backends: []config.Backend{b}, Hosts: []config.ProxyHost{h}}
	host := func(want string, change func(*config.ProxyHost)) {
		t.Helper()
		next := h
		change(&next)
		if got := describeHost(st, h, next); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	host("Turn off a.test", func(h *config.ProxyHost) { h.Enabled = false })
	host("Change a.test to b.test", func(h *config.ProxyHost) { h.Domains = []string{"b.test"} })
	host("Disconnect a.test", func(h *config.ProxyHost) { h.BackendID = 0 })
	host("Turn on HTTPS for a.test", func(h *config.ProxyHost) { h.CertificateID, h.ForceHTTPS = 3, true })
	host("Force HTTPS for a.test", func(h *config.ProxyHost) { h.ForceHTTPS = true })
	host("Change who can reach a.test", func(h *config.ProxyHost) { h.AccessListID = 1 })
	host("Redirect a.test", func(h *config.ProxyHost) { h.BackendID, h.Redirect = 0, &config.Redirect{} })
	host("Update a.test", func(h *config.ProxyHost) { h.Enabled, h.AccessListID = false, 1 })
	backend := func(want string, change func(*config.Backend)) {
		t.Helper()
		next := b
		next.Servers = append([]config.Server{}, b.Servers...)
		change(&next)
		if got := describeBackend(st, b, next); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	backend("Balance a.test by client address", func(b *config.Backend) { b.Balance = "source" })
	backend("Remove a:1 from a.test", func(b *config.Backend) { b.Servers = b.Servers[1:] })
	backend("Drain [::1]:2", func(b *config.Backend) { b.Servers[1].State = "drain" })
	backend("Set the weight of a:1 to 5", func(b *config.Backend) { b.Servers[0].Weight = 5 })
	backend("Change a:1 to b:1", func(b *config.Backend) { b.Servers[0].Address = "b" })
	backend("Use HTTPS to reach a:1", func(b *config.Backend) { b.Servers[0].TLS = true })
	backend("Remove the backends of a.test", func(b *config.Backend) { b.Servers = nil })
	b.Servers[0].State = "drain"
	backend("a:1 is active again", func(b *config.Backend) { b.Servers[0].State = "active" })
}

type wakes int

func (w *wakes) Wake() { *w++ }

func TestCertificates(t *testing.T) {
	p, port := startHAProxy(t)
	s := newServer(t, port, p)
	var woken wakes
	s.Certificates = &woken
	c := newCaller(t, s)
	c.do(200, "POST", "/setup", setupBody)
	served := func(name string) string {
		conn, err := tls.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port+1), &tls.Config{ServerName: name, InsecureSkipVerify: true})
		if err != nil {
			return err.Error()
		}
		defer conn.Close()
		return conn.ConnectionState().PeerCertificates[0].Subject.CommonName
	}
	upload := func(name string, domains ...string) string {
		chain, key := selfSigned(t, name, domains...)
		body, _ := json.Marshal(uploaded{chain, key})
		return string(body)
	}
	backend := fmt.Sprintf(`"backend": {"name": "App", "servers": [{"address": "127.0.0.1", "port": %d}]}`, upstream(t, "app"))

	// Uploaded.
	c.do(422, "POST", "/certificates/upload", `{"certificate": "x", "private_key": "y"}`)
	got := c.do(200, "POST", "/certificates/upload", upload("first", "a.test", "*.a.test"))
	if !strings.Contains(got, `"status":"active"`) || !strings.Contains(got, `"domains":["a.test","*.a.test"]`) {
		t.Errorf("uploaded: %s", got)
	}
	c.do(422, "POST", "/hosts", `{"domains": ["b.test"], "certificate_id": 1, `+backend+`}`)
	c.do(422, "POST", "/hosts", `{"domains": ["a.test"], "certificate_id": 9, `+backend+`}`)
	c.do(200, "POST", "/hosts", `{"domains": ["a.test", "x.a.test"], "certificate_id": 1, "force_https": true, `+backend+`}`)
	if got := served("a.test"); got != "first" {
		t.Errorf("served %s", got)
	}
	c.do(422, "PUT", "/certificates/1/upload", upload("other", "other.test"))
	c.do(200, "PUT", "/certificates/1/upload", upload("second", "*.a.test", "a.test"))
	if got := served("x.a.test"); got != "second" {
		t.Errorf("served %s after the replacement", got)
	}
	if got := c.do(409, "DELETE", "/certificates/1", ""); !strings.Contains(got, "a.test") {
		t.Errorf("the error does not say who uses the certificate: %s", got)
	}

	// Automatic, together with a host. Nothing works on it in this test.
	c.do(422, "POST", "/hosts", `{"domains": ["*.b.test"], "certificate": {"challenge": "http-01"}, "backend_id": 1}`)
	c.do(422, "POST", "/hosts", `{"domains": ["b.test"], "certificate": {"challenge": "dns-01", "dns_credential_id": 5}, "backend_id": 1}`)
	woken = 0
	c.do(200, "POST", "/hosts", `{"domains": ["B.test"], "certificate": {"challenge": "http-01"}, "force_https": true, "backend_id": 1}`)
	if woken != 1 {
		t.Error("nobody requests the certificate")
	}
	if got := visit(port, "b.test"); got != "app" {
		t.Errorf("a host must work while it waits for its certificate, got %s", got)
	}
	if got := c.do(200, "GET", "/certificates", ""); !strings.Contains(got, `"id":2,"source":"acme","domains":["b.test"]`) || !strings.Contains(got, `"status":"pending"`) {
		t.Errorf("certificates: %s", got)
	}
	c.do(409, "PUT", "/certificates/2/upload", upload("x", "b.test"))
	c.do(409, "POST", "/certificates/2/retry", "")
	if err := s.Store.SetCertificateError(t.Context(), 2, "no luck", 3, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got := c.do(200, "GET", "/certificates", ""); !strings.Contains(got, `"error":"no luck"`) || !strings.Contains(got, `"status":"failed"`) {
		t.Errorf("certificates: %s", got)
	}
	c.do(204, "POST", "/certificates/2/retry", "")

	// Rolling back does not bring back an old certificate.
	c.do(204, "POST", "/applies/2/rollback", "")
	if got := served("a.test"); got != "second" {
		t.Errorf("served %s after rolling back", got)
	}
	c.do(204, "DELETE", "/certificates/2", "")
	c.do(404, "DELETE", "/certificates/2", "")
	if got := c.do(422, "POST", "/applies/4/rollback", ""); !strings.Contains(got, "certificate") {
		t.Errorf("rolling back to a deleted certificate: %s", got)
	}

	// DNS accounts.
	if got := c.do(200, "GET", "/dns-providers", ""); !strings.Contains(got, `"CF_DNS_API_TOKEN"`) {
		t.Error("Cloudflare is missing")
	}
	c.do(422, "POST", "/dns-credentials", `{"name": "x", "provider": "exec", "config": {"EXEC_PATH": "/bin/sh"}}`)
	account := `{"name": "CF", "provider": "cloudflare", "config": {"CF_DNS_API_TOKEN": "s3cr3t"}}`
	c.do(200, "POST", "/dns-credentials", account)
	c.do(422, "POST", "/dns-credentials", account)
	c.do(200, "PUT", "/dns-credentials/1", account)
	c.do(404, "PUT", "/dns-credentials/7", account)
	c.do(200, "POST", "/certificates", `{"domains": ["*.c.test"], "challenge": "dns-01", "dns_credential_id": 1}`)
	c.do(422, "DELETE", "/dns-credentials/1", "")
	c.do(204, "DELETE", "/certificates/3", "")
	everything := ""
	for _, path := range []string{"/certificates", "/dns-credentials", "/hosts", "/applies"} {
		everything += c.do(200, "GET", path, "")
	}
	if strings.Contains(everything, "s3cr3t") || strings.Contains(everything, "PRIVATE") || strings.Contains(everything, "BEGIN") {
		t.Errorf("a secret is in the API: %s", everything)
	}
	c.do(204, "DELETE", "/dns-credentials/1", "")
}

func TestAccessRedirectsAndAdvanced(t *testing.T) {
	p, port := startHAProxy(t)
	c := newCaller(t, newServer(t, port, p))
	c.do(200, "POST", "/setup", setupBody)
	echo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "%s|%s", r.Header.Get("Authorization"), r.Header.Get("X-Extra"))
	}))
	defer echo.Close()
	get := func(host, path, user, password string) (int, string) {
		t.Helper()
		req, _ := http.NewRequest("GET", fmt.Sprintf("http://127.0.0.1:%d%s", port, path), nil)
		req.Host, req.Close = host, true
		if user != "" {
			req.SetBasicAuth(user, password)
		}
		res, err := (&http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		return res.StatusCode, res.Header.Get("Location") + string(body)
	}
	want := func(code int, body, host, path, user, password string) {
		t.Helper()
		if gotCode, got := get(host, path, user, password); gotCode != code || body != "" && got != body {
			t.Errorf("%s%s as %q: got %d %q, want %d %q", host, path, user, gotCode, got, code, body)
		}
	}
	c.do(422, "POST", "/hosts", `{"domains": ["a.test"], "backend_id": 1, "redirect": {"url": "https://x.test"}}`)
	c.do(200, "POST", "/backends", fmt.Sprintf(`{"name": "App", "servers": [{"address": "127.0.0.1", "port": %d}],
		"advanced": "http-request set-header X-Extra \"a b\" # yes"}`, echo.Listener.Addr().(*net.TCPAddr).Port))
	if got := c.do(422, "PUT", "/backends/1", `{"name": "App", "servers": [{"address": "a", "port": 1}], "advanced": "\n'frontend' evil"}`); !strings.Contains(got, "line 2") {
		t.Errorf("the error does not name the line: %s", got)
	}

	// Redirects.
	c.do(200, "POST", "/hosts", `{"domains": ["old.test"], "redirect": {"url": "https://new.test/a%20b/", "code": 301, "keep_path": true}}`)
	c.do(200, "POST", "/hosts", `{"domains": ["page.test"], "redirect": {"url": "https://new.test/$x?y=(1)#z"}}`)
	want(301, "https://new.test/a%20b/deep?q=1", "old.test", "/deep?q=1", "", "")
	want(301, "https://new.test/a%20b/.well-known/acme-challenge/x", "old.test", "/.well-known/acme-challenge/x", "", "") // no certificate here
	want(302, "https://new.test/$x?y=(1)#z", "page.test", "/deep?q=1", "", "")

	// Access lists.
	list := func(rules, users, rest string) string {
		return fmt.Sprintf(`{"name": "List", "rules": [%s], "users": [%s]%s}`, rules, users, rest)
	}
	const allowMe, denyMe, allowOther = `{"action": "allow", "source": "127.0.0.0/8"}`, `{"action": "deny", "source": "127.0.0.1"}`, `{"action": "allow", "source": "10.0.0.0/8"}`
	const ann = `{"name": "ann", "password": "correct horse"}`
	c.do(422, "POST", "/access-lists", list("", "", ""))
	c.do(422, "POST", "/access-lists", list("", `{"name": "ann"}`, ""))
	c.do(422, "POST", "/access-lists", list("", `{"name": "ann", "password": "short"}`, ""))
	c.do(200, "POST", "/access-lists", list(allowMe, "", ""))
	c.do(200, "POST", "/hosts", `{"domains": ["a.test"], "backend_id": 1, "access_list_id": 1}`)
	c.do(200, "POST", "/hosts", `{"domains": ["open.test"], "backend_id": 1}`)
	set := func(rules, users, rest string) {
		t.Helper()
		if got := c.do(200, "PUT", "/access-lists/1", list(rules, users, rest)); strings.Contains(got, "$2") {
			t.Errorf("the hash is in the answer: %s", got)
		}
	}
	want(200, "|a b", "a.test", "/", "", "")
	set(allowOther, "", "")
	want(403, "", "a.test", "/", "", "")
	want(403, "", "a.test", "/.well-known/acme-challenge/x", "", "")
	want(200, "|a b", "open.test", "/", "", "")
	set(denyMe+","+allowMe, "", "")
	want(403, "", "a.test", "/", "", "")
	set(allowMe+","+denyMe, "", "")
	want(200, "|a b", "a.test", "/", "", "")

	set("", ann, "")
	want(401, "", "a.test", "/", "", "")
	want(401, "", "a.test", "/", "ann", "wrong horse")
	want(200, "|a b", "a.test", "/", "ann", "correct horse")
	set(allowMe, `{"name": "ann"}`, "") // keeps the password
	want(401, "", "a.test", "/", "", "")
	want(200, "|a b", "a.test", "/", "ann", "correct horse")
	set(allowOther, `{"name": "ann"}`, "")
	want(403, "", "a.test", "/", "ann", "correct horse")
	set(allowMe, `{"name": "ann"}`, `, "skip_password": true`)
	want(200, "|a b", "a.test", "/", "", "")
	want(200, "Basic eDp5|a b", "a.test", "/", "x", "y") // meant for the server
	set(allowOther, `{"name": "ann"}`, `, "skip_password": true`)
	want(401, "", "a.test", "/", "", "")
	want(200, "|a b", "a.test", "/", "ann", "correct horse")
	set(denyMe, `{"name": "ann"}`, `, "skip_password": true`)
	want(403, "", "a.test", "/", "ann", "correct horse")

	if got := c.do(200, "GET", "/access-lists", ""); strings.Contains(got, "$2") || !strings.Contains(got, `"users":[{"name":"ann"}]`) {
		t.Errorf("access lists: %s", got)
	}
	service := fmt.Sprintf(`{"name": "Raw", "port": %d, "backend_id": 1, "access_list_id": 1}`, port+2)
	c.do(422, "POST", "/services", service)
	set(denyMe, "", "")
	c.do(200, "POST", "/services", service)
	if got := visit(port+2, "x"); !strings.Contains(got, "EOF") && !strings.Contains(got, "reset") {
		t.Errorf("a refused visitor of a service got %q", got)
	}
	set(allowMe, "", "")
	if got := visit(port+2, "x"); got != "|" {
		t.Errorf("an allowed visitor of a service got %q", got)
	}
	if got := c.do(409, "DELETE", "/access-lists/1", ""); !strings.Contains(got, "a.test, Raw") {
		t.Errorf("the error does not say who uses the list: %s", got)
	}
}

func TestUsersAndActivity(t *testing.T) {
	s := newServer(t, 80, nil)
	c, other := newCaller(t, s), newCaller(t, s)
	c.do(200, "POST", "/setup", setupBody)
	const ann = `{"username": "ann", "password": "battery staple"}`
	c.do(422, "POST", "/users", `{"username": "ann", "password": "short"}`)
	c.do(422, "POST", "/users", `{"username": "a\nb", "password": "battery staple"}`)
	c.do(200, "POST", "/users", ann)
	c.do(422, "POST", "/users", ann)
	other.do(200, "POST", "/login", ann)
	other.do(401, "POST", "/login", `{"username": "battery staple", "password": "ann"}`)
	other.do(422, "DELETE", "/users/2", "") // themselves
	c.do(204, "DELETE", "/users/2", "")
	c.do(404, "DELETE", "/users/2", "")
	other.do(401, "GET", "/me", "")
	if got := c.do(200, "GET", "/users", ""); got != `[{"id":1,"username":"me"}]`+"\n" {
		t.Errorf("users: %s", got)
	}
	got := c.do(200, "GET", "/activity", "")
	for _, want := range []string{`"username":"me","address":"127.0.0.1","action":"Delete user ann"`, `"username":"ann","address":"127.0.0.1","action":"Log in"`, `"username":"","address":"127.0.0.1","action":"Failed login"`} {
		if !strings.Contains(got, want) {
			t.Errorf("activity has no %s: %s", want, got)
		}
	}
	if strings.Contains(got, "staple") {
		t.Errorf("activity has a password: %s", got)
	}
}

func TestBackup(t *testing.T) {
	p, port := startHAProxy(t)
	s := newServer(t, port, p)
	c := newCaller(t, s)
	c.do(200, "POST", "/setup", setupBody)
	c.do(200, "POST", "/hosts", fmt.Sprintf(`{"domains": ["a.test"], "backend": {"name": "App", "servers": [{"address": "127.0.0.1", "port": %d}]}}`, upstream(t, "app")))
	c.do(422, "POST", "/backup", `{"password": "correct horse", "backup_password": "short"}`)
	c.do(403, "POST", "/backup", `{"password": "wrong", "backup_password": "backup password"}`)
	backup := c.do(200, "POST", "/backup", `{"password": "correct horse", "backup_password": "backup password"}`)

	upload := func(c *caller, want int, password, token string) string {
		t.Helper()
		var body strings.Builder
		form := multipart.NewWriter(&body)
		form.WriteField("backup_password", password)
		file, _ := form.CreateFormFile("file", "hapm.backup")
		io.WriteString(file, backup)
		form.Close()
		return c.do(want, "POST", "/restore", body.String(), "Content-Type", form.FormDataContentType(), "X-Setup-Token", token)
	}
	restarts := 0
	fresh := newServer(t, port, p)
	fresh.Restart = func() { restarts++ }
	fc := newCaller(t, fresh)
	upload(fc, 403, "backup password", "guess")
	upload(fc, 422, "wrong password", "secret")
	if restarts != 0 {
		t.Error("restarted without a restore")
	}
	upload(fc, 204, "backup password", "secret")
	if restarts != 1 {
		t.Error("did not restart")
	}

	s.Restart = func() { restarts++ }
	upload(newCaller(t, s), 401, "backup password", "secret") // set up, so the token is worthless
	upload(c, 204, "backup password", "")
	if got := visit(port, "a.test"); got != "app" {
		t.Errorf("checking a backup changed HAProxy: %s", got)
	}
	// The port of the service is taken, so this machine cannot run the backup.
	c.do(200, "POST", "/services", fmt.Sprintf(`{"name": "S", "port": %d, "backend_id": 1}`, port+2))
	backup = c.do(200, "POST", "/backup", `{"password": "correct horse", "backup_password": "backup password"}`)
	c.do(204, "DELETE", "/services/1", "")
	taken, err := net.Listen("tcp", fmt.Sprintf(":%d", port+2))
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	if got := c.do(422, "POST", "/services", fmt.Sprintf(`{"name": "S", "port": %d, "backend_id": 1}`, port+2)); !strings.Contains(got, "not available") {
		t.Errorf("error: %s", got)
	}
	if got := upload(c, 422, "backup password", ""); !strings.Contains(got, "HAProxy cannot run this backup here") {
		t.Errorf("error: %s", got)
	}
}

func TestServicesAndMetrics(t *testing.T) {
	p, port := startHAProxy(t)
	s := newServer(t, port, p)
	c := newCaller(t, s)
	c.do(200, "POST", "/setup", setupBody)
	body := func(rest string) string {
		return fmt.Sprintf(`{"name": "Web", "port": %d, %s}`, port+2, rest)
	}
	backend := fmt.Sprintf(`"backend": {"name": "App \"1\"", "servers": [{"address": "127.0.0.1", "port": %d}]}`, upstream(t, "app"))
	c.do(422, "POST", "/services", `{"name": "Web", `+backend+`}`)
	c.do(422, "POST", "/services", body(`"backend_id": 1, `+backend))
	c.do(422, "POST", "/services", body(`"backend_id": 5`))
	got := c.do(200, "POST", "/services", body(backend))
	if !strings.Contains(got, `"id":1,"app_id":1,"enabled":true`) || !strings.Contains(got, `"domains":[]`) {
		t.Errorf("created %s", got)
	}
	if got := visit(port+2, "any"); got != "app" {
		t.Errorf("got %s", got)
	}
	// The HTTP check of the backend fails, but the service only needs the port.
	c.do(200, "PUT", "/backends/1", strings.Replace(strings.TrimPrefix(backend, `"backend": `), `"servers"`, `"check_path": "/missing", "servers"`, 1))
	for i := 0; ; i++ {
		got = c.do(200, "GET", "/status", "")
		own, service, _ := strings.Cut(got, `"service_id":1`)
		if strings.Contains(own, `"status":"down"`) && strings.Contains(service, `"status":"up"`) {
			break
		} else if i == 100 {
			t.Fatalf("status: %s", got)
		}
		time.Sleep(100 * time.Millisecond)
	}
	c.do(404, "PUT", "/services/2", body(`"backend_id": 1`))
	c.do(200, "PUT", "/services/1", body(`"backend_id": 1, "enabled": false`))
	if got := visit(port+2, "any"); !strings.Contains(got, "refused") {
		t.Errorf("a service that is off answered %s", got)
	}
	c.do(204, "DELETE", "/services/1", "")
	c.do(204, "POST", "/applies/1/rollback", "")
	if got := visit(port+2, "any"); got != "app" {
		t.Errorf("after rolling back: %s", got)
	}
	if got := c.do(200, "GET", "/traffic", ""); !strings.Contains(got, `"backends":[{"id":1,"requests":[],"errors":[],"bytes":[],"response":[]}],"hosts":[]`) {
		t.Errorf("traffic: %s", got)
	}

	root := strings.TrimSuffix(c.url, "/api/v1")
	c.url = root
	c.do(404, "GET", "/metrics", "")
	s.MetricsToken = "scrape"
	c.do(401, "GET", "/metrics", "")
	c.do(401, "GET", "/metrics", "", "Authorization", "Bearer wrong")
	got = c.do(200, "GET", "/metrics", "", "Authorization", "Bearer scrape")
	for _, want := range []string{`haproxy_backend_status{proxy="tcp_1"`, `hapm_proxy_info{proxy="be_1",name="App \"1\""} 1`} {
		if !strings.Contains(got, want) {
			t.Errorf("metrics have no %s", want)
		}
	}
}

func selfSigned(t *testing.T, name string, domains ...string) (chain, key string) {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	c := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: name}, DNSNames: domains, NotBefore: time.Now(), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, c, c, k.Public(), k)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})), string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}))
}
