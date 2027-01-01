// Command uidemo serves the prototype of the Download and Settings sections
// with fake data: the real pages, templates and script of internal/web, fed
// by a simulated torrent client. It opens no engine, no database and no
// file: nothing it shows is real and nothing is kept. The Host and Origin
// checks are those of the real server.
//
//	go run ./cmd/uidemo -addr :8790
//	go run ./cmd/uidemo -primo   (the page of the first start)
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/view"
	"github.com/manuwazhere/eminenza/internal/web"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "uidemo:", err)
		os.Exit(1)
	}
}

// fakeInterfaces are the network interfaces the prototype pretends to see:
// the choices of TORRENT_BIND.
func fakeInterfaces() []view.NetInterface {
	return []view.NetInterface{
		{Name: "lo", IPv4: "127.0.0.1", Up: true, Loopback: true},
		{Name: "eth0", IPv4: "192.168.50.108", Up: true},
		{Name: "wg0", IPv4: "10.161.72.9", Up: true},
	}
}

// fakeEnv is the environment the prototype pretends to run with.
var fakeEnv = map[string]string{
	"DOWNLOADER":           "embedded",
	"DOWNLOAD_DIR":         "/dati/download",
	"MOVIES_DIR":           "/dati/film",
	"TV_DIR":               "/dati/serie",
	"TMDB_READ_TOKEN":      "finta",
	"DATA_DIR":             "/opt/eminenza/data",
	"TORRENT_DOWNLOAD_KIB": "40000",
	"TORRENT_MAX_ACTIVE":   "4",
	"TORRENT_MAX_CONNS":    "200",
}

// demoHandler is the prototype, or the page of the first start (primo).
func demoHandler(env config.Config, primo bool, log *slog.Logger) (http.Handler, error) {
	if primo {
		srv, err := web.NewFirstRun(web.Options{Config: config.Config{UITheme: env.UITheme}, FirstRun: newFakeSetup(true), Restart: noRestart{}, Log: log})
		if err != nil {
			return nil, err
		}
		return srv.FirstRunHandler(), nil
	}
	sim := newSim(time.Now(), env)
	srv, err := web.NewDemo(web.Options{Config: env, Downloads: sim, Settings: sim, Getenv: func(k string) string { return fakeEnv[k] }, Interfaces: fakeInterfaces, FirstRun: newFakeSetup(false), Log: log})
	if err != nil {
		return nil, err
	}
	return srv.DemoHandler(func(mux *http.ServeMux) {
		mux.HandleFunc("POST /demo/guasto", func(w http.ResponseWriter, r *http.Request) {
			sim.failFor(15 * time.Second)
			w.WriteHeader(http.StatusNoContent)
		})
	}), nil
}

func run() error {
	addr := flag.String("addr", ":8790", "address to listen at")
	primo := flag.Bool("primo", false, "the page of the first start instead, with fake folders")
	flag.Parse()
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	getenv := func(k string) string { return fakeEnv[k] }
	env, err := config.Load(getenv)
	if err != nil {
		return fmt.Errorf("fake configuration: %w", err)
	}
	h, err := demoHandler(env, *primo, log)
	if err != nil {
		return err
	}
	hs := &http.Server{Addr: *addr, Handler: h, ReadHeaderTimeout: 10 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		hs.Shutdown(sctx)
	}()
	log.Info("uidemo: fake data only", "addr", *addr)
	if err := hs.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
