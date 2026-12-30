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

	// Not part of the history: going back must not bring back an old key or
	// password.
	Certificates []Certificate `json:"-"`
	AccessLists  []AccessList  `json:"-"`

	Apps     []App       `json:"apps"`
	Backends []Backend   `json:"backends"`
	Hosts    []ProxyHost `json:"hosts"`
	Services []Service   `json:"services"`

	// The next IDs that were never used, so a stale client cannot change the
	// wrong object.
	NextAppID         int `json:"-"`
	NextBackendID     int `json:"-"`
	NextHostID        int `json:"-"`
	NextServiceID     int `json:"-"`
	NextCertificateID int `json:"-"`
	NextAccessListID  int `json:"-"`

	// Revision is the ID of the last change in the history.
	Revision int `json:"-"`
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

// AddService gives the service a new ID, which it returns.
func (s *State) AddService(t Service) int {
	t.ID = s.NextServiceID
	s.NextServiceID++
	s.Services = append(s.Services, t)
	return t.ID
}

// AddCertificate gives the certificate a new ID, which it returns.
func (s *State) AddCertificate(c Certificate) int {
	c.ID = s.NextCertificateID
	s.NextCertificateID++
	s.Certificates = append(s.Certificates, c)
	return c.ID
}

// AddAccessList gives the list a new ID, which it returns.
func (s *State) AddAccessList(l AccessList) int {
	l.ID = s.NextAccessListID
	s.NextAccessListID++
	s.AccessLists = append(s.AccessLists, l)
	return l.ID
}

// Backend is a named group of servers. Any number of hosts and services can link
// to it.
type Backend struct {
	ID      int      `json:"id"`
	AppID   int      `json:"app_id"`
	Name    string   `json:"name"`    // unique
	Balance string   `json:"balance"` // one of Balances
	Servers []Server `json:"servers"`

	Sticky    bool   `json:"sticky"`     // a cookie keeps each visitor on one server
	CheckPath string `json:"check_path"` // ask for this path to check health; empty to only connect

	Advanced string `json:"advanced"` // more HAProxy lines, see directives
}

// Server receives a backend's traffic.
type Server struct {
	Address string `json:"address"` // hostname or IP address
	Port    int    `json:"port"`
	Weight  int    `json:"weight"` // 1 to 256, relative to the other servers

	TLS           bool `json:"tls"`             // speak HTTPS to the server
	TLSSkipVerify bool `json:"tls_skip_verify"` // accept any certificate from it

	State string `json:"state"` // Active, Drain or Maintenance
}

const (
	Active      = "active"
	Drain       = "drain"       // no new visitors, except those that a cookie sends here
	Maintenance = "maintenance" // no traffic and no health checks
)

// ProxyHost is a frontend: it routes one or more domains to a backend, or
// redirects them.
type ProxyHost struct {
	ID        int      `json:"id"`
	AppID     int      `json:"app_id"`
	Enabled   bool     `json:"enabled"`
	Domains   []string `json:"domains"`    // "app.example.com" or "*.example.com"
	BackendID int      `json:"backend_id"` // 0 with a redirect, or while it is not connected

	Redirect     *Redirect `json:"redirect"`
	AccessListID int       `json:"access_list_id"` // 0 for everyone

	CertificateID int  `json:"certificate_id"` // 0 for plain HTTP
	ForceHTTPS    bool `json:"force_https"`
	HSTS          bool `json:"hsts"`
}

// Service passes TCP connections to a backend without looking inside. It takes
// either all connections on a port, or those on the HTTPS port that ask for one
// of its domains, still encrypted.
type Service struct {
	ID            int      `json:"id"`
	AppID         int      `json:"app_id"`
	Enabled       bool     `json:"enabled"`
	Name          string   `json:"name"`
	Port          int      `json:"port"`           // 0 if it has domains
	Domains       []string `json:"domains"`        // empty if it has a port
	BackendID     int      `json:"backend_id"`     // 0 while it is not connected
	ProxyProtocol bool     `json:"proxy_protocol"` // tell the server the client's address
	AccessListID  int      `json:"access_list_id"` // 0 for everyone; cannot have users
}

// Live reports whether HAProxy has to know the host.
func (h ProxyHost) Live() bool { return h.Enabled && (h.BackendID != 0 || h.Redirect != nil) }

// Live reports whether HAProxy has to know the service.
func (t Service) Live() bool { return t.Enabled && t.BackendID != 0 }

// Balances lists the load balancing types. The first is the default.
var Balances = []string{"roundrobin", "leastconn", "random", "source", "uri"}

