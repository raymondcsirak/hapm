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
	HTTPPort int         `json:"-"`
	Backends []Backend   `json:"backends"`
	Hosts    []ProxyHost `json:"hosts"`

	// The next IDs that were never used, so a stale client cannot change the
	// wrong object.
	NextBackendID int `json:"-"`
	NextHostID    int `json:"-"`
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
}

// ProxyHost is a frontend: it routes one or more domains to a backend.
type ProxyHost struct {
	ID        int      `json:"id"`
	Enabled   bool     `json:"enabled"`
	Domains   []string `json:"domains"` // "app.example.com" or "*.example.com"
	BackendID int      `json:"backend_id"`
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
		for j, d := range s.Hosts[i].Domains {
			s.Hosts[i].Domains[j] = strings.ToLower(strings.TrimSpace(d))
		}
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

	hosts, domains := map[int]bool{}, map[string]bool{}
	for _, h := range s.Hosts {
		if h.ID < 1 || hosts[h.ID] {
			bad("host id %d is invalid or used twice", h.ID)
		}
		hosts[h.ID] = true
		if !backends[h.BackendID] {
			bad("backend %d does not exist", h.BackendID)
		}
		if len(h.Domains) == 0 {
			bad("a host needs at least one domain")
		}
		for _, d := range h.Domains {
			if !validName(strings.TrimPrefix(d, "*.")) {
				bad("%q is not a valid domain", d)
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
