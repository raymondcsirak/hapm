// Package api serves the admin UI and the JSON API that it uses. openapi.yaml
// describes the API.
package api

import (
	"cmp"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/raymondcsirak/hapm/internal/apply"
	"github.com/raymondcsirak/hapm/internal/config"
	"github.com/raymondcsirak/hapm/internal/store"
	"github.com/raymondcsirak/hapm/internal/traffic"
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
	UI         fs.FS
	// Certificates looks for work after a change.
	Certificates interface{ Wake() }

	Traffic *traffic.Recorder
	// MetricsToken opens /metrics. Empty turns it off.
	MetricsToken string
	// Restart stops this process, for the supervisor to start it again.
	Restart func()
	Version string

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
		{"PUT /password", s.changePassword, false},
		{"GET /apps", s.listApps, false},
		{"POST /apps", s.createApp, false},
		{"PUT /apps/{id}", s.updateApp, false},
		{"DELETE /apps/{id}", s.deleteApp, false},
		{"PUT /apps/{id}/layout", s.setLayout, false},
		{"GET /backends", s.listBackends, false},
		{"POST /backends", s.createBackend, false},
		{"PUT /backends/{id}", s.updateBackend, false},
		{"DELETE /backends/{id}", s.deleteBackend, false},
		{"GET /hosts", s.listHosts, false},
		{"POST /hosts", s.createHost, false},
		{"PUT /hosts/{id}", s.updateHost, false},
		{"DELETE /hosts/{id}", s.deleteHost, false},
		{"GET /services", s.listServices, false},
		{"POST /services", s.createService, false},
		{"PUT /services/{id}", s.updateService, false},
		{"DELETE /services/{id}", s.deleteService, false},
		{"GET /access-lists", s.listAccessLists, false},
		{"POST /access-lists", s.createAccessList, false},
		{"PUT /access-lists/{id}", s.updateAccessList, false},
		{"DELETE /access-lists/{id}", s.deleteAccessList, false},
		{"GET /certificates", s.listCertificates, false},
		{"POST /certificates", s.createCertificate, false},
		{"POST /certificates/upload", s.uploadCertificate, false},
		{"PUT /certificates/{id}/upload", s.replaceCertificate, false},
		{"POST /certificates/{id}/retry", s.retryCertificate, false},
		{"DELETE /certificates/{id}", s.deleteCertificate, false},
		{"GET /dns-providers", s.listProviders, false},
		{"GET /dns-credentials", s.listDNSCredentials, false},
		{"POST /dns-credentials", s.createDNSCredential, false},
		{"PUT /dns-credentials/{id}", s.updateDNSCredential, false},
		{"DELETE /dns-credentials/{id}", s.deleteDNSCredential, false},
		{"GET /warnings", s.warnings, false},
		{"GET /status", s.status, false},
		{"GET /traffic", s.traffic, false},
		{"GET /users", s.listUsers, false},
		{"POST /users", s.createUser, false},
		{"DELETE /users/{id}", s.deleteUser, false},
		{"GET /activity", s.activity, false},
		{"POST /backup", s.backup, false},
		{"POST /restore", s.restore, true},
		{"GET /applies", s.applies, false},
		{"POST /applies/{id}/rollback", s.rollback, false},
		{"POST /applies/{id}/undo", s.undo, false},
	}
}

// Handler returns the handler for everything on the admin port.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintln(w, "ok")
	})
	mux.HandleFunc("GET /metrics", s.metrics)
	mux.HandleFunc("GET /api/v1/openapi.yaml", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/yaml")
		w.Write(spec)
	})
	for _, rt := range s.routes() {
		method, path, _ := strings.Cut(rt.pattern, " ")
		mux.Handle(method+" /api/v1"+path, s.wrap(rt))
	}
	mux.Handle("GET /", s.ui())
	// Together with the SameSite cookie, this stops other sites from sending
	// requests through the browser of a logged-in user.
	return http.NewCrossOriginProtection().Handler(mux)
}

func (s *Server) ui() http.Handler {
	files := http.FileServerFS(s.UI)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		// The names of files in assets/ change with their content.
		if strings.HasPrefix(r.URL.Path, "/assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		files.ServeHTTP(w, r)
	})
}