// Underscores are not valid in DNS hostnames but are common in container names.
var label = regexp.MustCompile(`^[a-z0-9_]([a-z0-9_-]{0,61}[a-z0-9_])?$`)

// Normalize fills in defaults and lower-cases names, as a user would expect.
func (s *State) Normalize() {
	for i := range s.Apps {
		s.Apps[i].Name = strings.TrimSpace(s.Apps[i].Name)
	}
	for i := range s.Backends {
		b := &s.Backends[i]
		b.Name = strings.TrimSpace(b.Name)
		if b.Name == "" {
			b.Name = s.backendName(b.AppID)
		}
		if b.Balance == "" {
			b.Balance = Balances[0]
		}
		for j := range b.Servers {
			srv := &b.Servers[j]
			srv.Address = strings.ToLower(strings.TrimSpace(srv.Address))
			if srv.Weight == 0 {
				srv.Weight = 1
			}
			if srv.State == "" {
				srv.State = Active
			}
		}
	}
	for i := range s.Hosts {
		normalizeDomains(s.Hosts[i].Domains)
		if r := s.Hosts[i].Redirect; r != nil {
			r.URL = strings.TrimSpace(r.URL)
			if r.Code == 0 {
				r.Code = RedirectCodes[0]
			}
		}
	}
	for i := range s.AccessLists {
		l := &s.AccessLists[i]
		l.Name = strings.TrimSpace(l.Name)
		if l.Rules == nil {
			l.Rules = []AccessRule{}
		}
		if l.Users == nil {
			l.Users = []AccessUser{}
		}
		for j := range l.Rules {
			l.Rules[j].Source = strings.TrimSpace(l.Rules[j].Source)
		}
	}
	for i := range s.Services {
		t := &s.Services[i]
		t.Name = strings.TrimSpace(t.Name)
		if t.Domains == nil {
			t.Domains = []string{}
		}
		normalizeDomains(t.Domains)
	}
	for i := range s.Certificates {
		normalizeDomains(s.Certificates[i].Domains)
	}
}

// backendName returns a free name for a backend of an app.
func (s *State) backendName(appID int) string {
	base := "Backend"
	for _, a := range s.Apps {
		if a.ID == appID {
			base = a.Name
		}
	}
	name := base
	for n := 2; slices.ContainsFunc(s.Backends, func(b Backend) bool { return b.Name == name }); n++ {
		name = fmt.Sprintf("%s %d", string([]rune(base)[:min(len([]rune(base)), 90)]), n)
	}
	return name
}

func normalizeDomains(domains []string) {
	for i, d := range domains {
		domains[i] = strings.ToLower(strings.TrimSpace(d))
	}
}

