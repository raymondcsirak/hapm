package api

import (
	"context"
	"crypto/subtle"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/raymondcsirak/hapm/internal/apply"
	"github.com/raymondcsirak/hapm/internal/config"
	"github.com/raymondcsirak/hapm/internal/traffic"
)

type idSeries struct {
	ID int `json:"id"`
	traffic.Series
}

type backendSeries struct {
	idSeries
	Response []float64 `json:"response"`
}

func (s *Server) traffic(_ http.ResponseWriter, r *http.Request) (any, error) {
	state, err := s.Store.State(r.Context())
	if err != nil {
		return nil, err
	}
	hosts, services, backends := []idSeries{}, []idSeries{}, []backendSeries{}
	for _, h := range state.Hosts {
		hosts = append(hosts, idSeries{h.ID, s.Traffic.Get(config.HostKey(h.ID))})
	}
	for _, t := range state.Services {
		services = append(services, idSeries{t.ID, s.Traffic.Get(config.ServiceName(t.ID))})
	}
	for _, b := range state.Backends {
		series := s.Traffic.Get(config.BackendName(b.ID))
		backends = append(backends, backendSeries{idSeries{b.ID, series}, series.Response})
	}
	return map[string]any{
		"interval": int(traffic.Interval / time.Second),
		"total":    s.Traffic.Get(apply.Total), "hosts": hosts, "services": services, "backends": backends,
	}, nil
}

var metricsClient = &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
	DisableKeepAlives: true,
	DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", "/run/hapm/metrics.sock")
	}}}

// metrics serves HAProxy's metrics for Prometheus, and the names that HAProxy
// does not know. It needs its own token, because Prometheus cannot log in.
func (s *Server) metrics(w http.ResponseWriter, r *http.Request) {
	if s.MetricsToken == "" {
		http.Error(w, "set HAPM_METRICS_TOKEN to use this", http.StatusNotFound)
		return
	}
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if subtle.ConstantTimeCompare([]byte(token), []byte(s.MetricsToken)) != 1 {
		w.Header().Set("WWW-Authenticate", "Bearer")
		http.Error(w, "wrong token", http.StatusUnauthorized)
		return
	}
	state, err := s.Store.State(r.Context())
	if err != nil {
		http.Error(w, "cannot read the database", http.StatusInternalServerError)
		return
	}
	req, err := http.NewRequestWithContext(r.Context(), "GET", "http://haproxy/metrics", nil)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	res, err := metricsClient.Do(req)
	if err != nil {
		http.Error(w, "haproxy does not answer", http.StatusBadGateway)
		return
	}
	defer res.Body.Close()
	w.Header().Set("Content-Type", res.Header.Get("Content-Type"))
	if _, err := io.Copy(w, res.Body); err != nil {
		return
	}
	fmt.Fprint(w, "# HELP hapm_proxy_info The name of a backend or TCP service in HAPM.\n# TYPE hapm_proxy_info gauge\n")
	for _, b := range state.Backends {
		fmt.Fprintf(w, "hapm_proxy_info{proxy=%q,name=%s} 1\n", config.BackendName(b.ID), label(b.Name))
	}
	for _, t := range state.Services {
		fmt.Fprintf(w, "hapm_proxy_info{proxy=%q,name=%s} 1\n", config.ServiceName(t.ID), label(t.Name))
	}
	fmt.Fprint(w, "# HELP hapm_certificate_expiry_timestamp_seconds When a certificate expires.\n# TYPE hapm_certificate_expiry_timestamp_seconds gauge\n")
	for _, c := range state.Certificates {
		if c.PEM != "" {
			fmt.Fprintf(w, "hapm_certificate_expiry_timestamp_seconds{id=\"%d\",domain=%s} %s\n",
				c.ID, label(c.Domains[0]), strconv.FormatInt(c.ExpiresAt.Unix(), 10))
		}
	}
}

func label(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(s) + `"`
}
