package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"errors"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// SessionLifetime is how long a login lasts.
const SessionLifetime = 30 * 24 * time.Hour

var (
	// ErrBadLogin does not say whether the user name or the password is wrong.
	ErrBadLogin = errors.New("wrong user name or password")
	// ErrSetupDone means that a user already exists.
	ErrSetupDone = errors.New("setup is already complete")
)

// HasUsers reports whether first-run setup is complete.
func (s *Store) HasUsers(ctx context.Context) (bool, error) {
	var found bool
	err := s.db.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM users)").Scan(&found)
	return found, err
}

// CreateFirstUser fails with ErrSetupDone if any user exists.
func (s *Store) CreateFirstUser(ctx context.Context, username, password string) error {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		res, err := tx.Exec("INSERT INTO users (username, password_hash) SELECT ?, ? WHERE NOT EXISTS (SELECT 1 FROM users)", username, string(hash))
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n == 0 {
			return ErrSetupDone
		}
		return nil
	})
}

// Compared when the user does not exist, so both cases take the same time.
var dummyHash = sync.OnceValue(func() []byte {
	hash, err := bcrypt.GenerateFromPassword([]byte("dummy"), bcrypt.DefaultCost)
	if err != nil {
		panic(err)
	}
	return hash
})

// Login checks the password and returns a new session token.
func (s *Store) Login(ctx context.Context, username, password string) (string, error) {
	var id int
	var hash string
	err := s.db.QueryRowContext(ctx, "SELECT id, password_hash FROM users WHERE username = ?", username).Scan(&id, &hash)
	if errors.Is(err, sql.ErrNoRows) {
		bcrypt.CompareHashAndPassword(dummyHash(), []byte(password))
		return "", ErrBadLogin
	} else if err != nil {
		return "", err
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) != nil {
		return "", ErrBadLogin
	}
	token, now := rand.Text(), time.Now()
	err = s.write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec("DELETE FROM sessions WHERE expires_at <= ?", now.Unix()); err != nil {
			return err
		}
		// The password may have changed since it was checked above.
		res, err := tx.Exec(`INSERT INTO sessions (token_hash, user_id, expires_at)
			SELECT ?, id, ? FROM users WHERE id = ? AND password_hash = ?`,
			hashToken(token), now.Add(SessionLifetime).Unix(), id, hash)
		return oneRow(res, err)
	})
	if err != nil {
		return "", err
	}
	return token, nil
}

// ChangePassword also ends all other sessions of the user.
func (s *Store) ChangePassword(ctx context.Context, username, current, next, token string) error {
	var id int
	var hash string
	if err := s.db.QueryRowContext(ctx, "SELECT id, password_hash FROM users WHERE username = ?", username).Scan(&id, &hash); err != nil {
		return err
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(current)) != nil {
		return ErrBadLogin
	}
	return s.setPassword(ctx, id, hash, next, hashToken(token))
}

// CheckPassword returns ErrBadLogin if it is not the user's password.
func (s *Store) CheckPassword(ctx context.Context, username, password string) error {
	var hash string
	if err := s.db.QueryRowContext(ctx, "SELECT password_hash FROM users WHERE username = ?", username).Scan(&hash); err != nil {
		return err
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) != nil {
		return ErrBadLogin
	}
	return nil
}

// User is someone who can log in. All users can do everything.
type User struct {
	ID       int    `json:"id"`
	Username string `json:"username"`
}

// Users returns all of them, by ID.
func (s *Store) Users(ctx context.Context) ([]User, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id, username FROM users ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []User{}
	for rows.Next() {
		var u User
		if err := rows.Scan(&u.ID, &u.Username); err != nil {
			return nil, err
		}
		list = append(list, u)
	}
	return list, rows.Err()
}

// AddUser returns the ID of the new user.
func (s *Store) AddUser(ctx context.Context, username, password string) (int, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return 0, err
	}
	var id int64
	err = s.write(ctx, func(tx *sql.Tx) error {
		res, err := tx.Exec("INSERT INTO users (username, password_hash) VALUES (?, ?)", username, string(hash))
		if err != nil {
			return err
		}
		id, err = res.LastInsertId()
		return err
	})
	return int(id), invalidIf(err, "UNIQUE constraint", "this user name is taken")
}

// DeleteUser also ends the sessions of the user. Nobody can delete themselves,
// so one user always remains. It returns the name of the deleted user.
func (s *Store) DeleteUser(ctx context.Context, id int, by string) (username string, err error) {
	err = s.write(ctx, func(tx *sql.Tx) error {
		// Two users could delete each other at the same time.
		var exists bool
		if err := tx.QueryRow("SELECT EXISTS (SELECT 1 FROM users WHERE username = ?)", by).Scan(&exists); err != nil {
			return err
		} else if !exists {
			return ErrNotFound
		}
		err := tx.QueryRow("SELECT username FROM users WHERE id = ?", id).Scan(&username)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		if username == by {
			return &InvalidError{errors.New("you cannot delete yourself")}
		}
		_, err = tx.Exec("DELETE FROM users WHERE id = ?", id)
		return err
	})
	return username, err
}

// ResetPassword gives a user a random password and ends all their sessions. It
// is for people who can run commands in the container. Without a name, it takes
// the first user.
func (s *Store) ResetPassword(ctx context.Context, name string) (username, password string, err error) {
	var id int
	var hash string
	err = s.db.QueryRowContext(ctx, "SELECT id, username, password_hash FROM users WHERE ? IN ('', username) ORDER BY id LIMIT 1", name).
		Scan(&id, &username, &hash)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", ErrNotFound
	} else if err != nil {
		return "", "", err
	}
	password = rand.Text()
	return username, password, s.setPassword(ctx, id, hash, password, []byte{})
}

// setPassword fails with ErrBadLogin if the password is no longer the old one.
func (s *Store) setPassword(ctx context.Context, id int, oldHash, password string, keepSession []byte) error {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		res, err := tx.Exec("UPDATE users SET password_hash = ? WHERE id = ? AND password_hash = ?", string(hash), id, oldHash)
		if err := oneRow(res, err); err != nil {
			return err
		}
		_, err = tx.Exec("DELETE FROM sessions WHERE user_id = ? AND token_hash != ?", id, keepSession)
		return err
	})
}

// SessionUser returns the user name for a token, or ErrNotFound.
func (s *Store) SessionUser(ctx context.Context, token string) (string, error) {
	var username string
	err := s.db.QueryRowContext(ctx, `SELECT username FROM sessions JOIN users ON users.id = user_id
		WHERE token_hash = ? AND expires_at > ?`, hashToken(token), time.Now().Unix()).Scan(&username)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return username, err
}

// Logout ends a session.
func (s *Store) Logout(ctx context.Context, token string) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec("DELETE FROM sessions WHERE token_hash = ?", hashToken(token))
		return err
	})
}

// oneRow returns ErrBadLogin if the statement changed nothing.
func oneRow(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrBadLogin
	}
	return nil
}

func hashToken(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}
