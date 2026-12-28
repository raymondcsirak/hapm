package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/raymondcsirak/hapm/internal/config"
)

func (s *Store) loadCertificates(tx *sql.Tx) ([]config.Certificate, error) {
	list := []config.Certificate{}
	err := each(tx, `SELECT id, source, domains, challenge, coalesce(dns_credential_id, 0), pem, expires_at, error, attempts, next_attempt
		FROM certificates ORDER BY id`, func(rows *sql.Rows) error {
		var c config.Certificate
		var domains string
		var pem []byte
		var expires, next int64
		if err := rows.Scan(&c.ID, &c.Source, &domains, &c.Challenge, &c.DNSCredentialID, &pem, &expires, &c.Error, &c.Attempts, &next); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(domains), &c.Domains); err != nil {
			return err
		}
		if pem != nil {
			plain, err := s.box.open(pem)
			if err != nil {
				return err
			}
			c.PEM, c.ExpiresAt = string(plain), time.Unix(expires, 0).UTC()
		}
		c.NextAttempt = time.Unix(next, 0)
		list = append(list, c)
		return nil
	})
	return list, err
}

func (s *Store) saveCertificate(tx *sql.Tx, c config.Certificate) error {
	domains, err := json.Marshal(c.Domains)
	if err != nil {
		return err
	}
	var pem []byte
	if c.PEM != "" {
		pem = s.box.seal([]byte(c.PEM))
	}
	_, err = tx.Exec(`INSERT INTO certificates (id, source, domains, challenge, dns_credential_id, pem, expires_at, error, attempts, next_attempt)
		VALUES (?, ?, ?, ?, nullif(?, 0), ?, ?, ?, ?, ?)`,
		c.ID, c.Source, string(domains), c.Challenge, c.DNSCredentialID, pem, unix(c.ExpiresAt), c.Error, c.Attempts, unix(c.NextAttempt))
	return err
}

func unix(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

// SetCertificateError records a failed attempt. It does not touch HAProxy.
func (s *Store) SetCertificateError(ctx context.Context, id int, message string, attempts int, next time.Time) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec("UPDATE certificates SET error = ?, attempts = ?, next_attempt = ? WHERE id = ?", message, attempts, unix(next), id)
		return err
	})
}

// ACMEKey returns the account key for a certificate authority. If there is none
// yet, it saves the one from create.
func (s *Store) ACMEKey(ctx context.Context, directory string, create func() ([]byte, error)) (key []byte, err error) {
	err = s.write(ctx, func(tx *sql.Tx) error {
		var sealed []byte
		err := tx.QueryRow("SELECT key FROM acme_accounts WHERE directory = ?", directory).Scan(&sealed)
		if err == nil {
			key, err = s.box.open(sealed)
			return err
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if key, err = create(); err != nil {
			return err
		}
		_, err = tx.Exec("INSERT INTO acme_accounts (directory, key) VALUES (?, ?)", directory, s.box.seal(key))
		return err
	})
	return key, err
}

// DNSCredential is an account at a DNS provider.
type DNSCredential struct {
	ID       int               `json:"id"`
	Name     string            `json:"name"`
	Provider string            `json:"provider"`
	Config   map[string]string `json:"-"`
	Fields   []string          `json:"fields"` // the names of the values in Config
}

// DNSCredentials returns all of them, by ID.
func (s *Store) DNSCredentials(ctx context.Context) ([]DNSCredential, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id, name, provider, config FROM dns_credentials ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []DNSCredential{}
	for rows.Next() {
		var c DNSCredential
		var sealed []byte
		if err := rows.Scan(&c.ID, &c.Name, &c.Provider, &sealed); err != nil {
			return nil, err
		}
		plain, err := s.box.open(sealed)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(plain, &c.Config); err != nil {
			return nil, err
		}
		c.Fields = []string{}
		for name := range c.Config {
			c.Fields = append(c.Fields, name)
		}
		slices.Sort(c.Fields)
		list = append(list, c)
	}
	return list, rows.Err()
}

// SaveDNSCredential creates a credential if its ID is 0, and otherwise replaces
// it. It returns the ID.
func (s *Store) SaveDNSCredential(ctx context.Context, c DNSCredential) (int, error) {
	plain, err := json.Marshal(c.Config)
	if err != nil {
		return 0, err
	}
	sealed := s.box.seal(plain)
	err = s.write(ctx, func(tx *sql.Tx) error {
		if c.ID == 0 {
			res, err := tx.Exec("INSERT INTO dns_credentials (name, provider, config) VALUES (?, ?, ?)", c.Name, c.Provider, sealed)
			if err != nil {
				return err
			}
			id, err := res.LastInsertId()
			c.ID = int(id)
			return err
		}
		res, err := tx.Exec("UPDATE dns_credentials SET name = ?, provider = ?, config = ? WHERE id = ?", c.Name, c.Provider, sealed, c.ID)
		return found(res, err)
	})
	return c.ID, invalidIf(err, "UNIQUE constraint", "another DNS account has this name")
}

// DeleteDNSCredential fails if a certificate still needs it. It returns the name.
func (s *Store) DeleteDNSCredential(ctx context.Context, id int) (name string, err error) {
	err = s.write(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRow("DELETE FROM dns_credentials WHERE id = ? RETURNING name", id).Scan(&name)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	})
	return name, invalidIf(err, "FOREIGN KEY constraint", "a certificate still uses this DNS account")
}

// found returns ErrNotFound if the statement changed nothing.
func found(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrNotFound
	}
	return nil
}

func invalidIf(err error, contains, message string) error {
	if err != nil && strings.Contains(err.Error(), contains) {
		return &InvalidError{errors.New(message)}
	}
	return err
}
