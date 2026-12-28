package store

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/crypto/scrypt"

	"github.com/raymondcsirak/hapm/internal/config"
)

// A backup is this header, a salt, and the secret key and the database,
// encrypted with a key from the backup's password.
const (
	backupHeader = "HAPM backup 1\n"
	saltSize     = 16
	keySize      = 32
)

const (
	databaseFile = "hapm.db"
	keyFile      = "secret.key"
)

func backupCipher(password string, salt []byte) (cipher.AEAD, error) {
	key, err := scrypt.Key([]byte(password), salt, 1<<16, 8, 1, keySize)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

// Backup returns an encrypted copy of everything but the sessions.
func (s *Store) Backup(ctx context.Context, password string) ([]byte, error) {
	tmp, err := os.MkdirTemp(s.dir, "backup-") // readable only for this user
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	path := filepath.Join(tmp, databaseFile)
	s.mu.Lock()
	_, err = s.db.ExecContext(ctx, "VACUUM INTO ?", path)
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	_, err = db.ExecContext(ctx, "DELETE FROM sessions; VACUUM")
	if err := errors.Join(err, db.Close()); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	key, err := os.ReadFile(filepath.Join(s.dir, keyFile))
	if err != nil {
		return nil, err
	}
	salt := make([]byte, saltSize)
	rand.Read(salt)
	aead, err := backupCipher(password, salt)
	if err != nil {
		return nil, err
	}
	out := append([]byte(backupHeader), salt...)
	return aead.Seal(out, nil, append(key, data...), []byte(backupHeader)), nil
}

// PrepareRestore checks a backup and puts it next to the database. The next
// FinishRestore replaces the database with it. Check refuses a state that
// HAProxy would not run.
func (s *Store) PrepareRestore(ctx context.Context, backup []byte, password string,
	check func(context.Context, config.State) error, username, address string) error {
	invalid := func(format string, args ...any) error { return &InvalidError{fmt.Errorf(format, args...)} }
	if len(backup) < len(backupHeader)+saltSize || string(backup[:len(backupHeader)]) != backupHeader {
		return invalid("this file is not a HAPM backup")
	}
	backup = backup[len(backupHeader):]
	aead, err := backupCipher(password, backup[:saltSize])
	if err != nil {
		return err
	}
	plain, err := aead.Open(nil, nil, backup[saltSize:], []byte(backupHeader))
	if err != nil || len(plain) < keySize {
		return invalid("the backup password is wrong, or the file is damaged")
	}

	tmp, err := os.MkdirTemp(s.dir, "restore-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp) // no effect once it is renamed
	err = errors.Join(writeSynced(filepath.Join(tmp, keyFile), plain[:keySize]), writeSynced(filepath.Join(tmp, databaseFile), plain[keySize:]))
	if err != nil {
		return err
	}
	restored, err := Open(ctx, filepath.Join(tmp, databaseFile), s.base)
	if err != nil {
		return invalid("cannot use this backup: %w", err)
	}
	defer restored.Close()
	if ok, err := restored.HasUsers(ctx); err != nil {
		return err
	} else if !ok {
		return invalid("this backup has no users")
	}
	state, err := restored.State(ctx)
	if err != nil {
		return invalid("cannot use this backup: %w", err)
	}
	if err := check(ctx, state); err != nil {
		return invalid("HAProxy cannot run this backup here: %w", err)
	}
	if err := restored.Log(ctx, username, address, "Restore a backup"); err != nil {
		return err
	}
	if err := restored.Close(); err != nil {
		return err
	}
	ready := filepath.Join(s.dir, "restore")
	if err := os.RemoveAll(ready); err != nil {
		return err
	}
	return os.Rename(tmp, ready)
}

// FinishRestore moves a prepared backup into place. It must run while nothing
// uses the database. It can be interrupted and run again.
func FinishRestore(dir string) (done bool, err error) {
	ready := filepath.Join(dir, "restore")
	if _, err := os.Stat(ready); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	// Keep the old files once. After "old" exists, some may already be replaced.
	if _, err := os.Stat(filepath.Join(ready, "old")); errors.Is(err, fs.ErrNotExist) {
		for _, name := range []string{databaseFile, keyFile} {
			data, err := os.ReadFile(filepath.Join(dir, name))
			if errors.Is(err, fs.ErrNotExist) {
				continue
			} else if err != nil {
				return false, err
			}
			if err := writeSynced(filepath.Join(dir, name+".before-restore"), data); err != nil {
				return false, err
			}
		}
		if err := writeSynced(filepath.Join(ready, "old"), nil); err != nil {
			return false, err
		}
	}
	// SQLite would apply a journal of the old database to the new one.
	if err := os.RemoveAll(filepath.Join(dir, databaseFile+"-journal")); err != nil {
		return false, err
	}
	for _, name := range []string{databaseFile, keyFile} {
		err := os.Rename(filepath.Join(ready, name), filepath.Join(dir, name))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return false, err
		}
	}
	return true, os.RemoveAll(ready)
}

func writeSynced(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	return errors.Join(err, f.Sync(), f.Close())
}
