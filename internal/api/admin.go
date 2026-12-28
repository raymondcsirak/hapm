package api

import (
	"crypto/subtle"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
	"time"
	"unicode"

	"github.com/raymondcsirak/hapm/internal/store"
)

const maxBackup = 64 << 20

// logActivity records what someone did. The action itself is already done, so a
// failure only goes to the container's log.
func (s *Server) logActivity(r *http.Request, username, action string) {
	if err := s.Store.Log(r.Context(), username, clientAddress(r), action); err != nil {
		log.Printf("cannot record %q: %v", action, err)
	}
}

func (s *Server) activity(_ http.ResponseWriter, r *http.Request) (any, error) {
	return s.Store.Activities(r.Context())
}

// --- Users ------------------------------------------------------------------

func checkUsername(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 100 || strings.ContainsFunc(name, func(c rune) bool { return !unicode.IsPrint(c) }) {
		return "", fail(http.StatusUnprocessableEntity, "the user name must have 1 to 100 printable characters")
	}
	return name, nil
}

func (s *Server) listUsers(_ http.ResponseWriter, r *http.Request) (any, error) {
	return s.Store.Users(r.Context())
}

func (s *Server) createUser(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	name, err := checkUsername(in.Username)
	if err != nil {
		return nil, err
	}
	if err := checkPassword(in.Password); err != nil {
		return nil, err
	}
	id, err := s.Store.AddUser(r.Context(), name, in.Password)
	if err != nil {
		return nil, err
	}
	s.logActivity(r, username(r), "Add user "+name)
	return store.User{ID: id, Username: name}, nil
}

func (s *Server) deleteUser(_ http.ResponseWriter, r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	name, err := s.Store.DeleteUser(r.Context(), id, username(r))
	if err != nil {
		return nil, err
	}
	s.logActivity(r, username(r), "Delete user "+name)
	return nil, nil
}

// --- Backup and restore -----------------------------------------------------

// checkOwnPassword protects against a stolen session.
func (s *Server) checkOwnPassword(r *http.Request, password string) error {
	client := clientAddress(r)
	if !s.logins.start(client) {
		return fail(http.StatusTooManyRequests, "too many wrong passwords; try again in a minute")
	}
	err := s.Store.CheckPassword(r.Context(), username(r), password)
	if errors.Is(err, store.ErrBadLogin) {
		return fail(http.StatusForbidden, "your password is wrong")
	} else if err == nil {
		s.logins.reset(client)
	}
	return err
}

func (s *Server) backup(w http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Password       string `json:"password"`
		BackupPassword string `json:"backup_password"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if len(in.BackupPassword) < 10 {
		return nil, fail(http.StatusUnprocessableEntity, "the backup password must have at least 10 characters")
	}
	if err := s.checkOwnPassword(r, in.Password); err != nil {
		return nil, err
	}
	data, err := s.Store.Backup(r.Context(), in.BackupPassword)
	if err != nil {
		return nil, err
	}
	s.logActivity(r, username(r), "Download a backup")
	w.Header().Set("Content-Disposition", `attachment; filename="hapm-`+time.Now().UTC().Format("2006-01-02")+`.backup"`)
	return data, nil
}

// restore works for users, and with the setup token on a new machine. The token
// is a header, so that it can be checked before a large body is read.
func (s *Server) restore(_ http.ResponseWriter, r *http.Request) (any, error) {
	name, err := s.mayRestore(r, r.Header.Get("X-Setup-Token"))
	if err != nil {
		return nil, err
	}
	if err := r.ParseMultipartForm(maxBackup); err != nil {
		return nil, fail(http.StatusBadRequest, "cannot read the request: %v", err)
	}
	defer r.MultipartForm.RemoveAll()
	file, _, err := r.FormFile("file")
	if err != nil {
		return nil, fail(http.StatusBadRequest, "the request has no file")
	}
	defer file.Close()
	data, err := io.ReadAll(file)
	if err != nil {
		return nil, err
	}
	if err := s.Store.PrepareRestore(r.Context(), data, r.FormValue("backup_password"), s.Pipeline.Check, name, clientAddress(r)); err != nil {
		return nil, err
	}
	log.Print("restoring a backup")
	s.Restart() // the server still finishes this request
	return nil, nil
}

func (s *Server) mayRestore(r *http.Request, token string) (username string, err error) {
	if done, err := s.Store.HasUsers(r.Context()); err != nil {
		return "", err
	} else if done {
		return s.sessionUser(r)
	}
	return "", s.checkSetupToken(token)
}

func (s *Server) checkSetupToken(token string) error {
	if s.SetupToken == "" || subtle.ConstantTimeCompare([]byte(token), []byte(s.SetupToken)) != 1 {
		return fail(http.StatusForbidden, "wrong setup token; the container log shows the right one")
	}
	return nil
}
