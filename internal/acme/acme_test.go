package acme

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/miekg/dns"

	"github.com/raymondcsirak/hapm/internal/apply"
	"github.com/raymondcsirak/hapm/internal/config"
	"github.com/raymondcsirak/hapm/internal/store"
)

func TestHide(t *testing.T) {
	err := hide(errors.New("a-secret is wrong"), "a-secret")
	if err.Error() != "*** is wrong" {
		t.Error(err)
	}
}

func TestNext(t *testing.T) {
	now := time.Now()
	pemFor := func(left time.Duration) string {
		chain, _ := selfSigned(t, now.Add(left-90*24*time.Hour), now.Add(left))
		return chain
	}
	const day = 24 * time.Hour
	cert := config.Certificate{ID: 1, Source: config.SourceACME}
	for name, c := range map[string]struct {
		change func(*config.Certificate)
		used   bool
		want   bool
	}{
		"new":                 {func(*config.Certificate) {}, false, true},
		"failed just now":     {func(c *config.Certificate) { c.NextAttempt = now.Add(time.Minute) }, true, false},
		"fresh":               {func(c *config.Certificate) { c.PEM = pemFor(80 * day) }, true, false},
		"a third left":        {func(c *config.Certificate) { c.PEM = pemFor(29 * day) }, true, true},
		"a third left unused": {func(c *config.Certificate) { c.PEM = pemFor(29 * day) }, false, false},
		"uploaded":            {func(c *config.Certificate) { c.PEM, c.Source = pemFor(day), config.SourceCustom }, true, false},
	} {
		st := config.State{Certificates: []config.Certificate{cert}}
		c.change(&st.Certificates[0])
		if c.used {
			st.Hosts = []config.ProxyHost{{Enabled: true, CertificateID: 1}}
		}
		if got := next(st, now) != nil; got != c.want {
			t.Errorf("%s: due %v, want %v", name, got, c.want)
		}
	}
}

func selfSigned(t *testing.T, from, to time.Time) (chain, key string) {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	c := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{"localhost"}, NotBefore: from, NotAfter: to,
		IsCA: true, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, c, c, k.Public(), k)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})), string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}))
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp4", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func run(t *testing.T, env []string, name string, args ...string) {
	t.Helper()
	bin, err := exec.LookPath(name)
	if err != nil {
		if os.Getenv("HAPM_REQUIRE_HAPROXY") != "" {
			t.Fatal(err)
		}
		t.Skipf("%s is not installed", name)
	}
	log, err := os.Create(filepath.Join(t.TempDir(), "log"))
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, args...)
	cmd.Env, cmd.Stdout, cmd.Stderr = append(os.Environ(), env...), log, log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cmd.Process.Signal(os.Interrupt)
		cmd.Wait()
		if t.Failed() {
			out, _ := os.ReadFile(log.Name())
			t.Logf("--- %s\n%s", name, out[max(0, len(out)-3000):])
		}
	})
}

// waitFor waits up to two minutes. The ACME client looks for the result of each
// domain again only after up to 7.5 seconds if the first look came too early.
func waitFor(t *testing.T, what string, ready func() bool) {
	t.Helper()
	for range 2400 {
		if ready() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("%s did not happen", what)
}

// zones starts a DNS server that knows where a zone begins, which Pebble's cannot
// tell, and asks upstream for everything else. It returns its address.
func zones(t *testing.T, zone, upstream string) string {
	t.Helper()
	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &dns.Server{PacketConn: conn, Handler: dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
		reply := new(dns.Msg).SetReply(q)
		if q.Question[0].Qtype != dns.TypeSOA {
			if reply, err := dns.Exchange(q, upstream); err == nil {
				w.WriteMsg(reply)
			}
			return
		}
		if q.Question[0].Name == zone {
			reply.Answer = []dns.RR{&dns.SOA{Hdr: dns.RR_Header{Name: zone, Rrtype: dns.TypeSOA, Class: dns.ClassINET}, Ns: "ns.test.", Mbox: "me.test."}}
		}
		w.WriteMsg(reply)
	})}
	go srv.ActivateAndServe()
	t.Cleanup(func() { srv.Shutdown() })
	return conn.LocalAddr().String()
}

