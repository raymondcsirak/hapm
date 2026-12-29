package apply

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/raymondcsirak/hapm/internal/config"
)

// These tests run a real HAProxy. The config uses /run/hapm for its socket, so
// they need write access there and cannot run in parallel.

const domain = "app.test"

var saved = func() error { return nil }

func start(t *testing.T) (*Pipeline, config.State) {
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
	dir := t.TempDir()
	p := &Pipeline{Dir: dir, HAProxy: bin, MasterSocket: filepath.Join(dir, "m.sock")}
	s := config.State{HTTPPort: freePort(t), HTTPSPort: freePort(t)}
	if err := p.Init(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	log, err := os.Create(filepath.Join(dir, "log"))
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "-W", "-S", p.MasterSocket, "-f", filepath.Join(dir, "current", "haproxy.cfg"))
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cmd.Process.Signal(os.Interrupt)
		cmd.Wait()
		log.Close()
	})
	for range 100 {
		if code, _ := get(s.HTTPPort, "x"); code == 404 {
			return p, s
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("haproxy did not start")
	return nil, s
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp4", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// busyPort holds a port until the test ends.
func busyPort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp4", ":0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	return l.Addr().(*net.TCPAddr).Port
}

func upstream(t *testing.T, body string) config.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, body, " ", r.Header.Values("X-Forwarded-For"))
	}))
	t.Cleanup(srv.Close)
	return config.Server{Address: "127.0.0.1", Port: srv.Listener.Addr().(*net.TCPAddr).Port, Weight: 1}
}

func withHost(s config.State, u ...config.Server) config.State {
	s.Apps = []config.App{{ID: 1, Name: "app"}}
	s.Backends = []config.Backend{{ID: 1, AppID: 1, Name: "app", Balance: "roundrobin", Servers: slices.Clone(u)}}
	s.Hosts = []config.ProxyHost{{ID: 1, AppID: 1, Enabled: true, Domains: []string{domain}, BackendID: 1}}
	s.Normalize()
	return s
}

var client = &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}

func get(port int, host string) (int, string) {
	req, _ := http.NewRequest("GET", fmt.Sprintf("http://127.0.0.1:%d/", port), nil)
	req.Host = host
	req.Header.Set("X-Forwarded-For", "6.6.6.6")
	res, err := client.Do(req)
	if err != nil {
		return 0, err.Error()
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(body)
}

func wantBody(t *testing.T, port int, want string) {
	t.Helper()
	if code, body := get(port, domain); code != 200 || body != want+" [127.0.0.1]" {
		t.Errorf("got %d %q, want 200 from %q", code, body, want)
	}
}

// noDrops sends requests while f runs and fails if any of them fails.
func noDrops(t *testing.T, port int, f func()) {
	t.Helper()
	var ok, failed atomic.Int64
	var last atomic.Value
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
			}
			if code, body := get(port, domain); code == 200 {
				ok.Add(1)
			} else {
				failed.Add(1)
				last.Store(body)
			}
		}
	}()
	time.Sleep(100 * time.Millisecond)
	f()
	time.Sleep(300 * time.Millisecond)
	close(stop)
	<-done
	if failed.Load() > 0 || ok.Load() == 0 {
		t.Errorf("%d requests failed and %d passed; last error: %v", failed.Load(), ok.Load(), last.Load())
	}
}

func generationsOnDisk(t *testing.T, p *Pipeline) (current string, count int) {
	t.Helper()
	current, err := os.Readlink(p.current())
	if err != nil {
		t.Fatal(err)
	}
	n, err := p.generations()
	if err != nil {
		t.Fatal(err)
	}
	return current, len(n)
}

func TestApplySwitchesWithoutDrops(t *testing.T) {
	p, s := start(t)
	one, two := upstream(t, "one"), upstream(t, "two")
	if err := p.Apply(t.Context(), withHost(s, one), saved); err != nil {
		t.Fatal(err)
	}
	wantBody(t, s.HTTPPort, "one")
	noDrops(t, s.HTTPPort, func() {
		for i := range keep + 3 {
			next := one
			if i%2 == 0 {
				next = two
			}
			if err := p.Apply(t.Context(), withHost(s, next), saved); err != nil {
				t.Fatal(err)
			}
		}
	})
	wantBody(t, s.HTTPPort, "two")
	if _, n := generationsOnDisk(t, p); n != keep {
		t.Errorf("%d generations on disk, want %d", n, keep)
	}
}

