package apply

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/netip"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/raymondcsirak/hapm/internal/config"
)

// RejectedError is a config that HAProxy cannot run on this machine. It was
// refused before it had any effect.
type RejectedError struct{ Err error }

func (e *RejectedError) Error() string { return e.Err.Error() }
func (e *RejectedError) Unwrap() error { return e.Err }

// check runs "haproxy -c" on a config file.
func (p *Pipeline) check(ctx context.Context, cfg string) error {
	cmd := exec.CommandContext(ctx, p.HAProxy, "-c", "-f", cfg)
	cmd.Env = []string{} // may hold DNS credentials while a certificate is requested
	out, err := cmd.CombinedOutput()
	if err != nil {
		return &RejectedError{fmt.Errorf("haproxy rejected the config: %w\n%s", err, out)}
	}
	return nil
}

// unresolved returns the server names that do not resolve now. HAProxy looks
// names up one by one and twice per change, and with slow DNS each failure costs
// it several seconds. Here they run at the same time, with a limit.
func unresolved(ctx context.Context, s config.State) map[string]bool {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	var mu sync.Mutex
	failed := map[string]bool{}
	seen := map[string]bool{}
	for _, b := range s.Backends {
		for _, srv := range b.Servers {
			name := srv.Address
			if _, err := netip.ParseAddr(name); err == nil || seen[name] {
				continue
			}
			seen[name] = true
			wg.Go(func() {
				if _, err := net.DefaultResolver.LookupNetIP(ctx, "ip", name); err != nil {
					mu.Lock()
					defer mu.Unlock()
					failed[name] = true
				}
			})
		}
	}
	wg.Wait()
	return failed
}

// HasIPv6 reports whether this machine can listen on IPv6. HAProxy does not
// start if it has to and cannot.
func HasIPv6() bool {
	l, err := net.Listen("tcp6", "[::]:0")
	if err != nil {
		return false
	}
	l.Close()
	return true
}

// preflight binds and releases each port. "haproxy -c" does not notice a busy
// port, and a reload that fails on one refuses connections for two seconds.
func preflight(ports []int) error {
	networks := []string{"tcp4"}
	if HasIPv6() {
		networks = append(networks, "tcp6")
	}
	var errs []error
	for _, port := range ports {
		for _, network := range networks {
			l, err := net.Listen(network, fmt.Sprintf(":%d", port))
			if err != nil {
				errs = append(errs, fmt.Errorf("port %d is not available: %w", port, err))
				break
			}
			l.Close()
		}
	}
	if len(errs) > 0 {
		return &RejectedError{errors.Join(errs...)}
	}
	return nil
}

// reload asks the HAProxy master to load the current config. The master answers
// once the new worker is running or has failed.
func (p *Pipeline) reload(ctx context.Context) error {
	current, _, err := p.workers(ctx)
	if err != nil {
		return err
	}
	out, err := command(ctx, p.MasterSocket, "reload")
	if !strings.HasPrefix(out, "Success=1") {
		return errors.Join(fmt.Errorf("haproxy failed to reload:\n%s", out), err)
	}
	// The new worker takes over the open ports from the current one. If that
	// failed, older workers have their own, and the system sends some visitors
	// there, where nobody answers.
	p.stopOldWorkers(ctx, current == "" || strings.Contains(out, "Failed to get the sockets"))
	return nil
}

const oldWorkersWarning = "HAProxy did not stop its old processes after the last change, and HAPM could not stop them either. " +
	"Some visitors still get an old configuration, access lists included. Restart the container now."

// stopOldWorkers makes sure that only the new worker takes connections. After a
// reload, the master sends a signal to the old workers to stop. Where the system
// blocks it, they would go on serving their old config next to the new one, so
// HAPM ends them through the master's socket. With force, it does not wait for
// their open connections.
func (p *Pipeline) stopOldWorkers(ctx context.Context, force bool) {
	serving, err := p.servingOldWorkers(ctx)
	for end := time.Now().Add(time.Second); (err != nil || len(serving) > 0) && time.Now().Before(end); {
		time.Sleep(20 * time.Millisecond) // the signal needs a moment
		serving, err = p.servingOldWorkers(ctx)
	}
	warning := ""
	if err = errors.Join(err, p.endWorkers(ctx, serving, force)); err != nil {
		log.Printf("cannot stop old haproxy workers: %v", err)
		warning = oldWorkersWarning
	}
	p.warning.Store(&warning)
}

