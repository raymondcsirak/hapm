// Package api serves the JSON API that the admin UI uses. openapi.yaml
// describes it.
package api

import (
	"context"
	"crypto/subtle"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/raymondcsirak/hapm/internal/apply"
	"github.com/raymondcsirak/hapm/internal/config"
	"github.com/raymondcsirak/hapm/internal/store"
)

//go:embed openapi.yaml
var spec []byte

const (
	cookieName = "hapm_session"
	maxBody    = 1 << 20
)

// Server answers API requests.
type Server struct {
	Store    *store.Store
	Pipeline *apply.Pipeline
	// SetupToken proves that whoever creates the first user can read the log.
	SetupToken string

	logins limiter
}

// httpError is an error with its own status code.
type httpError struct {
	status  int
	message string
}

func (e *httpError) Error() string { return e.message }

func fail(status int, format string, args ...any) error {
	return &httpError{status, fmt.Sprintf(format, args...)}
}

// handler returns the value to send as JSON, or nil for an empty answer.
type handler func(w http.ResponseWriter, r *http.Request) (any, error)

type route struct {
	pattern string
	handle  handler
	public  bool // works without a session
}

func (s *Server) routes() []route {
	return []route{
		{"GET /setup", s.setupStatus, true},
		{"POST /setup", s.setup, true},
		{"POST /login", s.login, true},
		{"POST /logout", s.logout, false},
		{"GET /me", s.me, false},
		{"GET /backends", s.listBackends, false},
		{"POST /backends", s.createBackend, false},
		{"PUT /backends/{id}", s.updateBackend, false},
		{"DELETE /backends/{id}", s.deleteBackend, false},
		{"GET /hosts", s.listHosts, false},
		{"POST /hosts", s.createHost, false},
		{"PUT /hosts/{id}", s.updateHost, false},
		{"DELETE /hosts/{id}", s.deleteHost, false},
		{"GET /status", s.status, false},
		{"GET /applies", s.applies, false},
		{"POST /applies/{id}/rollback", s.rollback, false},
	}
}

// Handler returns the handler for everything on the admin port.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintln(w, "ok")
	})
	mux.HandleFunc("GET /api/v1/openapi.yaml", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/yaml")
		w.Write(spec)
	})
	for _, rt := range s.routes() {
		method, path, _ := strings.Cut(rt.pattern, " ")
		mux.Handle(method+" /api/v1"+path, s.wrap(rt))
	}
	// Together with the SameSite cookie, this stops other sites from sending
	// requests through the browser of a logged-in user.
	return http.NewCrossOriginProtection().Handler(mux)
}

type userKey struct{}

func username(r *http.Request) string {
	name, _ := r.Context().Value(userKey{}).(string)
	return name
}

func (s *Server) wrap(rt route) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if !rt.public {
			name, err := s.sessionUser(r)
			if err != nil {
				sendError(w, r, err)
				return
			}
			r = r.WithContext(context.WithValue(r.Context(), userKey{}, name))
		}
		result, err := rt.handle(w, r)
		if err != nil {
			sendError(w, r, err)
			return
		}
		if result == nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		send(w, http.StatusOK, result)
	})
}

func (s *Server) sessionUser(r *http.Request) (string, error) {
	cookie, err := r.Cookie(cookieName)
	if err != nil {
		return "", fail(http.StatusUnauthorized, "log in first")
	}
	name, err := s.Store.SessionUser(r.Context(), cookie.Value)
	if errors.Is(err, store.ErrNotFound) {
		return "", fail(http.StatusUnauthorized, "log in first")
	}
	return name, err
}

func send(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(body)
}

func sendError(w http.ResponseWriter, r *http.Request, err error) {
	status := http.StatusInternalServerError
	var he *httpError
	var invalid *store.InvalidError
	switch {
	case errors.As(err, &he):
		status = he.status
	case errors.As(err, &invalid):
		status = http.StatusUnprocessableEntity
	case errors.Is(err, store.ErrNotFound):
		status = http.StatusNotFound
	default:
		log.Printf("%s %s: %v", r.Method, r.URL.Path, err)
	}
	send(w, status, map[string]string{"error": err.Error()})
}

func decode(r *http.Request, into any) error {
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(into); err != nil {
		return fail(http.StatusBadRequest, "cannot read the request: %v", err)
	}
	return nil
}

func pathID(r *http.Request) (int, error) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		return 0, store.ErrNotFound
	}
	return id, nil
}

