package config

import (
	"fmt"
	"net/netip"
	"regexp"
	"strings"
)

// AccessList decides who can use a host or a TCP service.
//
// The first rule that has the visitor's address decides. If none has it, the
// visitor is refused if there is an "allow" rule. Whoever gets past the rules
// then needs a password, if there are users.
type AccessList struct {
	ID    int          `json:"id"`
	Name  string       `json:"name"`
	Rules []AccessRule `json:"rules"`
	Users []AccessUser `json:"users"`
	// SkipPassword lets allowed addresses in without a password, and everyone
	// else in with one.
	SkipPassword bool `json:"skip_password"`
}

// AccessRule is for one address or network.
type AccessRule struct {
	Action string `json:"action"` // Allow or Deny
	Source string `json:"source"` // "192.168.1.5" or "192.168.0.0/16"
}

const (
	Allow = "allow"
	Deny  = "deny"
)

// AccessUser can log in with HTTP basic authentication.
type AccessUser struct {
	Name         string `json:"name"`
	PasswordHash string `json:"-"` // bcrypt
}

// OnlyRules reports whether visitors that no rule mentions are refused.
func (l AccessList) OnlyRules() bool {
	for _, r := range l.Rules {
		if r.Action == Allow {
			return !l.SkipPassword
		}
	}
	return false
}

var (
	accessUser = regexp.MustCompile(`^[A-Za-z0-9._@+-]{1,64}$`)
	bcryptHash = regexp.MustCompile(`^\$2[aby]\$[0-9]{2}\$[A-Za-z0-9./]{53}$`)
)

func (l AccessList) validate(bad func(format string, args ...any)) {
	if !validLabel(l.Name) {
		bad("access list name %q must have 1 to 100 printable characters", l.Name)
	}
	if len(l.Rules) == 0 && len(l.Users) == 0 {
		bad("access list %q needs a rule or a user", l.Name)
	}
	if l.SkipPassword && len(l.Users) == 0 {
		bad("access list %q has no users, so there is no password to skip", l.Name)
	}
	for _, r := range l.Rules {
		if r.Action != Allow && r.Action != Deny {
			bad("%q is not %s or %s", r.Action, Allow, Deny)
		}
		if _, err := netip.ParsePrefix(r.Source); err != nil {
			if ip, err := netip.ParseAddr(r.Source); err != nil || ip.Zone() != "" {
				bad("%q is not an address or a network such as 192.168.0.0/16", r.Source)
			}
		}
	}
	names := map[string]bool{}
	for _, u := range l.Users {
		if !accessUser.MatchString(u.Name) {
			bad("user name %q must have 1 to 64 letters, digits or . _ @ + -", u.Name)
		}
		if names[u.Name] {
			bad("user name %q is used twice", u.Name)
		}
		names[u.Name] = true
		if !bcryptHash.MatchString(u.PasswordHash) {
			bad("user %q needs a password", u.Name)
		}
	}
}

// AccessName is what HAProxy calls an access list.
func AccessName(id int) string { return fmt.Sprintf("access_%d", id) }

// Redirect sends the visitors of a host to another address.
type Redirect struct {
	URL      string `json:"url"`
	Code     int    `json:"code"`      // one of RedirectCodes
	KeepPath bool   `json:"keep_path"` // add the path and query of the request
}

// RedirectCodes lists the allowed status codes. The first is the default.
var RedirectCodes = []int{302, 301, 307, 308}

// redirectURL has what a URL can contain, without the quote that ends a string
// in HAProxy's config.
var redirectURL = regexp.MustCompile(`^https?://([A-Za-z0-9._-]+|\[[0-9A-Fa-f:.]+\])(:[0-9]{1,5})?([/?#][A-Za-z0-9._~:/?#\[\]@!$&()*+,;=%-]*)?$`)

// rule returns the redirect for "http-request redirect".
func (r Redirect) rule() string {
	kind, url := "location", r.URL
	if r.KeepPath {
		kind, url = "prefix", strings.TrimRight(url, "/")
	}
	// A percent sign starts a variable.
	return fmt.Sprintf("%s '%s' code %d", kind, strings.ReplaceAll(url, "%", "%%"), r.Code)
}