// endWorkers closes the ports of workers, and ends those without connections. It
// comes back for the others.
func (p *Pipeline) endWorkers(ctx context.Context, pids []string, force bool) error {
	if p.retry != nil {
		p.retry.Stop()
	}
	var errs []error
	busy := false
	for _, pid := range pids {
		ended, err := p.endWorker(ctx, pid, force)
		errs = append(errs, err)
		busy = busy || !ended
	}
	if busy {
		p.retry = time.AfterFunc(10*time.Second, func() {
			p.mu.Lock()
			defer p.mu.Unlock()
			// Without an answer, HAProxy has restarted or is gone, and so are they.
			pids, err := p.servingOldWorkers(context.Background())
			if err != nil {
				return
			}
			// If the current worker died, HAProxy restarts, but only after the last
			// old worker is gone. Until then, nobody takes new connections.
			current, _, err := p.workers(context.Background())
			p.endWorkers(context.Background(), pids, err == nil && current == "")
		})
	}
	return errors.Join(errs...)
}

// Warning says what is wrong with the last reload, although it went live.
func (p *Pipeline) Warning() string {
	if w := p.warning.Load(); w != nil {
		return *w
	}
	return ""
}

// workers returns the PID of the current worker, or nothing if it died, and those
// of the old workers.
func (p *Pipeline) workers(ctx context.Context) (current string, old []string, err error) {
	out, err := command(ctx, p.MasterSocket, "show proc")
	if err != nil {
		return "", nil, err
	}
	for line := range strings.Lines(out) {
		// PID, type, number of reloads since it started, ...
		fields := strings.Fields(line)
		if len(fields) < 3 || fields[1] != "worker" {
			continue
		}
		if fields[2] == "0" {
			current = fields[0]
		} else {
			old = append(old, fields[0])
		}
	}
	return current, old, nil
}

// servingOldWorkers returns the PIDs of old workers that were not told to stop.
func (p *Pipeline) servingOldWorkers(ctx context.Context) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	_, old, err := p.workers(ctx)
	if err != nil {
		return nil, err
	}
	var serving []string
	for _, pid := range old {
		info, err := command(ctx, p.MasterSocket, "@!"+pid+" show info")
		if err != nil {
			return nil, err
		}
		// The answer is empty if it has just exited.
		if strings.Contains(info, "\nStopping: 0\n") {
			serving = append(serving, pid)
		}
	}
	return serving, nil
}

// endWorker closes the frontends of a worker. Open connections end after the
// current request, or when a TCP connection is done, as in a normal reload. Then
// the worker can exit.
func (p *Pipeline) endWorker(ctx context.Context, pid string, force bool) (ended bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := command(ctx, p.MasterSocket, "@!"+pid+" show stat -1 1 -1")
	if err != nil {
		return false, err
	}
	rows, err := parseStats(out)
	if err != nil {
		return false, err
	}
	for _, row := range rows {
		out, err := command(ctx, p.MasterSocket, "@!"+pid+" shutdown frontend "+row["pxname"])
		if err != nil {
			return false, err
		}
		if out = strings.TrimSpace(out); out != "" && !strings.Contains(out, "already shut down") {
			return false, fmt.Errorf("worker %s, %s: %s", pid, row["pxname"], out)
		}
	}
	info, err := command(ctx, p.MasterSocket, "@!"+pid+" show info")
	if err != nil {
		return false, err
	}
	if !force && !strings.Contains(info, "\nCurrConns: 0\n") {
		return false, nil
	}
	_, err = command(ctx, p.MasterSocket, "expert-mode on; @!"+pid+" debug dev exit 0")
	return err == nil, err
}

// ServerStatus is the live state of one server.
type ServerStatus struct {
	Status   string `json:"status"`   // "up", "down", "unresolved", "drain" or "maintenance"
	Check    string `json:"check"`    // HAProxy's result of the last health check, such as L4CON
	Sessions int64  `json:"sessions"` // open now
	Counters
}

// Status returns the live state of every server, by "backend/server" name.
func (p *Pipeline) Status(ctx context.Context) (map[string]ServerStatus, error) {
	rows, err := p.stats(ctx, "4")
	if err != nil {
		return nil, err
	}
	servers := map[string]ServerStatus{}
	for _, row := range rows {
		status := simplify(row["status"])
		if status == "up" && row["weight"] == "0" {
			status = "drain"
		}
		servers[row["pxname"]+"/"+row["svname"]] = ServerStatus{
			Status:   status,
			Check:    strings.TrimPrefix(row["check_status"], "* "), // "* " marks a running check
			Sessions: number(row["scur"]),
			Counters: counters(row),
		}
	}
	return servers, nil
}

// stats returns HAProxy's statistics of one type: 1 for frontends, 2 for
// backends, 4 for servers, or a sum of these.
func (p *Pipeline) stats(ctx context.Context, types string) ([]map[string]string, error) {
	out, err := command(ctx, p.StatsSocket, "show stat -1 "+types+" -1")
	if err != nil {
		return nil, err
	}
	return parseStats(out)
}