// Validate reports every problem in the state. Everything that passes is safe
// to write into an HAProxy config or map file without quoting. The
// exceptions are names of apps, backends, services and access lists, which are never
// rendered, and the advanced field, for which there is advancedLines.
func (s State) Validate() error {
	var errs []error
	bad := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	if !validPort(s.HTTPPort) {
		bad("HTTP port %d is not between 1 and 65535", s.HTTPPort)
	}
	if !validPort(s.HTTPSPort) || s.HTTPSPort == s.HTTPPort {
		bad("HTTPS port %d is not usable", s.HTTPSPort)
	}

	apps := map[int]bool{}
	for _, a := range s.Apps {
		if a.ID < 1 || apps[a.ID] {
			bad("app id %d is invalid or used twice", a.ID)
		}
		apps[a.ID] = true
		if !validLabel(a.Name) {
			bad("app name %q must have 1 to 100 printable characters", a.Name)
		}
		if !appIcon.MatchString(a.Icon) {
			bad("%q is not the name of an icon", a.Icon)
		}
	}

	backends, names := map[int]Backend{}, map[string]bool{}
	for _, b := range s.Backends {
		if !apps[b.AppID] {
			bad("app %d does not exist", b.AppID)
		}
		if _, ok := backends[b.ID]; b.ID < 1 || ok {
			bad("backend id %d is invalid or used twice", b.ID)
		}
		backends[b.ID] = b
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
		if b.CheckPath != "" && !checkPath.MatchString(b.CheckPath) {
			bad("%q is not a path for a health check; it must start with / and have no spaces", b.CheckPath)
		}
		if _, err := advancedLines(b.Advanced); err != nil {
			bad("backend %q: %w", b.Name, err)
		}
		for _, srv := range b.Servers {
			if srv.State != Active && srv.State != Drain && srv.State != Maintenance {
				bad("%q is not a server state", srv.State)
			}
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
			if c.Source == SourceACME && c.Challenge != DNS01 && strings.HasPrefix(d, "*") {
				bad("a certificate for %q needs the DNS check", d)
			}
		}
		if c.Source == SourceACME && c.Challenge != HTTP01 && c.Challenge != TLSALPN01 && c.Challenge != DNS01 {
			bad("%q is not a way to prove a domain; use %s, %s or %s", c.Challenge, HTTP01, TLSALPN01, DNS01)
		}
		if (c.Challenge == DNS01) != (c.DNSCredentialID != 0) {
			bad("the DNS check needs a Cloudflare account, and only that")
		}
	}

	lists, listNames := map[int]AccessList{}, map[string]bool{}
	for _, l := range s.AccessLists {
		if _, ok := lists[l.ID]; l.ID < 1 || ok {
			bad("access list id %d is invalid or used twice", l.ID)
		}
		lists[l.ID] = l
		if listNames[l.Name] {
			bad("access list name %q is used twice", l.Name)
		}
		listNames[l.Name] = true
		l.validate(bad)
	}

	hosts, domains := map[int]bool{}, map[string]bool{}
	for _, h := range s.Hosts {
		if h.ID < 1 || hosts[h.ID] {
			bad("host id %d is invalid or used twice", h.ID)
		}
		hosts[h.ID] = true
		if r := h.Redirect; r != nil {
			if h.BackendID != 0 {
				bad("a host has either a backend or a redirect")
			}
			if len(r.URL) > 2000 || !redirectURL.MatchString(r.URL) {
				bad("%q is not a full URL such as https://example.com/page", r.URL)
			}
			if r.KeepPath && strings.ContainsAny(r.URL, "?#") {
				bad("a redirect that keeps the path cannot have a ? or # in its URL")
			}
			if !slices.Contains(RedirectCodes, r.Code) {
				bad("%d is not a redirect status; use one of %v", r.Code, RedirectCodes)
			}
		} else if b, ok := backends[h.BackendID]; !ok && h.BackendID != 0 {
			bad("backend %d does not exist", h.BackendID)
		} else if ok && b.AppID != h.AppID {
			bad("backend %q belongs to another app", b.Name)
		}
		if !apps[h.AppID] {
			bad("app %d does not exist", h.AppID)
		}
		if _, ok := lists[h.AccessListID]; !ok && h.AccessListID != 0 {
			bad("access list %d does not exist", h.AccessListID)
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

	services, ports, passed := map[int]bool{}, map[int]bool{}, map[string]bool{}
	secure := map[string]bool{} // domains that hosts serve on the HTTPS port
	for _, h := range s.Hosts {
		for _, d := range h.Domains {
			secure[d] = h.CertificateID != 0
		}
	}
	for _, t := range s.Services {
		if t.ID < 1 || services[t.ID] {
			bad("service id %d is invalid or used twice", t.ID)
		}
		services[t.ID] = true
		if !validLabel(t.Name) {
			bad("service name %q must have 1 to 100 printable characters", t.Name)
		}
		if b, ok := backends[t.BackendID]; !ok && t.BackendID != 0 {
			bad("backend %d does not exist", t.BackendID)
		} else if ok && b.AppID != t.AppID {
			bad("backend %q belongs to another app", b.Name)
		} else if b.Balance == "uri" {
			bad("backend %q balances by URL, which a TCP service cannot see", b.Name)
		}
		if !apps[t.AppID] {
			bad("app %d does not exist", t.AppID)
		}
		if l, ok := lists[t.AccessListID]; !ok && t.AccessListID != 0 {
			bad("access list %d does not exist", t.AccessListID)
		} else if len(l.Users) > 0 {
			bad("access list %q asks for a password, which a TCP service cannot do", l.Name)
		}
		if (t.Port == 0) == (len(t.Domains) == 0) {
			bad("service %q needs either a port or domains", t.Name)
		}
		if t.Port != 0 {
			if !validPort(t.Port) {
				bad("port %d is not between 1 and 65535", t.Port)
			}
			if t.Port == s.HTTPPort || t.Port == s.HTTPSPort {
				bad("port %d is for hosts", t.Port)
			}
			if ports[t.Port] {
				bad("port %d is used twice", t.Port)
			}
			ports[t.Port] = true
		}
		for _, d := range t.Domains {
			if !validDomain(d) {
				bad("%q is not a valid domain", d)
			}
			if passed[d] {
				bad("domain %q is used by two services", d)
			}
			passed[d] = true
			if secure[d] {
				bad("domain %q belongs to a host with a certificate, so its connections cannot be passed on encrypted", d)
			}
		}
	}
	return errors.Join(errs...)
}

// checkPath leaves out characters that mean something to HAProxy.
var checkPath = regexp.MustCompile(`^/[A-Za-z0-9/._~?=&%+:@,;!-]{0,250}$`)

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
