package apply

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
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
	s.Backends = []config.Backend{{ID: 1, Name: "app", Balance: "roundrobin", Servers: u}}
	s.Hosts = []config.ProxyHost{{ID: 1, Enabled: true, Domains: []string{domain}, BackendID: 1}}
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