func TestRejectedChangeHasNoEffect(t *testing.T) {
	p, s := start(t)
	good := withHost(s, upstream(t, "good"))
	if err := p.Apply(t.Context(), good, saved); err != nil {
		t.Fatal(err)
	}
	current, count := generationsOnDisk(t, p)
	committed := func() error { t.Error("commit called for a rejected change"); return nil }

	busy := good
	busy.HTTPPort = busyPort(t)
	broken, err := config.Render(good, nil)
	if err != nil {
		t.Fatal(err)
	}
	broken["haproxy.cfg"] += "bogus\n"

	for name, c := range map[string]struct {
		apply func() error
		want  string
	}{
		"busy port":      {func() error { return p.Apply(t.Context(), busy, committed) }, strconv.Itoa(busy.HTTPPort)},
		"invalid config": {func() error { return p.apply(t.Context(), broken, good.Ports(), committed) }, "bogus"},
	} {
		noDrops(t, s.HTTPPort, func() {
			if err := c.apply(); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%s: got error %v, want one that names %q", name, err, c.want)
			}
		})
		if cur, n := generationsOnDisk(t, p); cur != current || n != count {
			t.Errorf("%s: now %s with %d generations, want %s with %d", name, cur, n, current, count)
		}
	}
	wantBody(t, s.HTTPPort, "good")
}

// Another process can take a port after preflight. Connections are refused for
// a while then, but the previous config must come back.
func TestFailedReloadRestoresPrevious(t *testing.T) {
	p, s := start(t)
	good := withHost(s, upstream(t, "good"))
	if err := p.Apply(t.Context(), good, saved); err != nil {
		t.Fatal(err)
	}
	current, count := generationsOnDisk(t, p)
	bad := withHost(config.State{HTTPPort: busyPort(t), HTTPSPort: 443}, upstream(t, "bad"))
	files, err := config.Render(bad, nil)
	if err != nil {
		t.Fatal(err)
	}
	err = p.apply(t.Context(), files, nil, func() error { t.Error("commit called"); return nil }) // no ports: skips preflight
	if err == nil {
		t.Fatal("reload with a busy port succeeded")
	}
	if cur, n := generationsOnDisk(t, p); cur != current || n != count {
		t.Errorf("now %s with %d generations, want %s with %d", cur, n, current, count)
	}
	wantBody(t, s.HTTPPort, "good")
}

func TestFailedCommitRestoresPrevious(t *testing.T) {
	p, s := start(t)
	good := withHost(s, upstream(t, "good"))
	if err := p.Apply(t.Context(), good, saved); err != nil {
		t.Fatal(err)
	}
	boom := errors.New("disk full")
	if err := p.Apply(t.Context(), withHost(s, upstream(t, "new")), func() error { return boom }); !errors.Is(err, boom) {
		t.Fatalf("got %v, want %v", err, boom)
	}
	wantBody(t, s.HTTPPort, "good")
}

// If the rollback reload fails too, HAProxy still runs the rejected config, so
// applying the previous state again must reload.
func TestRetryAfterFailedRollback(t *testing.T) {
	p, s := start(t)
	good := withHost(s, upstream(t, "good"))
	if err := p.Apply(t.Context(), good, saved); err != nil {
		t.Fatal(err)
	}
	socket := p.MasterSocket
	err := p.Apply(t.Context(), withHost(s, upstream(t, "new")), func() error {
		p.MasterSocket = "/nonexistent"
		return errors.New("disk full")
	})
	if err == nil {
		t.Fatal("failed commit reported success")
	}
	p.MasterSocket = socket
	if err := p.Apply(t.Context(), good, saved); err != nil {
		t.Fatal(err)
	}
	wantBody(t, s.HTTPPort, "good")
}

// A process that stopped between the switch and the reload leaves HAProxy on
// the old config although the files are new.
func TestRestartFinishesInterruptedApply(t *testing.T) {
	p, s := start(t)
	next := withHost(s, upstream(t, "next"))
	files, err := config.Render(next, nil)
	if err != nil {
		t.Fatal(err)
	}
	name, err := p.write(t.Context(), files, next.Ports())
	if err != nil {
		t.Fatal(err)
	}
	if err := p.point(name); err != nil {
		t.Fatal(err)
	}
	restarted := &Pipeline{Dir: p.Dir, HAProxy: p.HAProxy, MasterSocket: p.MasterSocket}
	if err := restarted.Apply(t.Context(), next, saved); err != nil {
		t.Fatal(err)
	}
	wantBody(t, s.HTTPPort, "next")
}

