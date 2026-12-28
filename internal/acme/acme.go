// Package acme gets certificates from Let's Encrypt or another ACME authority
// and renews them.
package acme

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	legoacme "github.com/go-acme/lego/v5/acme"
	"github.com/go-acme/lego/v5/certcrypto"
	"github.com/go-acme/lego/v5/certificate"
	"github.com/go-acme/lego/v5/challenge/dns01"
	"github.com/go-acme/lego/v5/lego"
	legolog "github.com/go-acme/lego/v5/log"
	"github.com/go-acme/lego/v5/providers/dns"
	"github.com/go-acme/lego/v5/registration"

	"github.com/raymondcsirak/hapm/internal/config"
	"github.com/raymondcsirak/hapm/internal/store"
)

// Username appears in the history for changes that no person made.
const Username = "HAPM"

// Manager gets and renews certificates, one at a time.
type Manager struct {
	Store     *store.Store
	Apply     func(ctx context.Context, next config.State, commit func() error) error
	Directory string // of the certificate authority
	Agent     string // User-Agent
	// DNSServers are asked whether a DNS record is visible. Without them, the
	// system's resolver finds the authoritative servers, which fails on a network
	// that blocks DNS or has its own version of the domain.
	DNSServers []string

	wake    chan struct{}
	mu      sync.Mutex
	answers map[string]string // HTTP-01 token -> answer
}

// New returns a Manager. Run does the work.
func New(s *store.Store, apply func(context.Context, config.State, func() error) error, directory string) *Manager {
	legolog.SetDefault(slog.New(slog.DiscardHandler)) // it may log the token of a DNS account
	return &Manager{Store: s, Apply: apply, Directory: directory, Agent: "hapm",
		wake: make(chan struct{}, 1), answers: map[string]string{}}
}

// Wake makes Run look for work now.
func (m *Manager) Wake() {
	select {
	case m.wake <- struct{}{}:
	default: // it is already going to look
	}
}

// Run gets every certificate that is due, until ctx ends.
func (m *Manager) Run(ctx context.Context) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		if err := m.work(ctx); err != nil && ctx.Err() == nil {
			log.Printf("certificates: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-m.wake:
		}
	}
}

func (m *Manager) work(ctx context.Context) error {
	for ctx.Err() == nil {
		state, err := m.Store.State(ctx)
		if err != nil {
			return err
		}
		c := next(state, time.Now())
		if c == nil {
			return nil
		}
		name := strings.Join(c.Domains, ", ")
		log.Printf("requesting a certificate for %s", name)
		if err := m.get(ctx, *c); err != nil {
			if ctx.Err() != nil {
				return nil // stopping is not a failure of the certificate
			}
			log.Printf("no certificate for %s: %v", name, err)
			if err := m.Store.SetCertificateError(ctx, c.ID, err.Error(), c.Attempts+1, time.Now().Add(delay(c.Attempts))); err != nil {
				return err
			}
		}
	}
	return nil
}

// next returns a certificate that is due, or nil. A certificate that no host
// uses is not renewed: its domain may point elsewhere by now.
func next(state config.State, now time.Time) *config.Certificate {
	for i := range state.Certificates {
		c := &state.Certificates[i]
		if c.Source != config.SourceACME || now.Before(c.NextAttempt) {
			continue
		}
		used := slices.ContainsFunc(state.Hosts, func(h config.ProxyHost) bool { return h.Enabled && h.CertificateID == c.ID })
		if c.PEM == "" || used && now.After(c.RenewAt()) {
			return c
		}
	}
	return nil
}

// delay stays below Let's Encrypt's limit of 5 failures per hour.
func delay(failures int) time.Duration {
	steps := []time.Duration{15 * time.Minute, time.Hour, 6 * time.Hour}
	return steps[min(failures, len(steps)-1)]
}