// --- Setup and login --------------------------------------------------------

type credentials struct {
	Token    string `json:"token"` // setup only
	Username string `json:"username"`
	Password string `json:"password"`
}

func (s *Server) setupStatus(_ http.ResponseWriter, r *http.Request) (any, error) {
	done, err := s.Store.HasUsers(r.Context())
	return map[string]bool{"needed": !done}, err
}

func (s *Server) setup(w http.ResponseWriter, r *http.Request) (any, error) {
	var c credentials
	if err := decode(r, &c); err != nil {
		return nil, err
	}
	if done, err := s.Store.HasUsers(r.Context()); err != nil {
		return nil, err
	} else if done {
		return nil, fail(http.StatusConflict, "%v", store.ErrSetupDone)
	}
	if s.SetupToken == "" || subtle.ConstantTimeCompare([]byte(c.Token), []byte(s.SetupToken)) != 1 {
		return nil, fail(http.StatusForbidden, "wrong setup token; the container log shows the right one")
	}
	c.Username = strings.TrimSpace(c.Username)
	if c.Username == "" || len(c.Username) > 100 {
		return nil, fail(http.StatusUnprocessableEntity, "the user name must have 1 to 100 characters")
	}
	// bcrypt cannot use more than 72 bytes.
	if len(c.Password) < 10 || len(c.Password) > 72 {
		return nil, fail(http.StatusUnprocessableEntity, "the password must have 10 to 72 characters")
	}
	if err := s.Store.CreateFirstUser(r.Context(), c.Username, c.Password); errors.Is(err, store.ErrSetupDone) {
		return nil, fail(http.StatusConflict, "%v", err)
	} else if err != nil {
		return nil, err
	}
	return s.startSession(w, r, c)
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) (any, error) {
	var c credentials
	if err := decode(r, &c); err != nil {
		return nil, err
	}
	client := clientAddress(r)
	if !s.logins.start(client) {
		return nil, fail(http.StatusTooManyRequests, "too many failed logins; try again in a minute")
	}
	user, err := s.startSession(w, r, c)
	if err == nil {
		s.logins.reset(client)
	}
	return user, err
}

func (s *Server) startSession(w http.ResponseWriter, r *http.Request, c credentials) (any, error) {
	token, err := s.Store.Login(r.Context(), c.Username, c.Password)
	if errors.Is(err, store.ErrBadLogin) {
		return nil, fail(http.StatusUnauthorized, "%v", err)
	} else if err != nil {
		return nil, err
	}
	setCookie(w, token, int(store.SessionLifetime.Seconds()))
	return map[string]string{"username": c.Username}, nil
}

// The cookie is not marked Secure, because the admin port speaks plain HTTP.
func setCookie(w http.ResponseWriter, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: value, Path: "/", MaxAge: maxAge,
		HttpOnly: true, SameSite: http.SameSiteStrictMode})
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) (any, error) {
	cookie, err := r.Cookie(cookieName)
	if err != nil {
		return nil, err
	}
	setCookie(w, "", -1)
	return nil, s.Store.Logout(r.Context(), cookie.Value)
}

func (s *Server) me(_ http.ResponseWriter, r *http.Request) (any, error) {
	return map[string]string{"username": username(r)}, nil
}

// --- Backends ---------------------------------------------------------------

func (s *Server) change(r *http.Request, action string, edit func(*config.State) error) error {
	return s.Store.Change(r.Context(), username(r), action, edit, s.Pipeline.Apply)
}

func (s *Server) listBackends(_ http.ResponseWriter, r *http.Request) (any, error) {
	state, err := s.Store.State(r.Context())
	return state.Backends, err
}