func TestUnresolvableUpstreamIsAccepted(t *testing.T) {
	p, s := start(t)
	bad := config.Server{Address: "no-such-name.invalid", Port: 80, Weight: 1}
	if err := p.Apply(t.Context(), withHost(s, bad, upstream(t, "good")), saved); err != nil {
		t.Fatal(err)
	}
	wantBody(t, s.HTTPPort, "good")
}

func TestEveryBalanceTypeServesAndReportsHealth(t *testing.T) {
	p, s := start(t)
	p.StatsSocket = "/run/hapm/haproxy.sock"
	down := config.Server{Address: "127.0.0.1", Port: freePort(t), Weight: 1}
	unresolved := config.Server{Address: "no-such-name.invalid", Port: 80, Weight: 1}
	good := upstream(t, "good")
	good.Weight = 5
	for _, balance := range config.Balances {
		next := withHost(s, down, unresolved, good)
		next.Backends[0].Balance = balance
		if err := p.Apply(t.Context(), next, saved); err != nil {
			t.Fatalf("%s: %v", balance, err)
		}
	}
	var got map[string]ServerStatus
	for range 100 {
		var err error
		if got, err = p.Status(t.Context()); err != nil {
			t.Fatal(err)
		}
		if got["be_1/s1"].Status == "down" && got["be_1/s3"].Status == "up" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if got["be_1/s1"].Status != "down" || got["be_1/s2"].Status != "unresolved" || got["be_1/s3"].Status != "up" {
		t.Errorf("got %v, want s1 down, s2 unresolved, s3 up", got)
	}
	wantBody(t, s.HTTPPort, "good")
}

func TestTCPServices(t *testing.T) {
	p, s := start(t)
	p.StatsSocket = "/run/hapm/haproxy.sock"
	port := freePort(t)
	echo, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echo.Close()
	go func() {
		for {
			conn, err := echo.Accept()
			if err != nil {
				return
			}
			go func() { io.Copy(conn, conn); conn.Close() }()
		}
	}()
	secure := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "passed on") }))
	defer secure.Close()
	server := func(addr net.Addr) []config.Server {
		return []config.Server{{Address: "127.0.0.1", Port: addr.(*net.TCPAddr).Port, Weight: 1, State: config.Active}}
	}
	// The host has a certificate for a wildcard. One name below it is passed on.
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(20 * time.Millisecond)
		fmt.Fprintf(w, "served here [%s]", r.Header.Get("X-Forwarded-For"))
	}))
	defer slow.Close()
	next := withHost(s, server(slow.Listener.Addr())...)
	next.Certificates = []config.Certificate{certificate(t, "*.wild.test", "*.other.test", "one.other.test")}
	next.Hosts[0].Domains, next.Hosts[0].CertificateID = []string{"*.wild.test", "one.other.test"}, 1
	next.Backends = append(next.Backends, config.Backend{ID: 2, AppID: 1, Name: "echo", Balance: "leastconn", Servers: server(echo.Addr())},
		config.Backend{ID: 3, AppID: 1, Name: "secure", Balance: "roundrobin", Servers: server(secure.Listener.Addr())})
	next.Services = []config.Service{
		{ID: 1, AppID: 1, Enabled: true, Name: "echo", Port: port, BackendID: 2},
		{ID: 2, AppID: 1, Enabled: true, Name: "secure", Domains: []string{"raw.wild.test", "*.other.test"}, BackendID: 3},
	}
	if err := p.Apply(t.Context(), next, saved); err != nil {
		t.Fatal(err)
	}

	conn, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprint(conn, "hello")
	answer := make([]byte, 5)
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.ReadFull(conn, answer); err != nil || string(answer) != "hello" {
		t.Errorf("echo: %q, %v", answer, err)
	}
	conn.Close()

	https := func(host string) string {
		c := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true, TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "tcp", fmt.Sprintf("127.0.0.1:%d", s.HTTPSPort))
			}}}
		res, err := c.Get("https://" + host + "/")
		if err != nil {
			return err.Error()
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		return string(body)
	}
	for host, want := range map[string]string{
		"a.wild.test": "served here [127.0.0.1]", "raw.wild.test": "passed on", "RAW.wild.test": "passed on",
		"x.other.test": "passed on", "one.other.test": "served here [127.0.0.1]",
	} {
		if got := https(host); got != want {
			t.Errorf("%s: got %q, want %q", host, got, want)
		}
	}

	worker, traffic, err := p.Traffic(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if c := traffic["host_1"]; c.Requests != 2 || c.Bytes == 0 {
		t.Errorf("host: %+v", c)
	}
	if c := traffic["tcp_1"]; c.Requests != 1 || c.Bytes != 10 {
		t.Errorf("echo service: %+v", c)
	}
	if c := traffic["tcp_2"]; c.Requests != 3 {
		t.Errorf("secure service: %+v", c)
	}
	if c := traffic[Total]; c.Requests != 2 {
		t.Errorf("total: %+v", c)
	}
	servers, err := p.Status(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]Counters{"backend": traffic["be_1"], "server": servers["be_1/s1"].Counters} {
		if c.Requests != 2 || c.Bytes == 0 || c.Response < 5 || c.Response > 1000 { // an average that starts at zero
			t.Errorf("%s: %+v", name, c)
		}
	}
	if c := servers["tcp_2/s1"].Counters; c.Requests != 3 || c.Bytes == 0 || c.Response != 0 {
		t.Errorf("server of the secure service: %+v", c)
	}

	// Only passed-on domains: still listens, and closes everything else.
	next.Hosts[0].CertificateID = 0
	if err := p.Apply(t.Context(), next, saved); err != nil {
		t.Fatal(err)
	}
	if got := https("raw.wild.test"); got != "passed on" {
		t.Errorf("got %q", got)
	}
	if got := https("a.wild.test"); !strings.Contains(got, "EOF") && !strings.Contains(got, "reset") {
		t.Errorf("an unknown name got %q", got)
	}

	// A server that is down is an error of its host.
	next.Backends[0].Servers = []config.Server{{Address: "127.0.0.1", Port: freePort(t), Weight: 1, State: config.Active}}
	if err := p.Apply(t.Context(), next, saved); err != nil {
		t.Fatal(err)
	}
	if code, _ := get(s.HTTPPort, "one.other.test"); code != 503 {
		t.Errorf("a server that is down gave %d", code)
	}
	before := worker
	if worker, traffic, err = p.Traffic(t.Context()); err != nil || worker == before || traffic["host_1"].Errors != 1 || traffic[Total].Errors != 1 {
		t.Errorf("errors: %+v, %v, worker %s after %s", traffic, err, worker, before)
	}

	busy := busyPort(t)
	next.Services[0].Port = busy
	if err := p.Apply(t.Context(), next, saved); err == nil || !strings.Contains(err.Error(), fmt.Sprint(busy)) {
		t.Errorf("a busy port gave %v", err)
	}
}