type userKey struct{}

// revisionHeader says which revision of the state an answer shows. A change that
// sends it back is refused if there has been another one since, so that nobody
// overwrites what they have not seen.
const revisionHeader = "HAPM-Revision"

type revisionKey struct{}

// answers sets the revision that the answer shows.
func answers(r *http.Request, revision int) {
	*r.Context().Value(revisionKey{}).(*int) = revision
}

func username(r *http.Request) string {
	name, _ := r.Context().Value(userKey{}).(string)
	return name
}

func (s *Server) wrap(rt route) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		limit := int64(maxBody)
		if rt.pattern == "POST /restore" {
			limit = maxBackup
		}
		r.Body = http.MaxBytesReader(w, r.Body, limit)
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
		revision := -1
		r = r.WithContext(context.WithValue(r.Context(), revisionKey{}, &revision))
		result, err := rt.handle(w, r)
		if err != nil {
			sendError(w, r, err)
			return
		}
		if revision >= 0 {
			w.Header().Set(revisionHeader, strconv.Itoa(revision))
		}
		if result == nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if data, ok := result.([]byte); ok {
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Write(data)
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
	var rejected *apply.RejectedError
	switch {
	case errors.As(err, &he):
		status = he.status
	case errors.As(err, &invalid), errors.As(err, &rejected):
		status = http.StatusUnprocessableEntity
	case errors.Is(err, store.ErrNotFound):
		status = http.StatusNotFound
	case errors.Is(err, store.ErrNothingToUndo):
		status = http.StatusConflict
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
	if err := s.checkSetupToken(c.Token); err != nil {
		return nil, err
	}
	name, err := checkUsername(c.Username)
	if err != nil {
		return nil, err
	}
	c.Username = name
	if err := checkPassword(c.Password); err != nil {
		return nil, err
	}
	if err := s.Store.CreateFirstUser(r.Context(), c.Username, c.Password); errors.Is(err, store.ErrSetupDone) {
		return nil, fail(http.StatusConflict, "%v", err)
	} else if err != nil {
		return nil, err
	}
	s.logActivity(r, c.Username, "Set up HAPM")
	return s.startSession(w, r, c)
}

// bcrypt cannot use more than 72 bytes.
func checkPassword(password string) error {
	if len(password) < 10 || len(password) > 72 {
		return fail(http.StatusUnprocessableEntity, "the password must have 10 to 72 characters")
	}
	return nil
}

func (s *Server) changePassword(_ http.ResponseWriter, r *http.Request) (any, error) {
	var p struct {
		Current string `json:"current"`
		New     string `json:"new"`
	}
	if err := decode(r, &p); err != nil {
		return nil, err
	}
	if err := checkPassword(p.New); err != nil {
		return nil, err
	}
	cookie, err := r.Cookie(cookieName)
	if err != nil {
		return nil, err
	}
	// Someone with a stolen session must not be able to guess the password.
	client := clientAddress(r)
	if !s.logins.start(client) {
		return nil, fail(http.StatusTooManyRequests, "too many wrong passwords; try again in a minute")
	}
	err = s.Store.ChangePassword(r.Context(), username(r), p.Current, p.New, cookie.Value)
	if errors.Is(err, store.ErrBadLogin) {
		return nil, fail(http.StatusForbidden, "the current password is wrong")
	} else if err == nil {
		s.logins.reset(client)
		s.logActivity(r, username(r), "Change password")
	}
	return nil, err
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
		s.logActivity(r, c.Username, "Log in")
	} else {
		// Without the name: people type passwords into the wrong field.
		s.logActivity(r, "", "Failed login")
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
	return map[string]string{"username": username(r), "version": s.Version}, nil
}

// --- Backends ---------------------------------------------------------------

func (s *Server) change(r *http.Request, edit func(*config.State) (action string, err error)) error {
	err := s.Store.Change(r.Context(), username(r), func(st *config.State) (string, error) {
		if seen := r.Header.Get(revisionHeader); seen != "" && seen != strconv.Itoa(st.Revision) {
			return "", fail(http.StatusConflict, "something else has changed in the meantime; check it and try again")
		}
		return edit(st)
	}, s.apply(r))
	if err != nil && strings.Contains(err.Error(), "FOREIGN KEY constraint") {
		// The state has no DNS accounts, so only the database can tell.
		return fail(http.StatusUnprocessableEntity, "this DNS account does not exist")
	}
	return err
}

// apply returns the pipeline, and lets the answer show the new revision.
func (s *Server) apply(r *http.Request) store.Applier {
	return func(ctx context.Context, next config.State, commit func() error) error {
		answers(r, next.Revision)
		return s.Pipeline.Apply(ctx, next, commit)
	}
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
	var state *config.State
	err := s.change(r, func(st *config.State) (string, error) {
		state = st
		b.AppID = joinApp(st, b.AppID, 0, 0, cmp.Or(b.Name, "App"))
		st.AddBackend(b)
		i, err := findApp(st, b.AppID)
		if err != nil {
			return "", fail(http.StatusUnprocessableEntity, "app %d does not exist", b.AppID)
		}
		return describeServers(cmp.Or(b.Name, st.Apps[i].Name), nil, b.Servers), nil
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
	err = s.change(r, func(st *config.State) (string, error) {
		i, err := findBackend(st, id)
		if err != nil {
			return "", err
		}
		old := st.Backends[i]
		b.AppID = joinApp(st, b.AppID, old.AppID, 0, "")
		if b.Name == "" {
			b.Name = old.Name
		}
		st.Backends[i] = b
		st.Normalize() // to compare it with the old one
		saved = &st.Backends[i]
		return describeBackend(st, old, *saved), nil
	})
	return saved, err
}

func (s *Server) deleteBackend(_ http.ResponseWriter, r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	return nil, s.change(r, func(st *config.State) (string, error) {
		i, err := findBackend(st, id)
		if err != nil {
			return "", err
		}
		b := st.Backends[i]
		action := describeServers(frontends(st, b), b.Servers, nil)
		st.RemoveBackend(id)
		return action, nil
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

// hostRequest is a host that can bring a new backend instead of the ID of one.
// That form saves both in one change, or neither. A new automatic certificate
// works the same way, and is for the domains of the host.
type hostRequest struct {
	config.ProxyHost
	Backend     *config.Backend `json:"backend"`
	Certificate *automatic      `json:"certificate"`
}

func decodeHost(r *http.Request) (hostRequest, error) {
	h := hostRequest{ProxyHost: config.ProxyHost{Enabled: true}}
	if err := decode(r, &h); err != nil {
		return h, err
	}
	targets := 0
	for _, set := range []bool{h.Backend != nil, h.BackendID != 0, h.Redirect != nil} {
		if set {
			targets++
		}
	}
	if targets > 1 {
		return h, fail(http.StatusUnprocessableEntity, "a host can have only one of backend_id, a new backend and a redirect")
	}
	if h.Certificate != nil && h.CertificateID != 0 {
		return h, fail(http.StatusUnprocessableEntity, "a host cannot have both certificate_id and a new certificate")
	}
	return h, nil
}

// link adds the new objects, if there are any, and returns the host with their IDs.
func (h hostRequest) link(st *config.State, currentApp int) config.ProxyHost {
	name := strings.Join(h.Domains, ", ")
	if h.Backend != nil {
		name = cmp.Or(h.Backend.Name, name)
	}
	h.AppID = joinApp(st, h.AppID, currentApp, h.BackendID, name)
	if h.Backend != nil {
		h.Backend.AppID = h.AppID
		h.BackendID = st.AddBackend(*h.Backend)
	}
	if h.Certificate != nil {
		h.Certificate.Domains = slices.Clone(h.Domains)
		h.CertificateID = h.Certificate.add(st)
	}
	return h.ProxyHost
}

func (s *Server) createHost(_ http.ResponseWriter, r *http.Request) (any, error) {
	h, err := decodeHost(r)
	if err != nil {
		return nil, err
	}
	var state *config.State
	err = s.change(r, func(st *config.State) (string, error) {
		state = st
		st.AddHost(h.link(st, 0))
		return "Add " + hostTitle(h.ProxyHost), nil
	})
	if err != nil {
		return nil, err
	}
	s.Certificates.Wake()
	return state.Hosts[len(state.Hosts)-1], nil
}

func (s *Server) updateHost(_ http.ResponseWriter, r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	h, err := decodeHost(r)
	if err != nil {
		return nil, err
	}
	h.ID = id
	var saved *config.ProxyHost
	err = s.change(r, func(st *config.State) (string, error) {
		i, err := findHost(st, id)
		if err != nil {
			return "", err
		}
		old := st.Hosts[i]
		st.Hosts[i] = h.link(st, old.AppID)
		st.Normalize() // to compare it with the old one
		saved = &st.Hosts[i]
		return describeHost(st, old, *saved), nil
	})
	if err != nil {
		return nil, err
	}
	s.Certificates.Wake()
	return saved, nil
}

func (s *Server) deleteHost(_ http.ResponseWriter, r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	return nil, s.change(r, func(st *config.State) (string, error) {
		i, err := findHost(st, id)
		if err != nil {
			return "", err
		}
		action := "Remove " + hostTitle(st.Hosts[i])
		st.Hosts = slices.Delete(st.Hosts, i, i+1)
		return action, nil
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
	ServiceID int            `json:"service_id,omitempty"` // a TCP service checks the servers by itself
	Servers   []serverStatus `json:"servers"`              // in the order of the backend's servers
}

type serverStatus struct {
	Address string `json:"address"`
	Port    int    `json:"port"`
	apply.ServerStatus
}

// counted is how much a host or TCP service did since the last change.
type counted struct {
	ID       int   `json:"id"`
	Requests int64 `json:"requests"`
	Errors   int64 `json:"errors"`
	Bytes    int64 `json:"bytes"`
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
	worker, traffic, err := s.Pipeline.Traffic(r.Context())
	if err != nil {
		return nil, err
	}
	count := func(id int, key string) counted {
		c := traffic[key]
		return counted{id, c.Requests, c.Errors, c.Bytes}
	}
	hosts, services := []counted{}, []counted{}
	for _, h := range state.Hosts {
		hosts = append(hosts, count(h.ID, config.HostKey(h.ID)))
	}
	for _, t := range state.Services {
		services = append(services, count(t.ID, config.ServiceName(t.ID)))
	}
	result := []backendStatus{}
	for _, b := range state.Backends {
		bs := backendStatus{BackendID: b.ID}
		for i, srv := range b.Servers {
			st, ok := live[config.BackendName(b.ID)+"/"+config.ServerName(i)]
			if !ok {
				st.Status = "unknown" // a change is being applied
			}
			for _, t := range state.Services {
				if t.BackendID == b.ID {
					own := live[config.ServiceName(t.ID)+"/"+config.ServerName(i)]
					st.Sessions += own.Sessions
					st.Counters = st.Counters.Add(own.Counters)
				}
			}
			bs.Servers = append(bs.Servers, serverStatus{srv.Address, srv.Port, st})
		}
		result = append(result, bs)
		for _, t := range state.Services {
			if t.BackendID != b.ID || !t.Live() {
				continue
			}
			ts := backendStatus{BackendID: b.ID, ServiceID: t.ID}
			for i, srv := range b.Servers {
				st, ok := live[config.ServiceName(t.ID)+"/"+config.ServerName(i)]
				if !ok {
					st.Status = "unknown"
				}
				ts.Servers = append(ts.Servers, serverStatus{srv.Address, srv.Port, st})
			}
			result = append(result, ts)
		}
	}
	return map[string]any{"revision": state.Revision, "worker": worker, "backends": result, "hosts": hosts, "services": services}, nil
}

// warnings are problems that the user has to solve outside HAPM.
func (s *Server) warnings(_ http.ResponseWriter, _ *http.Request) (any, error) {
	list := []string{}
	if w := s.Pipeline.Warning(); w != "" {
		list = append(list, w)
	}
	return list, nil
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
	return nil, s.change(r, func(st *config.State) (string, error) {
		st.Restore(snapshot)
		return fmt.Sprintf("Roll back to change %d", id), nil
	})
}

func (s *Server) undo(_ http.ResponseWriter, r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	return nil, s.Store.Undo(r.Context(), username(r), id, s.apply(r))
}
