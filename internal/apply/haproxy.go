package apply

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os/exec"
	"strings"
	"time"
)

// check runs "haproxy -c" on a config file.
func (p *Pipeline) check(ctx context.Context, cfg string) error {
	out, err := exec.CommandContext(ctx, p.HAProxy, "-c", "-f", cfg).CombinedOutput()
	if err != nil {
		return fmt.Errorf("haproxy rejected the config: %w\n%s", err, out)
	}
	return nil
}

// preflight binds and releases each port. "haproxy -c" does not notice a busy
// port, and a reload that fails on one refuses connections for two seconds.
func preflight(ports []int) error {
	var errs []error
	for _, port := range ports {
		l, err := net.Listen("tcp4", fmt.Sprintf(":%d", port))
		if err != nil {
			errs = append(errs, fmt.Errorf("port %d is not available: %w", port, err))
			continue
		}
		l.Close()
	}
	return errors.Join(errs...)
}

// reload asks the HAProxy master to load the current config. The master answers
// once the new worker is running or has failed.
func (p *Pipeline) reload(ctx context.Context) error {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", p.MasterSocket)
	if err != nil {
		return fmt.Errorf("cannot reach the haproxy master: %w", err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(30 * time.Second))
	if _, err := io.WriteString(conn, "reload\n"); err != nil {
		return fmt.Errorf("cannot send the reload: %w", err)
	}
	out, err := io.ReadAll(conn)
	if !strings.HasPrefix(string(out), "Success=1") {
		return errors.Join(fmt.Errorf("haproxy failed to reload:\n%s", out), err)
	}
	return nil
}