func (m *Manager) get(ctx context.Context, c config.Certificate) (err error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	key, err := m.Store.ACMEKey(ctx, m.Directory, func() ([]byte, error) {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return nil, err
		}
		return x509.MarshalPKCS8PrivateKey(key)
	})
	if err != nil {
		return err
	}
	signer, err := x509.ParsePKCS8PrivateKey(key)
	if err != nil {
		return err
	}
	user := &account{key: signer.(crypto.Signer)}
	cfg := lego.NewConfig(user)
	cfg.CADirURL, cfg.UserAgent = m.Directory, m.Agent
	client, err := lego.NewClient(cfg)
	if err != nil {
		return err
	}
	if c.Challenge == config.DNS01 {
		account, lookupErr := m.dnsCredential(ctx, c.DNSCredentialID)
		if lookupErr != nil {
			return lookupErr
		}
		// Some providers put a token in the URL, and errors name the URL.
		defer func() { err = hide(err, account.Config) }()
		cleanup, err := m.useDNS(client, account)
		defer cleanup()
		if err != nil {
			return err
		}
	} else if err := client.Challenge.SetHTTP01Provider(m); err != nil {
		return err
	}
	// With a known key, this returns the existing account.
	if user.registration, err = client.Registration.Register(ctx, registration.RegisterOptions{TermsOfServiceAgreed: true}); err != nil {
		return err
	}
	res, err := client.Certificate.Obtain(ctx, certificate.ObtainRequest{Domains: c.Domains, KeyType: certcrypto.EC256, Bundle: true})
	if err != nil {
		return err
	}
	return m.Store.Change(ctx, Username, func(st *config.State) (string, error) {
		i := slices.IndexFunc(st.Certificates, func(o config.Certificate) bool { return o.ID == c.ID })
		if i < 0 {
			return "", errors.New("the certificate was deleted in the meantime")
		}
		domains := st.Certificates[i].Domains
		err := st.Certificates[i].SetPEM(string(res.Certificate), string(res.PrivateKey))
		st.Certificates[i].Domains = domains // keep the order that the user chose
		return "Install certificate for " + strings.Join(domains, ", "), err
	}, m.Apply)
}

func (m *Manager) dnsCredential(ctx context.Context, id int) (store.DNSCredential, error) {
	list, err := m.Store.DNSCredentials(ctx)
	if err != nil {
		return store.DNSCredential{}, err
	}
	i := slices.IndexFunc(list, func(c store.DNSCredential) bool { return c.ID == id })
	if i < 0 {
		return store.DNSCredential{}, errors.New("the DNS account does not exist any more")
	}
	return list[i], CheckConfig(list[i].Provider, list[i].Config)
}

// hide removes the settings of a DNS account from an error.
func hide(err error, config map[string]string) error {
	if err == nil {
		return nil
	}
	text := err.Error()
	for _, value := range config {
		if len(value) >= 6 {
			text = strings.ReplaceAll(text, value, "***")
			text = strings.ReplaceAll(text, url.QueryEscape(value), "***")
		}
	}
	return errors.New(text)
}

// useDNS sets the DNS provider. lego takes its settings from the environment,
// so they stay there until cleanup. Only one certificate is requested at a time.
func (m *Manager) useDNS(client *lego.Client, account store.DNSCredential) (cleanup func(), err error) {
	cleanup = func() {
		for name := range account.Config {
			os.Unsetenv(name)
		}
	}
	for name, value := range account.Config {
		if err := os.Setenv(name, value); err != nil {
			return cleanup, err
		}
	}
	provider, err := dns.NewDNSChallengeProviderByName(account.Provider)
	if err != nil {
		return cleanup, err
	}
	if len(m.DNSServers) == 0 {
		return cleanup, client.Challenge.SetDNS01Provider(provider)
	}
	options := dns01.NewOptions()
	for _, s := range m.DNSServers {
		if _, _, err := net.SplitHostPort(s); err != nil {
			s = net.JoinHostPort(strings.Trim(s, "[]"), "53")
		}
		options.RecursiveNameservers = append(options.RecursiveNameservers, s)
	}
	dns01.SetDefaultClient(dns01.NewClient(options))
	return cleanup, client.Challenge.SetDNS01Provider(provider, dns01.DisableAuthoritativeNssPropagationRequirement())
}

type account struct {
	key          crypto.Signer
	registration *legoacme.ExtendedAccount
}

func (a *account) GetEmail() string                           { return "" }
func (a *account) GetRegistration() *legoacme.ExtendedAccount { return a.registration }
func (a *account) GetPrivateKey() crypto.Signer               { return a.key }

// --- HTTP-01 ----------------------------------------------------------------

const challengePath = "/.well-known/acme-challenge/"

// Present and CleanUp make Manager a challenge provider for lego.
func (m *Manager) Present(_ context.Context, _, token, answer string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.answers[token] = answer
	return nil
}

func (m *Manager) CleanUp(_ context.Context, _, token, _ string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.answers, token)
	return nil
}

// ServeHTTP answers the challenges that HAProxy passes on.
func (m *Manager) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	answer, ok := m.answers[strings.TrimPrefix(r.URL.Path, challengePath)]
	m.mu.Unlock()
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/plain")
	fmt.Fprint(w, answer)
}
