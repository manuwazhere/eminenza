package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"
)

const (
	// shutdownWait is how long the server lets the requests in progress
	// finish when it shuts down; then their context is canceled.
	shutdownWait = 10 * time.Second
	// readWait is the time to read a whole request, body included: the
	// largest is the upload of a .torrent file (5 MB at most).
	readWait = time.Minute
	// writeWait is the time a request has from the end of its headers to the
	// end of its answer. The slowest pages are a confirmation, which may send
	// a torrent and wait for qBittorrent (90 s at most), and a deletion.
	writeWait = 2 * time.Minute
	// idleWait is how long a kept-alive connection waits for its next request.
	idleWait = 2 * time.Minute
)

// newHTTPServer is the server of the interface, with every timeout set: a
// slow client cannot hold a connection for ever. The handlers' context is
// base.
func newHTTPServer(h http.Handler, base context.Context) *http.Server {
	return &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       readWait,
		WriteTimeout:      writeWait,
		IdleTimeout:       idleWait,
		BaseContext:       func(net.Listener) context.Context { return base },
	}
}

// inflight counts the handlers running.
type inflight struct {
	mu   sync.Mutex
	n    int
	idle chan struct{} // closed when n goes back to 0; nil while it is 0
}

func (f *inflight) track(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		if f.n == 0 {
			f.idle = make(chan struct{})
		}
		f.n++
		f.mu.Unlock()
		defer func() {
			f.mu.Lock()
			if f.n--; f.n == 0 {
				close(f.idle)
				f.idle = nil
			}
			f.mu.Unlock()
		}()
		h.ServeHTTP(w, r)
	})
}

// wait returns once no handler is running.
func (f *inflight) wait(logger *slog.Logger) {
	for {
		f.mu.Lock()
		n, idle := f.n, f.idle
		f.mu.Unlock()
		if n == 0 {
			return
		}
		select {
		case <-idle:
		case <-time.After(10 * time.Second):
			logger.Warn("waiting for requests still running before closing the database", "requests", n)
		}
	}
}

// serveHTTP serves h on ln until ctx is done, then shuts the server down:
// the requests in progress have wait to finish, then their context is
// canceled and their connections closed. It returns only once every handler
// has returned, so that what they use (the database) is closed after them.
func serveHTTP(ctx context.Context, ln net.Listener, h http.Handler, wait time.Duration, logger *slog.Logger) error {
	base, cancelBase := context.WithCancel(context.Background())
	defer cancelBase()
	var running inflight
	srv := newHTTPServer(running.track(h), base)
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()

	select {
	case err := <-errc:
		running.wait(logger)
		return fmt.Errorf("http server: %w", err)
	case <-ctx.Done():
	}

	logger.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	serr := srv.Shutdown(shutdownCtx)
	if serr != nil {
		logger.Warn("requests still running at shutdown: canceling them", "after", wait)
		cancelBase()
		srv.Close()
	}
	running.wait(logger)
	if err := <-errc; err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("http server: %w", err)
	}
	if serr != nil && !errors.Is(serr, context.DeadlineExceeded) {
		return fmt.Errorf("http server shutdown: %w", serr)
	}
	return nil
}
