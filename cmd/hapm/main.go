// Command hapm manages an HAProxy instance.
//
//	hapm init    write a first config if there is none
//	hapm serve   apply the wanted state and serve the admin API
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/raymondcsirak/hapm/internal/apply"
	"github.com/raymondcsirak/hapm/internal/config"
)

const masterSocket = "/run/hapm/master.sock"

// wanted is hard-coded until the database arrives in M1.
var wanted = config.State{HTTPPort: 80, Hosts: []config.ProxyHost{{
	ID:        1,
	Domains:   []string{"demo.localhost"},
	Upstreams: []config.Upstream{{Address: "demo", Port: 80}},
}}}

func main() {
	log.SetFlags(0)
	log.SetPrefix("hapm: ")
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	p := &apply.Pipeline{Dir: "/data/haproxy", HAProxy: "haproxy", MasterSocket: masterSocket}
	var command string
	if len(os.Args) == 2 {
		command = os.Args[1]
	}
	var err error
	switch command {
	case "init":
		err = p.Init(ctx, config.State{HTTPPort: 80})
	case "serve":
		err = serve(ctx, p)
	default:
		err = errors.New("usage: hapm init|serve")
	}
	if err != nil {
		log.Fatal(err)
	}
}

func serve(ctx context.Context, p *apply.Pipeline) error {
	if err := waitForMaster(ctx); err != nil {
		return err
	}
	// A rejected config is not fatal: HAProxy keeps running the previous one.
	if err := p.Apply(ctx, wanted, func() error { return nil }); err != nil {
		log.Printf("cannot apply the config: %v", err)
	} else {
		log.Print("config applied")
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintln(w, "ok")
	})
	srv := &http.Server{Addr: ":81", Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		srv.Close()
	}()
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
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
