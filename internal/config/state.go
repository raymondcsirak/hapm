// Package config holds the desired proxy state and renders it to HAProxy files.
package config

import (
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// State is everything the renderer needs. Its JSON form is what the apply
// history stores and what the API uses.
type State struct {
	HTTPPort  int  `json:"-"`
	HTTPSPort int  `json:"-"` // used once a host has a certificate
	IPv6      bool `json:"-"` // whether this machine can listen on IPv6

	// Not part of the history: going back must not bring back an old key.
	Certificates []Certificate `json:"-"`

	Backends []Backend   `json:"backends"`
	Hosts    []ProxyHost `json:"hosts"`

	// The next IDs that were never used, so a stale client cannot change the
	// wrong object.
	NextBackendID     int `json:"-"`
	NextHostID        int `json:"-"`
	NextCertificateID int `json:"-"`
}

// AddBackend gives the backend a new ID, which it returns.
func (s *State) AddBackend(b Backend) int {
	b.ID = s.NextBackendID
	s.NextBackendID++
	s.Backends = append(s.Backends, b)
	return b.ID
}

// AddHost gives the host a new ID, which it returns.
func (s *State) AddHost(h ProxyHost) int {
	h.ID = s.NextHostID
	s.NextHostID++
	s.Hosts = append(s.Hosts, h)
	return h.ID
}

// AddCertificate gives the certificate a new ID, which it returns.
func (s *State) AddCertificate(c Certificate) int {
	c.ID = s.NextCertificateID
	s.NextCertificateID++
	s.Certificates = append(s.Certificates, c)
	return c.ID
}

// Backend is a named group of servers. Any number of hosts can link to it.
type Backend struct {
	ID      int      `json:"id"`
	Name    string   `json:"name"`
	Balance string   `json:"balance"` // one of Balances
	Servers []Server `json:"servers"`
}

// Server receives a backend's traffic.
type Server struct {
	Address string `json:"address"` // hostname or IP address
	Port    int    `json:"port"`
	Weight  int    `json:"weight"` // 1 to 256, relative to the other servers

	TLS           bool `json:"tls"`             // speak HTTPS to the server
	TLSSkipVerify bool `json:"tls_skip_verify"` // accept any certificate from it
}

// ProxyHost is a frontend: it routes one or more domains to a backend.
type ProxyHost struct {
	ID        int      `json:"id"`
	Enabled   bool     `json:"enabled"`
	Domains   []string `json:"domains"` // "app.example.com" or "*.example.com"
	BackendID int      `json:"backend_id"`

	CertificateID int  `json:"certificate_id"` // 0 for plain HTTP
	ForceHTTPS    bool `json:"force_https"`
	HSTS          bool `json:"hsts"`
}

// Balances lists the load balancing types. The first is the default.
var Balances = []string{"roundrobin", "leastconn", "random", "source", "uri"}

// Underscores are not valid in DNS hostnames but are common in container names.
var label = regexp.MustCompile(`^[a-z0-9_]([a-z0-9_-]{0,61}[a-z0-9_])?$`)

// Normalize fills in defaults and lower-cases names, as a user would expect.
func (s *State) Normalize() {
	for i := range s.Backends {
		b := &s.Backends[i]
		b.Name = strings.TrimSpace(b.Name)
		if b.Balance == "" {
			b.Balance = Balances[0]
		}
		for j := range b.Servers {
			srv := &b.Servers[j]
			srv.Address = strings.ToLower(strings.TrimSpace(srv.Address))
			if srv.Weight == 0 {
				srv.Weight = 1
			}
		}
	}
	for i := range s.Hosts {
		normalizeDomains(s.Hosts[i].Domains)
	}
	for i := range s.Certificates {
		normalizeDomains(s.Certificates[i].Domains)
	}
}

func normalizeDomains(domains []string) {
	for i, d := range domains {
		domains[i] = strings.ToLower(strings.TrimSpace(d))
	}
}

// Validate reports every problem in the state. Everything that passes is safe
// to write into an HAProxy config or map file without quoting. Backend names
// are the exception: they are never rendered.
func (s State) Validate() error {
	var errs []error
	bad := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	if !validPort(s.HTTPPort) {
		bad("HTTP port %d is not between 1 and 65535", s.HTTPPort)
	}
	if !validPort(s.HTTPSPort) || s.HTTPSPort == s.HTTPPort {
		bad("HTTPS port %d is not usable", s.HTTPSPort)
	}

	backends, names := map[int]bool{}, map[string]bool{}
	for _, b := range s.Backends {
		if b.ID < 1 || backends[b.ID] {
			bad("backend id %d is invalid or used twice", b.ID)
		}
		backends[b.ID] = true
		if !validLabel(b.Name) {
			bad("backend name %q must have 1 to 100 printable characters", b.Name)
		}
		if names[b.Name] {
			bad("backend name %q is used twice", b.Name)
		}
		names[b.Name] = true
		if !slices.Contains(Balances, b.Balance) {
			bad("%q is not a load balancing type; use one of %s", b.Balance, strings.Join(Balances, ", "))
		}
		if len(b.Servers) == 0 {
			bad("backend %q has no server", b.Name)
		}
		for _, srv := range b.Servers {
			if !validAddress(srv.Address) {
				bad("%q is not a valid hostname or IP address", srv.Address)
			}
			if !validPort(srv.Port) {
				bad("server port %d is not between 1 and 65535", srv.Port)
			}
			if srv.Weight < 1 || srv.Weight > 256 {
				bad("server weight %d is not between 1 and 256", srv.Weight)
			}
		}
	}

	certificates := map[int]Certificate{}
	for _, c := range s.Certificates {
		if _, ok := certificates[c.ID]; c.ID < 1 || ok {
			bad("certificate id %d is invalid or used twice", c.ID)
		}
		certificates[c.ID] = c
		if len(c.Domains) == 0 {
			bad("a certificate needs at least one domain")
		}
		for _, d := range c.Domains {
			if !validDomain(d) {
				bad("%q is not a valid domain", d)
			}
			if c.Source == SourceACME && c.Challenge == HTTP01 && strings.HasPrefix(d, "*") {
				bad("a certificate for %q needs the DNS check", d)
			}
		}
		if c.Source == SourceACME && c.Challenge != HTTP01 && c.Challenge != DNS01 {
			bad("%q is not a way to prove a domain; use %s or %s", c.Challenge, HTTP01, DNS01)
		}
		if (c.Challenge == DNS01) != (c.DNSCredentialID != 0) {
			bad("the DNS check needs a DNS account, and only that")
		}
	}

	hosts, domains := map[int]bool{}, map[string]bool{}
	for _, h := range s.Hosts {
		if h.ID < 1 || hosts[h.ID] {
			bad("host id %d is invalid or used twice", h.ID)
		}
		hosts[h.ID] = true
		if !backends[h.BackendID] {
			bad("backend %d does not exist", h.BackendID)
		}
		if _, ok := certificates[h.CertificateID]; !ok && h.CertificateID != 0 {
			bad("certificate %d does not exist", h.CertificateID)
		}
		if h.CertificateID == 0 && (h.ForceHTTPS || h.HSTS) {
			bad("forcing HTTPS needs a certificate")
		}
		if h.HSTS && !h.ForceHTTPS {
			bad("HSTS needs forced HTTPS")
		}
		if len(h.Domains) == 0 {
			bad("a host needs at least one domain")
		}
		for _, d := range h.Domains {
			if !validDomain(d) {
				bad("%q is not a valid domain", d)
			}
			if c, ok := certificates[h.CertificateID]; ok && !c.Covers(d) {
				bad("the certificate for %s does not cover %q", strings.Join(c.Domains, ", "), d)
			}
			if domains[d] {
				bad("domain %q is used twice", d)
			}
			domains[d] = true
		}
	}
	return errors.Join(errs...)
}

func validPort(p int) bool { return p >= 1 && p <= 65535 }

func validDomain(d string) bool { return validName(strings.TrimPrefix(d, "*.")) }

func validLabel(s string) bool {
	n := utf8.RuneCountInString(s)
	return utf8.ValidString(s) && n >= 1 && n <= 100 &&
		!strings.ContainsFunc(s, func(r rune) bool { return !unicode.IsPrint(r) })
}

func validName(name string) bool {
	if len(name) > 253 {
		return false
	}
	for l := range strings.SplitSeq(name, ".") {
		if !label.MatchString(l) {
			return false
		}
	}
	return true
}

func validAddress(a string) bool {
	if ip, err := netip.ParseAddr(a); err == nil {
		return ip.Zone() == ""
	}
	return validName(strings.ToLower(a))
}
