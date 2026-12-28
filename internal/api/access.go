package api

import (
	"fmt"
	"net/http"
	"slices"
	"strings"

	"golang.org/x/crypto/bcrypt"

	"github.com/raymondcsirak/hapm/internal/config"
	"github.com/raymondcsirak/hapm/internal/store"
)

// HAProxy checks the password again for every request, so this is much cheaper
// than for the users of HAPM.
const accessCost = 5

func (s *Server) listAccessLists(_ http.ResponseWriter, r *http.Request) (any, error) {
	state, err := s.Store.State(r.Context())
	return state.AccessLists, err
}

type accessRequest struct {
	config.AccessList
	Users []struct {
		Name     string `json:"name"`
		Password string `json:"password"` // empty keeps the old one
	} `json:"users"`
}

func (s *Server) saveAccessList(r *http.Request, id int) (any, error) {
	var in accessRequest
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	in.ID = id
	hashes := map[string]string{}
	for _, u := range in.Users {
		if u.Password == "" {
			continue
		}
		if len(u.Password) < 8 || len(u.Password) > 72 {
			return nil, fail(http.StatusUnprocessableEntity, "the password of %q must have 8 to 72 bytes", u.Name)
		}
		hash, err := bcrypt.GenerateFromPassword([]byte(u.Password), accessCost)
		if err != nil {
			return nil, err
		}
		hashes[u.Name] = string(hash)
	}
	var saved *config.AccessList
	err := s.change(r, func(st *config.State) (string, error) {
		i := -1
		if id != 0 {
			var err error
			if i, err = findAccessList(st, id); err != nil {
				return "", err
			}
			for _, u := range st.AccessLists[i].Users {
				if hashes[u.Name] == "" {
					hashes[u.Name] = u.PasswordHash
				}
			}
		}
		l := in.AccessList
		for _, u := range in.Users {
			l.Users = append(l.Users, config.AccessUser{Name: u.Name, PasswordHash: hashes[u.Name]})
		}
		if i < 0 {
			st.AddAccessList(l)
			saved = &st.AccessLists[len(st.AccessLists)-1]
			return fmt.Sprintf("Create access list %q", l.Name), nil
		}
		st.AccessLists[i] = l
		saved = &st.AccessLists[i]
		return fmt.Sprintf("Update access list %q", l.Name), nil
	})
	if err != nil {
		return nil, err
	}
	return saved, nil
}

func (s *Server) createAccessList(_ http.ResponseWriter, r *http.Request) (any, error) {
	return s.saveAccessList(r, 0)
}

func (s *Server) updateAccessList(_ http.ResponseWriter, r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	return s.saveAccessList(r, id)
}

func (s *Server) deleteAccessList(_ http.ResponseWriter, r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	return nil, s.change(r, func(st *config.State) (string, error) {
		i, err := findAccessList(st, id)
		if err != nil {
			return "", err
		}
		name := st.AccessLists[i].Name
		var users []string
		for _, h := range st.Hosts {
			if h.AccessListID == id {
				users = append(users, h.Domains...)
			}
		}
		for _, t := range st.Services {
			if t.AccessListID == id {
				users = append(users, t.Name)
			}
		}
		if len(users) > 0 {
			return "", fail(http.StatusConflict, "access list %q is still used by %s", name, strings.Join(users, ", "))
		}
		st.AccessLists = slices.Delete(st.AccessLists, i, i+1)
		return fmt.Sprintf("Delete access list %q", name), nil
	})
}

func findAccessList(st *config.State, id int) (int, error) {
	i := slices.IndexFunc(st.AccessLists, func(l config.AccessList) bool { return l.ID == id })
	if i < 0 {
		return 0, store.ErrNotFound
	}
	return i, nil
}