// Gets certificates from Pebble, Let's Encrypt's test server, through a real
// HAProxy, with every way to prove a domain.
func TestIssueAndRenew(t *testing.T) {
	for _, name := range []string{"haproxy", "pebble", "pebble-challtestsrv"} {
		if _, err := exec.LookPath(name); err != nil && os.Getenv("HAPM_REQUIRE_HAPROXY") == "" {
			t.Skipf("%s is not installed", name)
		}
	}
	dir := t.TempDir()
	local := func(port int) string { return fmt.Sprintf("127.0.0.1:%d", port) }
	dnsPort, dnsAdmin, caPort, httpPort, httpsPort := freePort(t), freePort(t), freePort(t), freePort(t), freePort(t)
	run(t, nil, "pebble-challtestsrv", "-defaultIPv6", "", "-defaultIPv4", "127.0.0.1", "-dnsserver", local(dnsPort),
		"-management", local(dnsAdmin), "-http01", "", "-https01", "", "-tlsalpn01", "", "-doh", "")
	chain, key := selfSigned(t, time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	write := func(name, content string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	settings, _ := json.Marshal(map[string]any{"pebble": map[string]any{
		"listenAddress": local(caPort), "certificate": write("ca.pem", chain), "privateKey": write("ca.key", key), "httpPort": httpPort, "tlsPort": httpsPort,
		"profiles": map[string]any{"default": map[string]any{"description": "x", "validityPeriod": 7776000}},
	}})
	run(t, []string{"PEBBLE_VA_NOSLEEP=1", "PEBBLE_WFE_NONCEREJECT=0"}, "pebble", "-config", write("pebble.json", string(settings)), "-dnsserver", local(dnsPort))
	t.Setenv("LEGO_CA_CERTIFICATES", filepath.Join(dir, "ca.pem"))

	if err := os.MkdirAll("/run/hapm", 0o700); err != nil {
		t.Fatal(err)
	}
	base := config.State{HTTPPort: httpPort, HTTPSPort: httpsPort}
	p := &apply.Pipeline{Dir: filepath.Join(dir, "haproxy"), HAProxy: "haproxy", MasterSocket: filepath.Join(dir, "m.sock"), StatsSocket: "/run/hapm/haproxy.sock"}
	if err := p.Init(t.Context(), base); err != nil {
		t.Fatal(err)
	}
	run(t, nil, "haproxy", "-W", "-S", p.MasterSocket, "-f", filepath.Join(p.Dir, "current", "haproxy.cfg"))
	waitFor(t, "HAProxy", func() bool { c, err := net.Dial("tcp", local(httpPort)); return err == nil && c.Close() == nil })
	waitFor(t, "Pebble", func() bool { c, err := net.Dial("tcp", local(caPort)); return err == nil && c.Close() == nil })

	db, err := store.Open(t.Context(), filepath.Join(dir, "hapm.db"), base)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	m := New(db, p.Apply, fmt.Sprintf("https://localhost:%d/dir", caPort))
	m.DNSServers = []string{zones(t, "two.test.", local(dnsPort))}
	listen := func(socket string) net.Listener {
		t.Helper()
		os.Remove(socket)
		l, err := net.Listen("unix", socket)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { l.Close() })
		return l
	}
	go http.Serve(listen("/run/hapm/acme.sock"), m)
	go m.ServeTLS(listen("/run/hapm/acme-tls.sock"))

	// Stands in for Cloudflare's API, and passes records on to the DNS server.
	var records sync.Map // ID -> name
	relay := func(path string, record map[string]string) {
		body, _ := json.Marshal(record)
		res, err := http.Post("http://"+local(dnsAdmin)+path, "application/json", bytes.NewReader(body))
		if err != nil {
			t.Error(err)
			return
		}
		res.Body.Close()
	}
	api := http.NewServeMux()
	reply := func(w http.ResponseWriter, result any) {
		json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result})
	}
	api.HandleFunc("GET /zones", func(w http.ResponseWriter, r *http.Request) {
		if name := r.FormValue("name"); name != "two.test" {
			t.Errorf("asked for the zone %q", name)
		}
		reply(w, []any{map[string]string{"id": "zone", "name": "two.test"}})
	})
	api.HandleFunc("POST /zones/zone/dns_records", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Type, Name, Content string }
		json.NewDecoder(r.Body).Decode(&in)
		if in.Type != "TXT" {
			t.Errorf("record of type %q", in.Type)
		}
		id := rand.Text()
		records.Store(id, in.Name+".")
		relay("/set-txt", map[string]string{"host": in.Name + ".", "value": strings.Trim(in.Content, `"`)})
		reply(w, map[string]string{"id": id})
	})
	api.HandleFunc("DELETE /zones/zone/dns_records/{id}", func(w http.ResponseWriter, r *http.Request) {
		if name, ok := records.LoadAndDelete(r.PathValue("id")); ok {
			relay("/clear-txt", map[string]string{"host": name.(string)})
		}
		reply(w, nil)
	})
	cloudflare := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer good-token" {
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprintf(w, `{"success": false, "errors": [{"code": 9109, "message": "Invalid access token %s"}]}`, strings.TrimPrefix(got, "Bearer "))
			return
		}
		api.ServeHTTP(w, r)
	}))
	defer cloudflare.Close()
	m.Cloudflare = cloudflare.URL
	account, err := db.SaveDNSCredential(t.Context(), store.DNSCredential{Name: "test", Token: "good-token"})
	if err != nil {
		t.Fatal(err)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "%s %s", r.Header.Get("X-Forwarded-Proto"), r.Header.Get("X-Forwarded-For"))
	}))
	defer upstream.Close()

	change := func(edit func(*config.State)) {
		t.Helper()
		if err := db.Change(t.Context(), "me", func(st *config.State) (string, error) { edit(st); return "x", nil }, p.Apply); err != nil {
			t.Fatal(err)
		}
	}
	change(func(st *config.State) {
		app := st.AddApp(config.App{Name: "app"})
		b := st.AddBackend(config.Backend{AppID: app, Name: "app", Servers: []config.Server{{Address: "127.0.0.1", Port: upstream.Listener.Addr().(*net.TCPAddr).Port}}})
		add := func(challenge string, credential int, domains ...string) {
			c := st.AddCertificate(config.Certificate{Source: config.SourceACME, Challenge: challenge, DNSCredentialID: credential, Domains: domains})
			st.AddHost(config.ProxyHost{AppID: app, Enabled: true, Domains: domains, BackendID: b, CertificateID: c, ForceHTTPS: true, HSTS: true})
		}
		add(config.HTTP01, 0, "one.test", "www.one.test")
		add(config.DNS01, account, "*.two.test", "two.test")
		add(config.TLSALPN01, 0, "three.test", "www.three.test")
	})

	visit := func(url string) (*http.Response, string) {
		t.Helper()
		client := &http.Client{
			Timeout:       5 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			Transport: &http.Transport{DisableKeepAlives: true, TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
				DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
					port := httpPort
					if strings.HasSuffix(addr, ":443") {
						port = httpsPort
					}
					return (&net.Dialer{}).DialContext(ctx, "tcp", local(port))
				}},
		}
		res, err := client.Get(url)
		if err != nil {
			return &http.Response{}, err.Error()
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		return res, string(body)
	}
	// Plain HTTP works until the certificate exists.
	if res, body := visit("http://one.test/"); res.StatusCode != 200 || body != "http 127.0.0.1" {
		t.Errorf("before: %d %s", res.StatusCode, body)
	}

	ctx, stop := context.WithCancel(t.Context())
	stopped := make(chan struct{})
	go func() { m.Run(ctx); close(stopped) }()
	defer func() { stop(); <-stopped }()
	current := func() []config.Certificate {
		st, err := db.State(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return st.Certificates
	}
	waitFor(t, "issuing", func() bool {
		for _, c := range current() {
			if c.Error != "" {
				t.Fatalf("%v: %s", c.Domains, c.Error)
			}
		}
		return !slices.ContainsFunc(current(), func(c config.Certificate) bool { return c.PEM == "" })
	})

	for _, host := range []string{"one.test", "www.one.test", "two.test", "any.two.test", "three.test", "www.three.test"} {
		res, body := visit("https://" + host + "/")
		if res.StatusCode != 200 || body != "https 127.0.0.1" || res.Header.Get("Strict-Transport-Security") == "" {
			t.Errorf("https %s: %d %s %v", host, res.StatusCode, body, res.Header)
			continue
		}
		if err := res.TLS.PeerCertificates[0].VerifyHostname(host); err != nil {
			t.Error(err)
		}
		if res, _ := visit("http://" + host + "/a?b=c"); res.StatusCode != 308 || res.Header.Get("Location") != "https://"+host+"/a?b=c" {
			t.Errorf("http %s: %d %s", host, res.StatusCode, res.Header.Get("Location"))
		}
	}
	if _, body := visit("https://unknown.test/"); !strings.Contains(body, "unrecognized name") {
		t.Errorf("an unknown name got an answer: %s", body)
	}

	// Old certificates are replaced, although the domains redirect to HTTPS.
	old, oldKey := selfSigned(t, time.Now().Add(-80*24*time.Hour), time.Now().Add(10*24*time.Hour))
	change(func(st *config.State) {
		st.Certificates[0].PEM, st.Certificates[2].PEM = old+oldKey, old+oldKey
		// Domains that are passed on share the port with the challenge.
		st.AddService(config.Service{AppID: st.Apps[0].ID, Enabled: true, Name: "raw", Domains: []string{"raw.test"}, BackendID: st.Backends[0].ID})
	})
	m.Wake()
	for i, host := range map[int]string{0: "one.test", 2: "three.test"} {
		waitFor(t, "renewal of "+host, func() bool { return current()[i].PEM != old+oldKey })
		if res, _ := visit("https://" + host + "/"); res.TLS == nil || res.TLS.PeerCertificates[0].VerifyHostname(host) != nil {
			t.Errorf("the renewed certificate of %s is not served", host)
		}
	}
	// Nobody else gets the certificate of a challenge, or an answer without one.
	if conn, err := tls.Dial("tcp", local(httpsPort), &tls.Config{ServerName: "three.test", NextProtos: []string{"acme-tls/1"}, InsecureSkipVerify: true}); err == nil {
		conn.Close()
		t.Error("there is an answer to a challenge that is over")
	}

	// A failure is shown, without the token.
	broken, err := db.SaveDNSCredential(t.Context(), store.DNSCredential{Name: "broken", Token: "s3cr3t-token"})
	if err != nil {
		t.Fatal(err)
	}
	change(func(st *config.State) {
		st.AddCertificate(config.Certificate{Source: config.SourceACME, Challenge: config.DNS01, DNSCredentialID: broken, Domains: []string{"x.two.test"}})
	})
	m.Wake()
	waitFor(t, "failure", func() bool { return current()[3].Error != "" })
	if c := current()[3]; strings.Contains(c.Error, "s3cr3t") || !strings.Contains(c.Error, "Invalid access token") || c.Attempts != 1 {
		t.Errorf("error is %q after %d attempts", c.Error, c.Attempts)
	}
}
