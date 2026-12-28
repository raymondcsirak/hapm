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
	Funcs(template.FuncMap{"address": address}).Parse(source))

// Files maps a path relative to the generation directory to its content.
type Files map[string]string

// Render validates the state and turns it into HAProxy files. The same state
// always gives the same output.
func Render(s State) (Files, error) {
	if err := s.Validate(); err != nil {
		return nil, err
	}
	var cfg, hosts, wildcards strings.Builder
	if err := tmpl.Execute(&cfg, s); err != nil {
		return nil, err
	}
	for _, h := range s.Hosts {
		for _, d := range h.Domains {
			if suffix, ok := strings.CutPrefix(d, "*"); ok {
				fmt.Fprintf(&wildcards, "%s be_host_%d\n", suffix, h.ID)
			} else {
				fmt.Fprintf(&hosts, "%s be_host_%d\n", d, h.ID)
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

func address(u Upstream) string {
	if ip, err := netip.ParseAddr(u.Address); err == nil && ip.Is6() {
		return fmt.Sprintf("[%s]:%d", u.Address, u.Port)
	}
	return fmt.Sprintf("%s:%d", u.Address, u.Port)
}
