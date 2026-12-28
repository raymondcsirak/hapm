package apply

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/raymondcsirak/hapm/internal/config"
)

// check runs "haproxy -c" on a config file.
func (p *Pipeline) check(ctx context.Context, cfg string) error {
	cmd := exec.CommandContext(ctx, p.HAProxy, "-c", "-f", cfg)
	cmd.Env = []string{} // may hold DNS credentials while a certificate is requested
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("haproxy rejected the config: %w\n%s", err, out)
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
	return errors.Join(errs...)
}

// reload asks the HAProxy master to load the current config. The master answers
// once the new worker is running or has failed.
func (p *Pipeline) reload(ctx context.Context) error {
	out, err := command(ctx, p.MasterSocket, "reload")
	if !strings.HasPrefix(out, "Success=1") {
		return errors.Join(fmt.Errorf("haproxy failed to reload:\n%s", out), err)
	}
	return nil
}

// ServerStatus is the live state of one server.
type ServerStatus struct {
	Status string `json:"status"` // "up", "down", "unresolved" or "maintenance"
	Check  string `json:"check"`  // HAProxy's result of the last health check, such as L4CON
}

// Status returns the live state of every server, by "backend/server" name.
func (p *Pipeline) Status(ctx context.Context) (map[string]ServerStatus, error) {
	out, err := command(ctx, p.StatsSocket, "show stat -1 4 -1")
	if err != nil {
		return nil, err
	}
	rows, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(out, "# "))).ReadAll()
	if err != nil {
		return nil, fmt.Errorf("cannot read haproxy statistics: %w", err)
	}
	if len(rows) == 0 {
		return nil, errors.New("haproxy returned no statistics")
	}
	column := map[string]int{}
	for i, name := range rows[0] {
		column[name] = i
	}
	for _, name := range []string{"pxname", "svname", "status", "check_status"} {
		if _, ok := column[name]; !ok {
			return nil, fmt.Errorf("haproxy statistics have no %s column", name)
		}
	}
	servers := map[string]ServerStatus{}
	for _, row := range rows[1:] {
		servers[row[column["pxname"]]+"/"+row[column["svname"]]] = ServerStatus{
			Status: simplify(row[column["status"]]),
			Check:  strings.TrimPrefix(row[column["check_status"]], "* "), // "* " marks a running check
		}
	}
	return servers, nil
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
	conn.SetDeadline(time.Now().Add(30 * time.Second))
	if _, err := io.WriteString(conn, line+"\n"); err != nil {
		return "", fmt.Errorf("cannot send %q to haproxy: %w", line, err)
	}
	out, err := io.ReadAll(conn)
	return string(out), err
}
