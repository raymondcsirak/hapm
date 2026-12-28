package api

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/raymondcsirak/hapm/internal/acme"
	"github.com/raymondcsirak/hapm/internal/config"
	"github.com/raymondcsirak/hapm/internal/store"
)

// certificateView adds what clients should not have to work out.
type certificateView struct {
	config.Certificate
	Status    string     `json:"status"` // "active", "pending" or "failed"
	ExpiresAt *time.Time `json:"expires_at"`
}

func viewCertificate(c config.Certificate) certificateView {
	v := certificateView{Certificate: c, Status: "active", ExpiresAt: &c.ExpiresAt}
	if c.PEM == "" {
		v.Status, v.ExpiresAt = "pending", nil
		if c.Error != "" {
			v.Status = "failed"
		}
	}
	return v
}

func (s *Server) listCertificates(_ http.ResponseWriter, r *http.Request) (any, error) {
	state, err := s.Store.State(r.Context())
	list := []certificateView{}
	for _, c := range state.Certificates {
		list = append(list, viewCertificate(c))
	}
	return list, err
}

// automatic asks for a certificate from Let's Encrypt.
type automatic struct {
	Domains         []string `json:"domains"`
	Challenge       string   `json:"challenge"`
	DNSCredentialID int      `json:"dns_credential_id"`
}

func (a automatic) add(st *config.State) int {
	return st.AddCertificate(config.Certificate{Source: config.SourceACME,
		Domains: a.Domains, Challenge: a.Challenge, DNSCredentialID: a.DNSCredentialID})
}

// uploaded is a certificate that the user got elsewhere.
type uploaded struct {
	Certificate string `json:"certificate"`
	PrivateKey  string `json:"private_key"`
}

func (s *Server) saveCertificate(r *http.Request, edit func(*config.State) (*config.Certificate, string, error)) (any, error) {
	var saved *config.Certificate
	err := s.change(r, func(st *config.State) (action string, err error) {
		saved, action, err = edit(st)
		return action, err
	})
	if err != nil {
		return nil, err
	}
	s.Certificates.Wake()
	return viewCertificate(*saved), nil
}

func (s *Server) createCertificate(_ http.ResponseWriter, r *http.Request) (any, error) {
	var a automatic
	if err := decode(r, &a); err != nil {
		return nil, err
	}
	return s.saveCertificate(r, func(st *config.State) (*config.Certificate, string, error) {
		a.add(st)
		return &st.Certificates[len(st.Certificates)-1], "Request certificate for " + strings.Join(a.Domains, ", "), nil
	})
}

func (s *Server) uploadCertificate(_ http.ResponseWriter, r *http.Request) (any, error) {
	var u uploaded
	if err := decode(r, &u); err != nil {
		return nil, err
	}
	c := config.Certificate{Source: config.SourceCustom}
	if err := c.SetPEM(u.Certificate, u.PrivateKey); err != nil {
		return nil, &store.InvalidError{Err: err}
	}
	return s.saveCertificate(r, func(st *config.State) (*config.Certificate, string, error) {
		st.AddCertificate(c)
		return &st.Certificates[len(st.Certificates)-1], "Upload certificate for " + strings.Join(c.Domains, ", "), nil
	})
}

func (s *Server) replaceCertificate(_ http.ResponseWriter, r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	var u uploaded
	if err := decode(r, &u); err != nil {
		return nil, err
	}
	return s.saveCertificate(r, func(st *config.State) (*config.Certificate, string, error) {
		i, err := findCertificate(st, id)
		if err != nil {
			return nil, "", err
		}
		c := &st.Certificates[i]
		if c.Source != config.SourceCustom {
			return nil, "", fail(http.StatusConflict, "an automatic certificate renews itself")
		}
		if err := c.SetPEM(u.Certificate, u.PrivateKey); err != nil {
			return nil, "", &store.InvalidError{Err: err}
		}
		return c, "Replace certificate for " + strings.Join(c.Domains, ", "), nil
	})
}

func (s *Server) deleteCertificate(_ http.ResponseWriter, r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	return nil, s.change(r, func(st *config.State) (string, error) {
		i, err := findCertificate(st, id)
		if err != nil {
			return "", err
		}
		for _, h := range st.Hosts {
			if h.CertificateID == id {
				return "", fail(http.StatusConflict, "the certificate is still used by %s", strings.Join(h.Domains, ", "))
			}
		}
		domains := st.Certificates[i].Domains
		st.Certificates = slices.Delete(st.Certificates, i, i+1)
		return "Delete certificate for " + strings.Join(domains, ", "), nil
	})
}

// retryCertificate skips the waiting time after a failure.
func (s *Server) retryCertificate(_ http.ResponseWriter, r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	state, err := s.Store.State(r.Context())
	if err != nil {
		return nil, err
	}
	i, err := findCertificate(&state, id)
	if err != nil {
		return nil, err
	}
	if c := state.Certificates[i]; c.Source != config.SourceACME || c.Error == "" {
		return nil, fail(http.StatusConflict, "there is nothing to try again")
	}
	if err := s.Store.SetCertificateError(r.Context(), id, "", 0, time.Time{}); err != nil {
		return nil, err
	}
	s.Certificates.Wake()
	return nil, nil
}

func findCertificate(st *config.State, id int) (int, error) {
	i := slices.IndexFunc(st.Certificates, func(c config.Certificate) bool { return c.ID == id })
	if i < 0 {
		return 0, store.ErrNotFound
	}
	return i, nil
}

// --- DNS accounts -----------------------------------------------------------

func (s *Server) listProviders(http.ResponseWriter, *http.Request) (any, error) {
	return acme.Providers(), nil
}

func (s *Server) listDNSCredentials(_ http.ResponseWriter, r *http.Request) (any, error) {
	return s.Store.DNSCredentials(r.Context())
}

func (s *Server) createDNSCredential(_ http.ResponseWriter, r *http.Request) (any, error) {
	return s.saveDNSCredential(r, 0)
}

func (s *Server) updateDNSCredential(_ http.ResponseWriter, r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	return s.saveDNSCredential(r, id)
}

func (s *Server) saveDNSCredential(r *http.Request, id int) (any, error) {
	var in struct {
		Name     string            `json:"name"`
		Provider string            `json:"provider"`
		Config   map[string]string `json:"config"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len(in.Name) > 100 {
		return nil, fail(http.StatusUnprocessableEntity, "the name must have 1 to 100 characters")
	}
	if err := acme.CheckConfig(in.Provider, in.Config); err != nil {
		return nil, &store.InvalidError{Err: err}
	}
	action := "Update DNS account "
	if id == 0 {
		action = "Add DNS account "
	}
	id, err := s.Store.SaveDNSCredential(r.Context(), store.DNSCredential{ID: id, Name: in.Name, Provider: in.Provider, Config: in.Config})
	if err != nil {
		return nil, err
	}
	s.logActivity(r, username(r), action+in.Name)
	list, err := s.Store.DNSCredentials(r.Context())
	if err != nil {
		return nil, err
	}
	for _, c := range list {
		if c.ID == id {
			return c, nil
		}
	}
	return nil, errors.New("the DNS account is gone")
}

func (s *Server) deleteDNSCredential(_ http.ResponseWriter, r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	name, err := s.Store.DeleteDNSCredential(r.Context(), id)
	if err != nil {
		return nil, err
	}
	s.logActivity(r, username(r), "Delete DNS account "+name)
	return nil, nil
}
