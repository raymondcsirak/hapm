package config

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Where a certificate comes from, and how its owner proves to own the domains.
const (
	SourceACME   = "acme"
	SourceCustom = "custom"
	HTTP01       = "http-01"
	TLSALPN01    = "tls-alpn-01"
	DNS01        = "dns-01"
)

// Certificate serves HTTPS for the hosts that link to it. An automatic one has
// no PEM until it is issued. Until then its hosts are plain HTTP.
type Certificate struct {
	ID              int       `json:"id"`
	Source          string    `json:"source"`
	Domains         []string  `json:"domains"`
	Challenge       string    `json:"challenge"`         // SourceACME only
	DNSCredentialID int       `json:"dns_credential_id"` // DNS01 only
	ExpiresAt       time.Time `json:"expires_at"`        // zero before it is issued
	Error           string    `json:"error"`             // of the last attempt
	PEM             string    `json:"-"`                 // chain and private key

	Attempts    int       `json:"-"` // failed in a row
	NextAttempt time.Time `json:"-"`
}

// Covers reports whether browsers accept the certificate for this domain. A
// wildcard domain needs the same wildcard.
func (c Certificate) Covers(domain string) bool {
	_, parent, _ := strings.Cut(domain, ".")
	return slices.Contains(c.Domains, domain) || slices.Contains(c.Domains, "*."+parent)
}

// SetPEM checks the certificate chain and its key and stores them. The chain
// has to start with the server's own certificate.
func (c *Certificate) SetPEM(chain, key string) error {
	pair, err := tls.X509KeyPair([]byte(chain), []byte(key))
	if err != nil {
		return fmt.Errorf("the certificate and key are not usable: %w", err)
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return err
	}
	var domains []string
	for _, d := range leaf.DNSNames {
		if d = strings.ToLower(d); validDomain(d) {
			domains = append(domains, d)
		}
	}
	if len(domains) == 0 {
		return errors.New("the certificate names no domain")
	}
	// Encoding it again drops everything else that the files may contain.
	var b strings.Builder
	for _, der := range pair.Certificate {
		pem.Encode(&b, &pem.Block{Type: "CERTIFICATE", Bytes: der})
	}
	der, err := x509.MarshalPKCS8PrivateKey(pair.PrivateKey)
	if err != nil {
		return err
	}
	pem.Encode(&b, &pem.Block{Type: "PRIVATE KEY", Bytes: der})
	c.PEM, c.Domains, c.ExpiresAt = b.String(), domains, leaf.NotAfter.UTC()
	c.Error, c.Attempts, c.NextAttempt = "", 0, time.Time{}
	return nil
}

// RenewAt is when a third of the lifetime is left, which works for lifetimes
// from days to months. It is zero if there is nothing to renew yet.
func (c Certificate) RenewAt() time.Time {
	block, _ := pem.Decode([]byte(c.PEM))
	if block == nil {
		return time.Time{}
	}
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return time.Time{}
	}
	return leaf.NotAfter.Add(-leaf.NotAfter.Sub(leaf.NotBefore) / 3)
}
