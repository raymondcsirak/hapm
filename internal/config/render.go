package config

import (
	_ "embed"
	"fmt"
	"net/netip"
	"strings"
	"text/template"
)

//go:embed haproxy.cfg.tmpl
var source string

var tmpl = template.Must(template.New("haproxy.cfg").
	Funcs(template.FuncMap{"address": address, "backend": BackendName, "server": ServerName}).Parse(source))

// BackendName is what HAProxy calls a backend. It appears in logs and statistics.
func BackendName(id int) string { return fmt.Sprintf("be_%d", id) }

// ServerName is what HAProxy calls the server at this position in a backend.
func ServerName(index int) string { return fmt.Sprintf("s%d", index+1) }

// Files maps a path relative to the generation directory to its content.
type Files map[string]string

// Render validates the state and turns it into HAProxy files. The same input
// always gives the same output. HAProxy does not look up unresolved names while
// it starts, only later.
func Render(s State, unresolved map[string]bool) (Files, error) {
	if err := s.Validate(); err != nil {
		return nil, err
	}
	var cfg, hosts, wildcards strings.Builder
	if err := tmpl.Execute(&cfg, struct {
		State
		Unresolved map[string]bool
	}{s, unresolved}); err != nil {
		return nil, err
	}
	for _, h := range s.Hosts {
		if !h.Enabled {
			continue
		}
		for _, d := range h.Domains {
			if suffix, ok := strings.CutPrefix(d, "*"); ok {
				fmt.Fprintf(&wildcards, "%s %s\n", suffix, BackendName(h.BackendID))
			} else {
				fmt.Fprintf(&hosts, "%s %s\n", d, BackendName(h.BackendID))
			}
		}
	}
	return Files{
		"haproxy.cfg":        cfg.String(),
		"maps/hosts.map":     hosts.String(),
		"maps/wildcards.map": wildcards.String(),
	}, nil
}

// Ports lists the TCP ports HAProxy listens on for this state.
func (s State) Ports() []int { return []int{s.HTTPPort} }

func address(u Server) string {
	if ip, err := netip.ParseAddr(u.Address); err == nil && ip.Is6() {
		return fmt.Sprintf("[%s]:%d", u.Address, u.Port)
	}
	return fmt.Sprintf("%s:%d", u.Address, u.Port)
}
