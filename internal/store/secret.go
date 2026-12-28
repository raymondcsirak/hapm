package store

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
)

// box encrypts secrets in the database with a key from a separate file. That
// protects a database that leaks alone, not a leaked data directory.
type box struct{ aead cipher.AEAD }

func openBox(path string, mayCreate bool) (*box, error) {
	key, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		if !mayCreate {
			return nil, fmt.Errorf("%s is missing, and the database has secrets that need it; restore it from a backup", path)
		}
		key = make([]byte, 32)
		rand.Read(key)
		err = os.WriteFile(path, key, 0o600)
	}
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	return &box{aead}, err
}

func (b *box) seal(plain []byte) []byte { return b.aead.Seal(nil, nil, plain, nil) }

func (b *box) open(sealed []byte) ([]byte, error) {
	plain, err := b.aead.Open(nil, nil, sealed, nil)
	if err != nil {
		return nil, errors.New("cannot decrypt a secret; secret.key does not belong to this database")
	}
	return plain, nil
}

func hasSecrets(tx *sql.Tx) (found bool, err error) {
	err = tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM dns_credentials) OR EXISTS (SELECT 1 FROM acme_accounts)
		OR EXISTS (SELECT 1 FROM certificates WHERE pem IS NOT NULL)`).Scan(&found)
	return found, err
}
