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

var tmpl = template.Must(template.New("haproxy.cfg").Funcs(template.FuncMap{
	"address": address, "backend": BackendName, "server": ServerName, "tls": serverTLS,
}).Parse(source))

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
	files := Files{}
	add := func(file, format string, args ...any) { files[file] += fmt.Sprintf(format+"\n", args...) }
	for _, name := range []string{"domains", "wildcards", "backends", "https", "force-https", "hsts", "acme"} {
		files["maps/"+name+".map"] = ""
	}
	issued := s.issued()
	used := map[int]bool{}
	for _, h := range s.Hosts {
		if !h.Enabled {
			continue
		}
		key := fmt.Sprintf("host_%d", h.ID)
		for _, d := range h.Domains {
			if suffix, ok := strings.CutPrefix(d, "*"); ok {
				add("maps/wildcards.map", "%s %s", suffix, key)
			} else {
				add("maps/domains.map", "%s %s", d, key)
			}
		}
		add("maps/backends.map", "%s %s", key, BackendName(h.BackendID))
		if !issued[h.CertificateID] {
			continue
		}
		used[h.CertificateID] = true
		add("maps/https.map", "%s 1", key)
		if h.ForceHTTPS {
			add("maps/force-https.map", "%s 1", key)
		}
		if h.HSTS {
			add("maps/hsts.map", "%s 1", key)
		}
	}
	managed := map[string]bool{} // two certificates can have the same domain
	for _, c := range s.Certificates {
		if used[c.ID] {
			file := fmt.Sprintf("certs/%d.pem", c.ID)
			files[file] = c.PEM
			add("certs.list", "%s", file)
		}
		if c.Source == SourceACME && c.Challenge == HTTP01 {
			for _, d := range c.Domains {
				if !managed[d] {
					managed[d] = true
					add("maps/acme.map", "%s 1", d)
				}
			}
		}
	}
	var cfg strings.Builder
	err := tmpl.Execute(&cfg, struct {
		State
		TLSHosts   bool
		Unresolved map[string]bool
	}{s, len(used) > 0, unresolved})
	files["haproxy.cfg"] = cfg.String()
	return files, err
}

// issued returns the certificates that can be used now.
func (s State) issued() map[int]bool {
	ids := map[int]bool{}
	for _, c := range s.Certificates {
		if c.PEM != "" {
			ids[c.ID] = true
		}
	}
	return ids
}

// Ports lists the TCP ports HAProxy listens on for this state.
func (s State) Ports() []int {
	issued := s.issued()
	for _, h := range s.Hosts {
		if h.Enabled && issued[h.CertificateID] {
			return []int{s.HTTPPort, s.HTTPSPort}
		}
	}
	return []int{s.HTTPPort}
}

func address(s Server) string {
	if ip, err := netip.ParseAddr(s.Address); err == nil && ip.Is6() {
		return fmt.Sprintf("[%s]:%d", s.Address, s.Port)
	}
	return fmt.Sprintf("%s:%d", s.Address, s.Port)
}

// serverTLS returns the options for HTTPS to a server. It is asked for, and has
// to prove, its own name. A server without a name gets the visitor's domain.
func serverTLS(s Server) string {
	if !s.TLS {
		return ""
	}
	options := " ssl verify required ca-file @system-ca"
	if s.TLSSkipVerify {
		options = " ssl verify none"
	}
	if _, err := netip.ParseAddr(s.Address); err == nil {
		return options + " sni var(txn.domain)"
	}
	return fmt.Sprintf("%s sni str(%s) check-sni %s", options, s.Address, s.Address)
}