func parseStats(out string) ([]map[string]string, error) {
	lines, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(out, "# "))).ReadAll()
	if err != nil {
		return nil, fmt.Errorf("cannot read haproxy statistics: %w", err)
	}
	if len(lines) == 0 || !slices.Contains(lines[0], "pxname") {
		return nil, errors.New("haproxy returned no statistics")
	}
	rows := []map[string]string{}
	for _, line := range lines[1:] {
		row := map[string]string{}
		for i, value := range line {
			row[lines[0][i]] = value
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// number reads a counter. HAProxy leaves those that do not apply empty.
func number(s string) int64 {
	n, _ := strconv.ParseInt(s, 10, 64)
	return n
}

// Counters count since the last reload.
type Counters struct {
	Requests int64 `json:"requests"` // connections for a TCP service
	Errors   int64 `json:"errors"`   // answers with a 5xx status; failed connections for a TCP service
	Bytes    int64 `json:"bytes"`    // in both directions
	// Response does not count: it is the average time in ms until a backend or
	// server answers, over its last 1024 requests. It is 0 for all others.
	Response int64 `json:"response"`
}

// Add returns the sum of both, but keeps the response time.
func (c Counters) Add(o Counters) Counters {
	return Counters{c.Requests + o.Requests, c.Errors + o.Errors, c.Bytes + o.Bytes, c.Response}
}

// counters reads the row of a server or backend.
func counters(row map[string]string) Counters {
	failed := row["hrsp_5xx"]
	if failed == "" { // TCP
		failed = row["econ"]
	}
	return Counters{number(row["stot"]), number(failed), number(row["bin"]) + number(row["bout"]), number(row["rtime"])}
}

// Total is the key for the traffic of all hosts together.
const Total = "total"

// Traffic returns the counters of every host, backend and TCP service, by the name
// it has in the config, and those of all hosts together. They start at zero in
// every worker process.
func (p *Pipeline) Traffic(ctx context.Context) (worker string, _ map[string]Counters, _ error) {
	info, err := command(ctx, p.StatsSocket, "show info")
	if err != nil {
		return "", nil, err
	}
	for line := range strings.Lines(info) {
		if pid, ok := strings.CutPrefix(line, "Pid: "); ok {
			worker = strings.TrimSpace(pid)
		}
	}
	rows, err := p.stats(ctx, "3")
	if err != nil {
		return "", nil, err
	}
	result := map[string]Counters{}
	for _, row := range rows {
		switch name := row["pxname"]; {
		case name == "fe_http" || name == "fe_https":
			result[Total] = result[Total].Add(Counters{number(row["req_tot"]), number(row["hrsp_5xx"]), number(row["bin"]) + number(row["bout"]), 0})
		case strings.HasPrefix(name, "tcp_"), strings.HasPrefix(name, "be_"):
			result[name] = counters(row)
		}
	}
	out, err := command(ctx, p.StatsSocket, "show table st_hosts")
	if err != nil {
		return "", nil, err
	}
	for line := range strings.Lines(out) {
		row := map[string]string{}
		for field := range strings.FieldsSeq(line) {
			name, value, _ := strings.Cut(field, "=")
			row[name] = value
		}
		if key := row["key"]; key != "" {
			result[key] = Counters{number(row["http_req_cnt"]), number(row["gpc0"]), number(row["bytes_in_cnt"]) + number(row["bytes_out_cnt"]), 0}
		}
	}
	return worker, result, nil
}

// simplify drops details such as the "1/3" in "UP 1/3".
func simplify(status string) string {
	switch {
	case strings.HasPrefix(status, "MAINT (resolution)"):
		return "unresolved"
	case strings.HasPrefix(status, "MAINT"):
		return "maintenance"
	case strings.HasPrefix(status, "UP"):
		return "up"
	default:
		return "down"
	}
}

// command sends one command to an HAProxy socket and returns the answer.
func command(ctx context.Context, socket, line string) (string, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", socket)
	if err != nil {
		return "", fmt.Errorf("cannot reach haproxy: %w", err)
	}
	defer conn.Close()
	deadline := time.Now().Add(30 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	conn.SetDeadline(deadline)
	if _, err := io.WriteString(conn, line+"\n"); err != nil {
		return "", fmt.Errorf("cannot send %q to haproxy: %w", line, err)
	}
	// The master answers some commands only after the last one has arrived.
	if err := conn.(*net.UnixConn).CloseWrite(); err != nil {
		return "", err
	}
	out, err := io.ReadAll(conn)
	return string(out), err
}
