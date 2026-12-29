package api

import (
	"fmt"
	"net"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/raymondcsirak/hapm/internal/config"
)

// The functions here put changes into words for the history. They say "backend"
// for what HAProxy calls a server, like the UI.

func hostTitle(h config.ProxyHost) string { return strings.Join(h.Domains, ", ") }

func serviceTitle(t config.Service) string {
	if t.Port != 0 {
		return fmt.Sprintf("%s (port %d)", t.Name, t.Port)
	}
	return fmt.Sprintf("%s (%s)", t.Name, strings.Join(t.Domains, ", "))
}

func serverTitle(s config.Server) string {
	return net.JoinHostPort(s.Address, strconv.Itoa(s.Port))
}

// to names the servers of a backend for the end of a sentence.
func to(st *config.State, backendID int) string {
	b := st.Backend(backendID)
	if b == nil || len(b.Servers) == 0 {
		return ""
	}
	if len(b.Servers) == 1 {
		return " to " + serverTitle(b.Servers[0])
	}
	return fmt.Sprintf(" to %d backends", len(b.Servers))
}

// frontends names what leads to a backend, or the backend if nothing does.
func frontends(st *config.State, b config.Backend) string {
	for _, h := range st.Hosts {
		if h.BackendID == b.ID {
			return hostTitle(h)
		}
	}
	for _, t := range st.Services {
		if t.BackendID == b.ID {
			return serviceTitle(t)
		}
	}
	return b.Name
}

// field is a part of an object that has its own words when only it changed.
type field struct {
	changed bool
	words   string
}

func one(fields []field, otherwise string) string {
	changed := slices.DeleteFunc(fields, func(f field) bool { return !f.changed })
	if len(changed) != 1 {
		return otherwise
	}
	return changed[0].words
}

func pick(on bool, yes, no string) string {
	if on {
		return yes
	}
	return no
}

func describeHost(st *config.State, a, b config.ProxyHost) string {
	name := hostTitle(b)
	connected := "Connect " + name + to(st, b.BackendID)
	if b.BackendID == 0 {
		connected = "Disconnect " + name
	}
	certificate := "Change the certificate of " + name
	if a.CertificateID == 0 || b.CertificateID == 0 {
		certificate = pick(b.CertificateID != 0, "Turn on HTTPS for ", "Turn off HTTPS for ") + name
	}
	secured := a.CertificateID != b.CertificateID // forcing HTTPS comes and goes with it
	return one([]field{
		{a.Enabled != b.Enabled, pick(b.Enabled, "Turn on ", "Turn off ") + name},
		{!slices.Equal(a.Domains, b.Domains), "Change " + hostTitle(a) + " to " + name},
		{a.BackendID != b.BackendID && b.Redirect == nil && a.Redirect == nil, connected},
		{!reflect.DeepEqual(a.Redirect, b.Redirect), pick(b.Redirect != nil, "Redirect "+name, "Stop redirecting "+name)},
		{a.AccessListID != b.AccessListID, "Change who can reach " + name},
		{secured, certificate},
		{!secured && a.ForceHTTPS != b.ForceHTTPS, pick(b.ForceHTTPS, "Force HTTPS for ", "Allow plain HTTP for ") + name},
		{!secured && a.ForceHTTPS == b.ForceHTTPS && a.HSTS != b.HSTS, pick(b.HSTS, "Turn on HSTS for ", "Turn off HSTS for ") + name},
	}, "Update "+name)
}

func describeService(st *config.State, a, b config.Service) string {
	name := serviceTitle(b)
	connected := "Connect " + name + to(st, b.BackendID)
	if b.BackendID == 0 {
		connected = "Disconnect " + name
	}
	return one([]field{
		{a.Enabled != b.Enabled, pick(b.Enabled, "Turn on ", "Turn off ") + name},
		{a.Name != b.Name || a.Port != b.Port || !slices.Equal(a.Domains, b.Domains), "Change " + serviceTitle(a) + " to " + name},
		{a.BackendID != b.BackendID, connected},
		{a.AccessListID != b.AccessListID, "Change who can reach " + name},
		{a.ProxyProtocol != b.ProxyProtocol, pick(b.ProxyProtocol, "Turn on PROXY protocol for ", "Turn off PROXY protocol for ") + name},
	}, "Update "+name)
}

var balances = map[string]string{
	"roundrobin": "round robin",
	"leastconn":  "least connections",
	"random":     "random choice",
	"source":     "client address",
	"uri":        "URL",
}

func describeBackend(st *config.State, a, b config.Backend) string {
	name := frontends(st, b)
	return one([]field{
		{!slices.Equal(a.Servers, b.Servers), describeServers(name, a.Servers, b.Servers)},
		{a.Name != b.Name, fmt.Sprintf("Rename %s to %s", a.Name, b.Name)},
		{a.Balance != b.Balance, fmt.Sprintf("Balance %s by %s", name, balances[b.Balance])},
		{a.Sticky != b.Sticky, pick(b.Sticky, "Keep visitors on one backend for ", "Let visitors change backends for ") + name},
		{a.CheckPath != b.CheckPath, "Change the health check of " + name},
		{a.Advanced != b.Advanced, "Change the HAProxy lines of " + name},
	}, "Update "+name)
}

func describeServers(name string, a, b []config.Server) string {
	added := slices.DeleteFunc(slices.Clone(b), func(s config.Server) bool { return slices.Contains(a, s) })
	removed := slices.DeleteFunc(slices.Clone(a), func(s config.Server) bool { return slices.Contains(b, s) })
	switch {
	case len(a) == 0 && len(added) > 1:
		return "Add the backends of " + name
	case len(b) == 0 && len(removed) > 1:
		return "Remove the backends of " + name
	case len(added) == 1 && len(removed) == 0:
		return fmt.Sprintf("Add %s to %s", serverTitle(added[0]), name)
	case len(added) == 0 && len(removed) == 1:
		return fmt.Sprintf("Remove %s from %s", serverTitle(removed[0]), name)
	case len(added) != 1 || len(removed) != 1:
		return "Update the backends of " + name
	}
	from, to := removed[0], added[0]
	return one([]field{
		{from.Address != to.Address || from.Port != to.Port, fmt.Sprintf("Change %s to %s", serverTitle(from), serverTitle(to))},
		{from.State != to.State, map[string]string{config.Drain: "Drain ", config.Maintenance: "Pause "}[to.State] + serverTitle(to) + pick(to.State == config.Active, " is active again", "")},
		{from.Weight != to.Weight, fmt.Sprintf("Set the weight of %s to %d", serverTitle(to), to.Weight)},
		{from.TLS != to.TLS || from.TLSSkipVerify != to.TLSSkipVerify, pick(to.TLS, "Use HTTPS to reach ", "Use HTTP to reach ") + serverTitle(to)},
	}, "Update "+serverTitle(to))
}
