// Package config holds the desired proxy state and renders it to HAProxy files.
package config

import (
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"strings"
)

// State is everything the renderer needs.
type State struct {
	HTTPPort int
	Hosts    []ProxyHost
}

// ProxyHost routes one or more domains to one or more upstreams.
type ProxyHost struct {
	ID        int
	Domains   []string // "app.example.com" or "*.example.com"
	Upstreams []Upstream
}

// Upstream is a server that receives traffic.
type Upstream struct {
	Address string // hostname or IP address
	Port    int
}

// Underscores are not valid in DNS hostnames but are common in container names.
var label = regexp.MustCompile(`^[a-z0-9_]([a-z0-9_-]{0,61}[a-z0-9_])?$`)

// Validate reports every problem in the state. Everything that passes is safe
// to write into an HAProxy config or map file without quoting.
func (s State) Validate() error {
	var errs []error
	if !validPort(s.HTTPPort) {
		errs = append(errs, fmt.Errorf("HTTP port %d is not between 1 and 65535", s.HTTPPort))
	}
	ids, domains := map[int]bool{}, map[string]bool{}
	for _, h := range s.Hosts {
		if h.ID < 1 || ids[h.ID] {
			errs = append(errs, fmt.Errorf("host id %d is invalid or used twice", h.ID))
		}
		ids[h.ID] = true
		if len(h.Domains) == 0 {
			errs = append(errs, fmt.Errorf("host %d has no domain", h.ID))
		}
		for _, d := range h.Domains {
			if !validName(strings.TrimPrefix(d, "*.")) {
				errs = append(errs, fmt.Errorf("%q is not a valid lower-case domain", d))
			}
			if domains[d] {
				errs = append(errs, fmt.Errorf("domain %q is used twice", d))
			}
			domains[d] = true
		}
		if len(h.Upstreams) == 0 {
			errs = append(errs, fmt.Errorf("host %d has no upstream", h.ID))
		}
		for _, u := range h.Upstreams {
			if !validAddress(u.Address) {
				errs = append(errs, fmt.Errorf("%q is not a valid hostname or IP address", u.Address))
			}
			if !validPort(u.Port) {
				errs = append(errs, fmt.Errorf("upstream port %d is not between 1 and 65535", u.Port))
			}
		}
	}
	return errors.Join(errs...)
}

func validPort(p int) bool { return p >= 1 && p <= 65535 }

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