func TestStickyDrainAndChecks(t *testing.T) {
	p, s := start(t)
	p.StatsSocket = "/run/hapm/haproxy.sock"
	server := func(name string, healthy *atomic.Bool) config.Server {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/health" && (r.Host != domain || !healthy.Load()) {
				w.WriteHeader(500)
				return
			}
			fmt.Fprint(w, name)
		}))
		t.Cleanup(srv.Close)
		return config.Server{Address: "127.0.0.1", Port: srv.Listener.Addr().(*net.TCPAddr).Port, Weight: 1, State: config.Active}
	}
	var healthy atomic.Bool
	healthy.Store(true)
	next := withHost(s, server("a", &healthy), server("b", &healthy))
	next.Backends[0].Sticky, next.Backends[0].CheckPath = true, "/health"
	change := func(state string) {
		t.Helper()
		next.Backends[0].Servers = slices.Clone(next.Backends[0].Servers)
		next.Backends[0].Servers[0].State = state
		if err := p.Apply(t.Context(), next, saved); err != nil {
			t.Fatal(err)
		}
	}
	status := func(server, want string) {
		t.Helper()
		var got string
		for range 100 {
			live, err := p.Status(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if got = live["be_1/"+server].Status; got == want {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Errorf("%s is %s, want %s", server, got, want)
	}
	jar, _ := cookiejar.New(nil)
	visitor := &http.Client{Jar: jar, Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	ask := func(c *http.Client) string {
		req, _ := http.NewRequest("GET", fmt.Sprintf("http://127.0.0.1:%d/", s.HTTPPort), nil)
		req.Host = domain
		res, err := c.Do(req)
		if err != nil {
			return err.Error()
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		return string(body)
	}
	change(config.Active)
	status("s1", "up")
	for range 10 { // until the visitor has a cookie for server a
		if ask(visitor) == "a" {
			break
		}
		jar, _ = cookiejar.New(nil)
		visitor.Jar = jar
	}
	all := func(c *http.Client, want string) {
		t.Helper()
		for range 6 {
			if got := ask(c); got != want {
				t.Errorf("got %q, want %q", got, want)
			}
		}
	}
	all(visitor, "a")
	change(config.Drain)
	status("s1", "drain")
	all(visitor, "a") // keeps its server
	all(client, "b")
	change(config.Maintenance)
	status("s1", "maintenance")
	all(visitor, "b")
	change(config.Active)
	status("s1", "up")
	healthy.Store(false)
	status("s1", "down")
}

func TestMetrics(t *testing.T) {
	_, _ = start(t)
	c := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", "/run/hapm/metrics.sock")
	}}}
	res, err := c.Get("http://hapm/metrics")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	if !strings.Contains(string(body), `haproxy_frontend_http_requests_total{proxy="fe_http"`) {
		t.Errorf("got %s", body[:min(len(body), 500)])
	}
}

func certificate(t *testing.T, domains ...string) config.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	c := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: domains, NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, c, c, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	result := config.Certificate{ID: 1, Source: config.SourceCustom}
	if err := result.SetPEM(string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}))); err != nil {
		t.Fatal(err)
	}
	return result
}

