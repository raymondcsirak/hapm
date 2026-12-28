package api

import (
	"fmt"
	"net/http"
	"slices"

	"github.com/raymondcsirak/hapm/internal/config"
	"github.com/raymondcsirak/hapm/internal/store"
)

func (s *Server) listServices(_ http.ResponseWriter, r *http.Request) (any, error) {
	state, err := s.Store.State(r.Context())
	return state.Services, err
}

// serviceRequest can bring its own new backend, like a host.
type serviceRequest struct {
	config.Service
	Backend *config.Backend `json:"backend"`
}

func (s *Server) saveService(r *http.Request, id int) (any, error) {
	t := serviceRequest{Service: config.Service{Enabled: true}}
	if err := decode(r, &t); err != nil {
		return nil, err
	}
	if (t.Backend == nil) == (t.BackendID == 0) {
		return nil, fail(http.StatusUnprocessableEntity, "a service needs either backend_id or a new backend")
	}
	t.ID = id
	var saved *config.Service
	err := s.change(r, func(st *config.State) (string, error) {
		if t.Backend != nil {
			t.BackendID = st.AddBackend(*t.Backend)
		}
		if id == 0 {
			st.AddService(t.Service)
			saved = &st.Services[len(st.Services)-1]
			return fmt.Sprintf("Create service %q", t.Name), nil
		}
		i, err := findService(st, id)
		if err != nil {
			return "", err
		}
		action := "Update"
		if t.Enabled != st.Services[i].Enabled {
			action = map[bool]string{true: "Turn on", false: "Turn off"}[t.Enabled]
		}
		st.Services[i] = t.Service
		saved = &st.Services[i]
		return fmt.Sprintf("%s service %q", action, t.Name), nil
	})
	if err != nil {
		return nil, err
	}
	return saved, nil
}

func (s *Server) createService(_ http.ResponseWriter, r *http.Request) (any, error) {
	return s.saveService(r, 0)
}

func (s *Server) updateService(_ http.ResponseWriter, r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	return s.saveService(r, id)
}

func (s *Server) deleteService(_ http.ResponseWriter, r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	return nil, s.change(r, func(st *config.State) (string, error) {
		i, err := findService(st, id)
		if err != nil {
			return "", err
		}
		name := st.Services[i].Name
		st.Services = slices.Delete(st.Services, i, i+1)
		return fmt.Sprintf("Delete service %q", name), nil
	})
}

func findService(st *config.State, id int) (int, error) {
	i := slices.IndexFunc(st.Services, func(t config.Service) bool { return t.ID == id })
	if i < 0 {
		return 0, store.ErrNotFound
	}
	return i, nil
}
