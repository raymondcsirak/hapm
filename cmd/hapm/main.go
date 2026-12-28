// Command hapm manages an HAProxy instance.
//
//	hapm init             write a first config if there is none
//	hapm serve            apply the saved state and serve the admin UI
//	hapm reset-password   set a random password and print it
package main

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/raymondcsirak/hapm/internal/api"
	"github.com/raymondcsirak/hapm/internal/apply"
	"github.com/raymondcsirak/hapm/internal/config"
	"github.com/raymondcsirak/hapm/internal/store"
	"github.com/raymondcsirak/hapm/web"
)

const (
	database     = "/data/hapm.db"
	masterSocket = "/run/hapm/master.sock"
	statsSocket  = "/run/hapm/haproxy.sock"
)

// The port for proxy hosts. Domains share it, so it is not configurable.
const httpPort = 80

func main() {
	log.SetFlags(0)
	log.SetPrefix("hapm: ")
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	p := &apply.Pipeline{Dir: "/data/haproxy", HAProxy: "haproxy", MasterSocket: masterSocket, StatsSocket: statsSocket}
	var command string
	if len(os.Args) == 2 {
		command = os.Args[1]
	}
	var err error
	switch command {
	case "init":
		err = p.Init(ctx, config.State{HTTPPort: httpPort})
	case "serve":
		err = serve(ctx, p)
	case "reset-password":
		err = resetPassword(ctx)
	default:
		err = errors.New("usage: hapm init|serve|reset-password")
	}
	if err != nil {
		log.Fatal(err)
	}
}

func serve(ctx context.Context, p *apply.Pipeline) error {
	db, err := store.Open(ctx, database, httpPort)
	if err != nil {
		return err
	}
	defer db.Close()
	if err := waitForMaster(ctx); err != nil {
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

	server := &api.Server{Store: db, Pipeline: p, UI: web.Files()}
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

func resetPassword(ctx context.Context) error {
	db, err := store.Open(ctx, database, httpPort)
	if err != nil {
		return err
	}
	defer db.Close()
	username, password, err := db.ResetPassword(ctx)
	if errors.Is(err, store.ErrNotFound) {
		return errors.New("there is no user yet; use the setup token from the log")
	} else if err != nil {
		return err
	}
	fmt.Printf("user name: %s\nnew password: %s\n", username, password)
	return nil
}

func waitForMaster(ctx context.Context) error {
	for range 100 {
		conn, err := net.Dial("unix", masterSocket)
		if err == nil {
			return conn.Close()
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
	return errors.New("haproxy did not start within 20 seconds")
}
