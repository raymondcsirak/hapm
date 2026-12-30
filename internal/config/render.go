package config

import (
	"cmp"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"text/template"
)

//go:embed haproxy.cfg.tmpl
var source string

var tmpl = template.Must(template.New("haproxy.cfg").Funcs(template.FuncMap{
	"address": address, "backend": BackendName, "service": ServiceName, "server": ServerName,
	"options": serverOptions, "cookie": serverCookie,
	"access": AccessName, "advanced": advancedLines,
}).Parse(source))

// BackendName is what HAProxy calls a backend. It appears in logs and statistics.
func BackendName(id int) string { return fmt.Sprintf("be_%d", id) }

// ServiceName is what HAProxy calls the backend of a TCP service. It has its own
// one, because a backend for hosts looks inside HTTP.
func ServiceName(id int) string { return fmt.Sprintf("tcp_%d", id) }

// HostKey is the name of a host in maps and in the traffic table.
func HostKey(id int) string { return fmt.Sprintf("host_%d", id) }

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
	for _, name := range []string{"domains", "wildcards", "backends", "https", "force-https", "hsts", "access", "acme", "acme-tls", "passthrough", "passthrough-wildcards"} {
		files["maps/"+name+".map"] = ""
	}
	issued := s.issued()
	used := map[int]bool{}
	var redirects []redirect
	for _, h := range s.Hosts {
		if !h.Live() {
			continue
		}
		key := HostKey(h.ID)
		for _, d := range h.Domains {
			if suffix, ok := strings.CutPrefix(d, "*"); ok {
				add("maps/wildcards.map", "%s %s", suffix, key)
			} else {
				add("maps/domains.map", "%s %s", d, key)
			}
		}
		if h.Redirect != nil {
			redirects = append(redirects, redirect{key, h.Redirect.rule(), issued[h.CertificateID]})
		} else {
			add("maps/backends.map", "%s %s", key, BackendName(h.BackendID))
		}
		if h.AccessListID != 0 {
			add("maps/access.map", "%s %s", key, AccessName(h.AccessListID))
		}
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
	managed := map[string]bool{} // two certificates can have the same domain and challenge
	for _, c := range s.Certificates {
		if used[c.ID] {
			file := fmt.Sprintf("certs/%d.pem", c.ID)
			files[file] = c.PEM
			add("certs.list", "%s", file)
		}
		file := map[string]string{HTTP01: "maps/acme.map", TLSALPN01: "maps/acme-tls.map"}[c.Challenge]
		if c.Source != SourceACME || file == "" {
			continue
		}
		for _, d := range c.Domains {
			if !managed[file+d] {
				managed[file+d] = true
				add(file, "%s 1", d)
			}
		}
	}
	passthrough := false
	for _, t := range s.Services {
		if !t.Live() {
			continue
		}
		for _, d := range t.Domains {
			passthrough = true
			if suffix, ok := strings.CutPrefix(d, "*"); ok {
				add("maps/passthrough-wildcards.map", "%s %s", suffix, ServiceName(t.ID))
			} else {
				add("maps/passthrough.map", "%s %s", d, ServiceName(t.ID))
			}
		}
	}
	var cfg strings.Builder
	err := tmpl.Execute(&cfg, struct {
		State
		TLSHosts      bool
		Passthrough   bool
		TLSChallenges bool
		Redirects     []redirect
		Unresolved    map[string]bool
	}{s, len(used) > 0, passthrough, s.tlsChallenges(), redirects, unresolved})
	files["haproxy.cfg"] = cfg.String()
	return files, err
}

type redirect struct {
	Host, Rule string
	HTTPS      bool
}

// AccessList returns the list with this ID, or nil.
func (s State) AccessList(id int) *AccessList {
	for i := range s.AccessLists {
		if s.AccessLists[i].ID == id {
			return &s.AccessLists[i]
		}
	}
	return nil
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

// tlsChallenges reports whether the certificate authority may ask on the HTTPS
// port, also before there is anything else to serve there.
func (s State) tlsChallenges() bool {
	return slices.ContainsFunc(s.Certificates, func(c Certificate) bool { return c.Source == SourceACME && c.Challenge == TLSALPN01 })
}

// Ports lists the TCP ports HAProxy listens on for this state.
func (s State) Ports() []int {
	ports := []int{s.HTTPPort}
	issued, https := s.issued(), s.tlsChallenges()
	for _, h := range s.Hosts {
		https = https || h.Live() && issued[h.CertificateID]
	}
	for _, t := range s.Services {
		if t.Live() && t.Port != 0 {
			ports = append(ports, t.Port)
		}
		https = https || t.Live() && len(t.Domains) > 0
	}
	if https {
		ports = append(ports, s.HTTPSPort)
	}
	return ports
}

// Backend returns the backend with this ID, or nil.
func (s State) Backend(id int) *Backend {
	for i := range s.Backends {
		if s.Backends[i].ID == id {
			return &s.Backends[i]
		}
	}
	return nil
}

// CheckHost returns the Host header for health checks of a backend.
func (s State) CheckHost(backendID int) string {
	return cmp.Or(s.firstDomain(backendID), "localhost")
}

// firstDomain returns the first domain that leads to a backend now, or nothing.
// Health checks use it, since a server may refuse others.
func (s State) firstDomain(backendID int) string {
	for _, h := range s.Hosts {
		for _, d := range h.Domains {
			if h.Enabled && h.BackendID == backendID && !strings.HasPrefix(d, "*") {
				return d
			}
		}
	}
	return ""
}

func serverOptions(s Server) string {
	switch s.State {
	case Drain:
		return "weight 0 check"
	case Maintenance:
		return fmt.Sprintf("weight %d check disabled", s.Weight)
	}
	return fmt.Sprintf("weight %d check", s.Weight)
}

// serverCookie stays the same when servers are added, removed or sorted, and
// does not tell visitors the address.
func serverCookie(s Server) string {
	sum := sha256.Sum256([]byte(address(s)))
	return hex.EncodeToString(sum[:6])
}

func address(s Server) string {
	if ip, err := netip.ParseAddr(s.Address); err == nil && ip.Is6() {
		return fmt.Sprintf("[%s]:%d", s.Address, s.Port)
	}
	return fmt.Sprintf("%s:%d", s.Address, s.Port)
}

// TLSOptions returns the options for HTTPS to a server. It is asked for, and has
// to prove, its own name. A server without a name gets the visitor's domain.
func (st State) TLSOptions(backendID int, s Server) string {
	if !s.TLS {
		return ""
	}
	options := " ssl verify required ca-file @system-ca"
	if s.TLSSkipVerify {
		options = " ssl verify none"
	}
	if _, err := netip.ParseAddr(s.Address); err == nil {
		options += " sni var(txn.domain)"
		if domain := st.firstDomain(backendID); domain != "" {
			options += " check-sni " + domain
		}
		return options
	}
	return fmt.Sprintf("%s sni str(%s) check-sni %s", options, s.Address, s.Address)
}