// A server that has just stopped is still "up" until the next health check.
func TestVisitorsDoNotNoticeADeadServer(t *testing.T) {
	for _, balance := range []string{"roundrobin", "leastconn", "random", "source", "uri"} {
		p, s := start(t)
		var servers []config.Server
		stop := map[string]func(){}
		for _, name := range []string{"a", "b"} {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, name) }))
			defer srv.Close()
			stop[name] = srv.Close
			servers = append(servers, config.Server{Address: "127.0.0.1", Port: srv.Listener.Addr().(*net.TCPAddr).Port, Weight: 1})
		}
		next := withHost(s, servers...)
		next.Backends[0].Balance = balance
		if err := p.Apply(t.Context(), next, saved); err != nil {
			t.Fatal(err)
		}
		time.Sleep(200 * time.Millisecond) // for the first health check
		_, first := get(s.HTTPPort, domain)
		stop[first]() // with source and uri, all requests go to this one
		begin := time.Now()
		for i := range 6 {
			if code, body := get(s.HTTPPort, domain); code != 200 {
				t.Errorf("%s, request %d: %d %s", balance, i, code, body)
			}
		}
		if took := time.Since(begin); took > time.Second {
			t.Errorf("%s: the requests took %v", balance, took)
		}
	}
}

func TestForgedClientAddress(t *testing.T) {
	p, s := start(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, r.Header["X-Real-Ip"], r.Header["X-Forwarded-For"], r.Header["Forwarded"])
	}))
	defer srv.Close()
	next := withHost(s, config.Server{Address: "127.0.0.1", Port: srv.Listener.Addr().(*net.TCPAddr).Port, Weight: 1})
	if err := p.Apply(t.Context(), next, saved); err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest("GET", fmt.Sprintf("http://127.0.0.1:%d/", s.HTTPPort), nil)
	req.Host = domain
	for _, name := range []string{"X-Real-IP", "X-Forwarded-For"} {
		req.Header.Set(name, "192.0.2.66")
	}
	req.Header.Set("Forwarded", "for=192.0.2.66")
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if body, _ := io.ReadAll(res.Body); string(body) != "[127.0.0.1] [127.0.0.1] []" {
		t.Errorf("got %s", body)
	}
}

// Many servers refuse an HTTPS connection that does not name a domain.
func TestHealthCheckNamesTheDomain(t *testing.T) {
	p, s := start(t)
	p.StatsSocket = "/run/hapm/haproxy.sock"
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "ok") }))
	srv.TLS = &tls.Config{GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
		if hello.ServerName != domain {
			return nil, errors.New("unknown domain")
		}
		return nil, nil
	}}
	srv.StartTLS()
	defer srv.Close()
	next := withHost(s, config.Server{Address: "127.0.0.1", Port: srv.Listener.Addr().(*net.TCPAddr).Port, Weight: 1, TLS: true, TLSSkipVerify: true})
	next.Hosts = append([]config.ProxyHost{{ID: 2, AppID: 1, Domains: []string{"disabled.test"}, BackendID: 1}}, next.Hosts...)
	if err := p.Apply(t.Context(), next, saved); err != nil {
		t.Fatal(err)
	}
	var got ServerStatus
	for range 50 {
		live, err := p.Status(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if got = live["be_1/s1"]; strings.HasPrefix(got.Check, "L6") {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if got.Status != "up" || got.Check != "L6OK" {
		t.Errorf("status: %+v", got)
	}
	if w := p.Warning(); w != "" {
		t.Errorf("warning: %s", w)
	}
}
