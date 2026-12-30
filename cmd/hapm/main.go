// Command hapm manages an HAProxy instance.
//
//	hapm init             write a first config if there is none
//	hapm serve            apply the saved state and serve the admin UI
//	hapm reset-password   set a random password and print it; the first user's,
//	                      or that of the name after it
package main

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/raymondcsirak/hapm/internal/acme"
	"github.com/raymondcsirak/hapm/internal/api"
	"github.com/raymondcsirak/hapm/internal/apply"
	"github.com/raymondcsirak/hapm/internal/config"
	"github.com/raymondcsirak/hapm/internal/store"
	"github.com/raymondcsirak/hapm/internal/traffic"
	"github.com/raymondcsirak/hapm/web"
)

const (
	dataDir      = "/data"
	database     = dataDir + "/hapm.db"
	masterSocket = "/run/hapm/master.sock"
	statsSocket  = "/run/hapm/haproxy.sock"
	acmeSocket   = "/run/hapm/acme.sock"
	acmeTLS      = "/run/hapm/acme-tls.sock"
)

// version is set by the build.
var version = "dev"

// machine has the settings that do not come from the database. Domains share
// the two ports, so they are not configurable.
func machine() config.State {
	return config.State{HTTPPort: 80, HTTPSPort: 443, IPv6: apply.HasIPv6()}
}

const letsEncrypt = "https://acme-v02.api.letsencrypt.org/directory"

func main() {
	log.SetFlags(0)
	log.SetPrefix("hapm: ")
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	p := &apply.Pipeline{Dir: "/data/haproxy", HAProxy: "haproxy", MasterSocket: masterSocket, StatsSocket: statsSocket}
	var command string
	if len(os.Args) == 2 || len(os.Args) == 3 && os.Args[1] == "reset-password" {
		command = os.Args[1]
	}
	var err error
	switch command {
	case "init":
		err = p.Init(ctx, machine())
	case "serve":
		err = serve(ctx, p)
	case "reset-password":
		err = resetPassword(ctx, strings.Join(os.Args[2:], ""))
	default:
		err = errors.New("usage: hapm init|serve|reset-password [user name]")
	}
	if err != nil {
		log.Fatal(err)
	}
}

func serve(ctx context.Context, p *apply.Pipeline) error {
	if done, err := store.FinishRestore(dataDir); err != nil {
		return fmt.Errorf("cannot finish restoring a backup: %w", err)
	} else if done {
		log.Print("backup restored")
	}
	db, err := store.Open(ctx, database, machine())
	if err != nil {
		return err
	}
	defer db.Close()
	if err := waitForHAProxy(ctx, p); err != nil {
		return err
	}
	state, err := db.State(ctx)
	if err != nil {
		return err
	}
	// A rejected config is not fatal: HAProxy keeps running the previous one.
	if err := p.Apply(ctx, state, func() error { return nil }); err != nil {
		log.Printf("cannot apply the config: %v", err)
	} else {
		log.Print("config applied")
	}

	certificates := acme.New(db, p.Apply, cmp.Or(os.Getenv("HAPM_ACME_DIRECTORY"), letsEncrypt))
	certificates.DNSServers = strings.Fields(strings.ReplaceAll(os.Getenv("HAPM_DNS_SERVERS"), ",", " "))
	stopChallenges, err := serveChallenges(certificates)
	if err != nil {
		return err
	}
	defer stopChallenges()
	var worker sync.WaitGroup
	defer worker.Wait() // it may be installing a certificate
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	worker.Go(func() { certificates.Run(ctx) })
	recorder := &traffic.Recorder{Read: p.Traffic}
	worker.Go(func() { recorder.Run(ctx) })

	server := &api.Server{Store: db, Pipeline: p, UI: web.Files(), Certificates: certificates,
		Traffic: recorder, MetricsToken: os.Getenv("HAPM_METRICS_TOKEN"), Restart: stop, Version: version}
	if done, err := db.HasUsers(ctx); err != nil {
		return err
	} else if !done {
		server.SetupToken = rand.Text()
		log.Printf("setup token: %s", server.SetupToken)
	}

	srv := &http.Server{
		Addr:              cmp.Or(os.Getenv("HAPM_ADMIN_ADDR"), ":81"),
		Handler:           server.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
	}
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		<-ctx.Done()
		// Let a running change finish. A reload can take a few seconds.
		wait, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(wait)
	}()
	log.Printf("admin UI on %s", srv.Addr)
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	<-stopped
	return nil
}

// serveChallenges answers Let's Encrypt on two sockets that HAProxy connects to.
func serveChallenges(m *acme.Manager) (stop func(), err error) {
	l, err := listen(acmeSocket)
	if err != nil {
		return nil, err
	}
	tls, err := listen(acmeTLS)
	if err != nil {
		l.Close()
		return nil, err
	}
	srv := &http.Server{Handler: m, ReadTimeout: 10 * time.Second}
	go srv.Serve(l)
	go m.ServeTLS(tls)
	return func() { srv.Close(); tls.Close() }, nil
}

func listen(socket string) (net.Listener, error) {
	if err := os.Remove(socket); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	return net.Listen("unix", socket)
}

func resetPassword(ctx context.Context, name string) error {
	db, err := store.Open(ctx, database, machine())
	if err != nil {
		return err
	}
	defer db.Close()
	username, password, err := db.ResetPassword(ctx, name)
	if errors.Is(err, store.ErrNotFound) {
		return errors.New("there is no such user; if you have not set up HAPM yet, use the setup token from the log")
	} else if err != nil {
		return err
	}
	fmt.Printf("user name: %s\nnew password: %s\n", username, password)
	return nil
}

// waitForHAProxy waits until a worker answers. The master takes commands before
// that, but never answers a reload that arrives while it starts its first worker.
func waitForHAProxy(ctx context.Context, p *apply.Pipeline) error {
	for range 200 {
		if _, err := p.Status(ctx); err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	return errors.New("haproxy did not start within 20 seconds")
}