func (s *Server) createBackend(_ http.ResponseWriter, r *http.Request) (any, error) {
	var b config.Backend
	if err := decode(r, &b); err != nil {
		return nil, err
	}
	b.ID = 0
	var state *config.State
	err := s.change(r, fmt.Sprintf("Create backend %q", b.Name), func(st *config.State) error {
		state = st
		st.Backends = append(st.Backends, b)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return state.Backends[len(state.Backends)-1], nil
}

func (s *Server) updateBackend(_ http.ResponseWriter, r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	var b config.Backend
	if err := decode(r, &b); err != nil {
		return nil, err
	}
	b.ID = id
	var saved *config.Backend
	err = s.change(r, fmt.Sprintf("Update backend %q", b.Name), func(st *config.State) error {
		i, err := findBackend(st, id)
		if err != nil {
			return err
		}
		st.Backends[i] = b
		saved = &st.Backends[i]
		return nil
	})
	return saved, err
}

func (s *Server) deleteBackend(_ http.ResponseWriter, r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	return nil, s.change(r, fmt.Sprintf("Delete backend %d", id), func(st *config.State) error {
		i, err := findBackend(st, id)
		if err != nil {
			return err
		}
		var users []string
		for _, h := range st.Hosts {
			if h.BackendID == id {
				users = append(users, h.Domains...)
			}
		}
		if len(users) > 0 {
			return fail(http.StatusConflict, "backend %q is still used by %s", st.Backends[i].Name, strings.Join(users, ", "))
		}
		st.Backends = slices.Delete(st.Backends, i, i+1)
		return nil
	})
}

func findBackend(st *config.State, id int) (int, error) {
	i := slices.IndexFunc(st.Backends, func(b config.Backend) bool { return b.ID == id })
	if i < 0 {
		return 0, store.ErrNotFound
	}
	return i, nil
}

// --- Hosts ------------------------------------------------------------------

func (s *Server) listHosts(_ http.ResponseWriter, r *http.Request) (any, error) {
	state, err := s.Store.State(r.Context())
	return state.Hosts, err
}

func (s *Server) createHost(_ http.ResponseWriter, r *http.Request) (any, error) {
	h := config.ProxyHost{Enabled: true}
	if err := decode(r, &h); err != nil {
		return nil, err
	}
	h.ID = 0
	var state *config.State
	err := s.change(r, "Create host "+strings.Join(h.Domains, ", "), func(st *config.State) error {
		state = st
		st.Hosts = append(st.Hosts, h)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return state.Hosts[len(state.Hosts)-1], nil
}

func (s *Server) updateHost(_ http.ResponseWriter, r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	h := config.ProxyHost{Enabled: true}
	if err := decode(r, &h); err != nil {
		return nil, err
	}
	h.ID = id
	var saved *config.ProxyHost
	err = s.change(r, "Update host "+strings.Join(h.Domains, ", "), func(st *config.State) error {
		i, err := findHost(st, id)
		if err != nil {
			return err
		}
		st.Hosts[i] = h
		saved = &st.Hosts[i]
		return nil
	})
	return saved, err
}

func (s *Server) deleteHost(_ http.ResponseWriter, r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	return nil, s.change(r, fmt.Sprintf("Delete host %d", id), func(st *config.State) error {
		i, err := findHost(st, id)
		if err != nil {
			return err
		}
		st.Hosts = slices.Delete(st.Hosts, i, i+1)
		return nil
	})
}

func findHost(st *config.State, id int) (int, error) {
	i := slices.IndexFunc(st.Hosts, func(h config.ProxyHost) bool { return h.ID == id })
	if i < 0 {
		return 0, store.ErrNotFound
	}
	return i, nil
}

// --- Status and history -----------------------------------------------------

type backendStatus struct {
	BackendID int            `json:"backend_id"`
	Servers   []serverStatus `json:"servers"` // in the order of the backend's servers
}

type serverStatus struct {
	Address string `json:"address"`
	Port    int    `json:"port"`
	apply.ServerStatus
}

func (s *Server) status(_ http.ResponseWriter, r *http.Request) (any, error) {
	state, err := s.Store.State(r.Context())
	if err != nil {
		return nil, err
	}
	live, err := s.Pipeline.Status(r.Context())
	if err != nil {
		return nil, err
	}
	result := []backendStatus{}
	for _, b := range state.Backends {
		bs := backendStatus{BackendID: b.ID}
		for i, srv := range b.Servers {
			st, ok := live[config.BackendName(b.ID)+"/"+config.ServerName(i)]
			if !ok {
				st.Status = "unknown" // a change is being applied
			}
			bs.Servers = append(bs.Servers, serverStatus{srv.Address, srv.Port, st})
		}
		result = append(result, bs)
	}
	return result, nil
}

func (s *Server) applies(_ http.ResponseWriter, r *http.Request) (any, error) {
	return s.Store.Applies(r.Context())
}

// rollback saves an old snapshot as a new change, so it takes the same path.
func (s *Server) rollback(_ http.ResponseWriter, r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	snapshot, err := s.Store.Snapshot(r.Context(), id)
	if err != nil {
		return nil, err
	}
	return nil, s.change(r, fmt.Sprintf("Roll back to change %d", id), func(st *config.State) error {
		*st = snapshot
		return nil
	})
}
