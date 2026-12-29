package config

import (
	"reflect"
	"regexp"
	"slices"
)

// App groups hosts, services and backends that belong together. Each of these is
// in one app, and links only to backends of the same one.
type App struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
	Icon string `json:"icon"` // the UI knows which there are
}

var appIcon = regexp.MustCompile(`^[a-z0-9-]{0,30}$`)

// AddApp gives the app a new ID, which it returns.
func (s *State) AddApp(a App) int {
	a.ID = s.NextAppID
	s.NextAppID++
	s.Apps = append(s.Apps, a)
	return a.ID
}

// AppFor returns the app for a new object that did not ask for one: that of the
// backend it links to, or else a new one with this name.
func (s *State) AppFor(backendID int, name string) int {
	for _, b := range s.Backends {
		if b.ID == backendID {
			return b.AppID
		}
	}
	return s.AddApp(App{Name: cut(name)})
}

func cut(name string) string {
	if r := []rune(name); len(r) > 100 {
		return string(r[:100])
	}
	return name
}

// RemoveApp deletes an app with everything in it.
func (s *State) RemoveApp(id int) {
	s.Apps = slices.DeleteFunc(s.Apps, func(a App) bool { return a.ID == id })
	s.Hosts = slices.DeleteFunc(s.Hosts, func(h ProxyHost) bool { return h.AppID == id })
	s.Services = slices.DeleteFunc(s.Services, func(t Service) bool { return t.AppID == id })
	s.Backends = slices.DeleteFunc(s.Backends, func(b Backend) bool { return b.AppID == id })
}

// RemoveBackend deletes a backend. What linked to it stays, unconnected.
func (s *State) RemoveBackend(id int) {
	s.Backends = slices.DeleteFunc(s.Backends, func(b Backend) bool { return b.ID == id })
	for i := range s.Hosts {
		if s.Hosts[i].BackendID == id {
			s.Hosts[i].BackendID = 0
		}
	}
	for i := range s.Services {
		if s.Services[i].BackendID == id {
			s.Services[i].BackendID = 0
		}
	}
}

// Restore replaces everything that is in a snapshot.
func (s *State) Restore(snapshot State) {
	current := *s
	s.Apps, s.Hosts, s.Backends, s.Services = snapshot.Apps, snapshot.Hosts, snapshot.Backends, snapshot.Services
	if s.Apps == nil {
		s.groupIntoApps(current)
	}
}

// groupIntoApps sorts a snapshot from before there were apps: everything that
// shares a backend is one app. It keeps to the current app of the backend or host,
// if there is one.
func (s *State) groupIntoApps(current State) {
	s.Apps = []App{}
	group := func(id int, name string) int {
		if i := slices.IndexFunc(current.Apps, func(a App) bool { return a.ID == id }); i < 0 {
			return s.AddApp(App{Name: cut(name)})
		} else if !slices.Contains(s.Apps, current.Apps[i]) {
			s.Apps = append(s.Apps, current.Apps[i])
		}
		return id
	}
	apps := map[int]int{} // by backend
	for i := range s.Backends {
		b := &s.Backends[i]
		if j := slices.IndexFunc(current.Backends, func(c Backend) bool { return c.ID == b.ID }); j >= 0 {
			b.AppID = current.Backends[j].AppID
		}
		b.AppID = group(b.AppID, b.Name)
		apps[b.ID] = b.AppID
	}
	for i := range s.Services {
		s.Services[i].AppID = apps[s.Services[i].BackendID]
	}
	for i := range s.Hosts {
		h := &s.Hosts[i]
		if h.BackendID != 0 {
			h.AppID = apps[h.BackendID]
			continue
		}
		if j := slices.IndexFunc(current.Hosts, func(c ProxyHost) bool { return c.ID == h.ID }); j >= 0 {
			h.AppID = current.Hosts[j].AppID
		}
		h.AppID = group(h.AppID, h.Domains[0])
	}
}

// ChangedApp returns the app that differs between two states, or 0 if there is
// none or more than one.
func ChangedApp(a, b State) int {
	changed := 0
	seen := map[int]bool{}
	for _, app := range slices.Concat(a.Apps, b.Apps) {
		if seen[app.ID] || reflect.DeepEqual(a.only(app.ID), b.only(app.ID)) {
			continue
		}
		seen[app.ID] = true
		if changed != 0 {
			return 0
		}
		changed = app.ID
	}
	return changed
}

// only returns what is in one app.
func (s State) only(id int) (r State) {
	for _, a := range s.Apps {
		if a.ID == id {
			r.Apps = append(r.Apps, a)
		}
	}
	for _, h := range s.Hosts {
		if h.AppID == id {
			r.Hosts = append(r.Hosts, h)
		}
	}
	for _, b := range s.Backends {
		if b.AppID == id {
			r.Backends = append(r.Backends, b)
		}
	}
	for _, t := range s.Services {
		if t.AppID == id {
			r.Services = append(r.Services, t)
		}
	}
	return r
}
