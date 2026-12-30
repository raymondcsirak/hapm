// Package acme gets certificates from Let's Encrypt or another ACME authority
// and renews them.
package acme

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	legoacme "github.com/go-acme/lego/v5/acme"
	"github.com/go-acme/lego/v5/certcrypto"
	"github.com/go-acme/lego/v5/certificate"
	"github.com/go-acme/lego/v5/challenge/dns01"
	"github.com/go-acme/lego/v5/challenge/tlsalpn01"
	"github.com/go-acme/lego/v5/lego"
	legolog "github.com/go-acme/lego/v5/log"
	"github.com/go-acme/lego/v5/providers/dns/cloudflare"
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
	// Cloudflare is the address of its API. Only tests set it.
	Cloudflare string

	wake         chan struct{}
	mu           sync.Mutex
	answers      map[string]string           // HTTP-01 token -> answer
	certificates map[string]*tls.Certificate // TLS-ALPN-01 domain -> answer
}

// New returns a Manager. Run does the work.
func New(s *store.Store, apply func(context.Context, config.State, func() error) error, directory string) *Manager {
	legolog.SetDefault(slog.New(slog.DiscardHandler)) // it may log the token of a DNS account
	return &Manager{Store: s, Apply: apply, Directory: directory, Agent: "hapm",
		wake: make(chan struct{}, 1), answers: map[string]string{}, certificates: map[string]*tls.Certificate{}}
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
	switch c.Challenge {
	case config.HTTP01:
		err = client.Challenge.SetHTTP01Provider(m)
	case config.TLSALPN01:
		err = client.Challenge.SetTLSALPN01Provider(tlsProvider{m})
	case config.DNS01:
		token, lookupErr := m.dnsToken(ctx, c.DNSCredentialID)
		if lookupErr != nil {
			return lookupErr
		}
		// The error is stored and shown, and may quote Cloudflare's answer.
		defer func() { err = hide(err, token) }()
		err = m.useDNS(client, token)
	default:
		err = fmt.Errorf("%q is not a way to prove a domain", c.Challenge)
	}
	if err != nil {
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

func (m *Manager) dnsToken(ctx context.Context, id int) (string, error) {
	list, err := m.Store.DNSCredentials(ctx)
	if err != nil {
		return "", err
	}
	i := slices.IndexFunc(list, func(c store.DNSCredential) bool { return c.ID == id })
	if i < 0 {
		return "", errors.New("the Cloudflare account does not exist any more")
	}
	if list[i].Token == "" { // saved when HAPM still had other DNS providers
		return "", fmt.Errorf("the account %q has no Cloudflare API token; edit it to add one", list[i].Name)
	}
	return list[i].Token, nil
}

// hide removes a secret from an error.
func hide(err error, secret string) error {
	if err == nil {
		return nil
	}
	return errors.New(strings.ReplaceAll(err.Error(), secret, "***"))
}

func (m *Manager) useDNS(client *lego.Client, token string) error {
	cfg := cloudflare.NewDefaultConfig()
	cfg.AuthToken, cfg.BaseURL = token, m.Cloudflare
	provider, err := cloudflare.NewDNSProviderConfig(cfg)
	if err != nil {
		return err
	}
	if len(m.DNSServers) == 0 {
		return client.Challenge.SetDNS01Provider(provider)
	}
	options := dns01.NewOptions()
	for _, s := range m.DNSServers {
		if _, _, err := net.SplitHostPort(s); err != nil {
			s = net.JoinHostPort(strings.Trim(s, "[]"), "53")
		}
		options.RecursiveNameservers = append(options.RecursiveNameservers, s)
	}
	dns01.SetDefaultClient(dns01.NewClient(options))
	return client.Challenge.SetDNS01Provider(provider, dns01.DisableAuthoritativeNssPropagationRequirement())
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

// --- TLS-ALPN-01 ------------------------------------------------------------

// tlsProvider keeps the certificates that prove a domain on the HTTPS port. They
// are self-signed, and only the certificate authority ever asks for them.
type tlsProvider struct{ m *Manager }

func (p tlsProvider) Present(_ context.Context, domain, _, answer string) error {
	c, err := tlsalpn01.ChallengeCert(domain, answer)
	if err != nil {
		return err
	}
	p.m.mu.Lock()
	defer p.m.mu.Unlock()
	p.m.certificates[domain] = c
	return nil
}

func (p tlsProvider) CleanUp(_ context.Context, domain, _, _ string) error {
	p.m.mu.Lock()
	defer p.m.mu.Unlock()
	delete(p.m.certificates, domain)
	return nil
}

// ServeTLS answers the TLS challenges that HAProxy passes on, until l is closed.
// The handshake is the whole answer.
func (m *Manager) ServeTLS(l net.Listener) {
	cfg := &tls.Config{NextProtos: []string{tlsalpn01.ACMETLS1Protocol}, GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
		m.mu.Lock()
		defer m.mu.Unlock()
		if c := m.certificates[strings.ToLower(hello.ServerName)]; c != nil {
			return c, nil
		}
		return nil, errors.New("no challenge for this domain")
	}}
	for {
		conn, err := l.Accept()
		if errors.Is(err, net.ErrClosed) {
			return
		} else if err != nil {
			time.Sleep(100 * time.Millisecond) // such as too many open files
			continue
		}
		go func() {
			defer conn.Close()
			conn.SetDeadline(time.Now().Add(10 * time.Second))
			tls.Server(conn, cfg).Handshake()
		}()
	}
}
