package api

import (
	"cmp"
	"net/http"
	"slices"

	"github.com/raymondcsirak/hapm/internal/config"
	"github.com/raymondcsirak/hapm/internal/store"
)

// appView is an app with everything in it.
type appView struct {
	config.App
	Hosts    []config.ProxyHost        `json:"hosts"`
	Services []config.Service          `json:"services"`
	Backends []config.Backend          `json:"backends"`
	Layout   map[string]store.Position `json:"layout"`
}

func (s *Server) listApps(_ http.ResponseWriter, r *http.Request) (any, error) {
	state, err := s.Store.State(r.Context())
	if err != nil {
		return nil, err
	}
	layouts, err := s.Store.Layouts(r.Context())
	if err != nil {
		return nil, err
	}
	list := []appView{}
	for _, a := range state.Apps {
		v := appView{a, []config.ProxyHost{}, []config.Service{}, []config.Backend{}, layouts[a.ID]}
		if v.Layout == nil {
			v.Layout = map[string]store.Position{}
		}
		for _, h := range state.Hosts {
			if h.AppID == a.ID {
				v.Hosts = append(v.Hosts, h)
			}
		}
		for _, t := range state.Services {
			if t.AppID == a.ID {
				v.Services = append(v.Services, t)
			}
		}
		for _, b := range state.Backends {
			if b.AppID == a.ID {
				v.Backends = append(v.Backends, b)
			}
		}
		list = append(list, v)
	}
	answers(r, state.Revision)
	return list, nil
}

func (s *Server) createApp(_ http.ResponseWriter, r *http.Request) (any, error) {
	return s.saveApp(r, 0)
}

func (s *Server) updateApp(_ http.ResponseWriter, r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	return s.saveApp(r, id)
}

func (s *Server) saveApp(r *http.Request, id int) (any, error) {
	var a config.App
	if err := decode(r, &a); err != nil {
		return nil, err
	}
	a.ID = id
	var saved *config.App
	err := s.change(r, func(st *config.State) (string, error) {
		if id == 0 {
			st.AddApp(a)
			saved = &st.Apps[len(st.Apps)-1]
			return "Create app " + a.Name, nil
		}
		i, err := findApp(st, id)
		if err != nil {
			return "", err
		}
		old := st.Apps[i]
		st.Apps[i] = a
		saved = &st.Apps[i]
		if old.Name != a.Name {
			return "Rename " + old.Name + " to " + a.Name, nil
		}
		return "Change the icon of " + a.Name, nil
	})
	return saved, err
}

func (s *Server) deleteApp(_ http.ResponseWriter, r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	return nil, s.change(r, func(st *config.State) (string, error) {
		i, err := findApp(st, id)
		if err != nil {
			return "", err
		}
		name := st.Apps[i].Name
		st.RemoveApp(id)
		return "Delete app " + name, nil
	})
}

func findApp(st *config.State, id int) (int, error) {
	i := slices.IndexFunc(st.Apps, func(a config.App) bool { return a.ID == id })
	if i < 0 {
		return 0, store.ErrNotFound
	}
	return i, nil
}

const maxMoved = 1000

func (s *Server) setLayout(_ http.ResponseWriter, r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	var positions map[string]store.Position
	if err := decode(r, &positions); err != nil {
		return nil, err
	}
	if len(positions) > maxMoved {
		return nil, fail(http.StatusUnprocessableEntity, "a map cannot have more than %d moved blocks", maxMoved)
	}
	if positions == nil {
		positions = map[string]store.Position{}
	}
	return nil, s.Store.SetLayout(r.Context(), id, positions)
}

// joinApp decides on the app of an object that is being saved: the one it asks
// for, the one it was in, or that of its backend. The last resort is a new app
// with this name.
func joinApp(st *config.State, asked, current, backendID int, name string) int {
	if id := cmp.Or(asked, current); id != 0 {
		return id
	}
	return st.AppFor(backendID, name)
}
