package main

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

// Shutting down cancels the context of the requests in progress and waits
// for their handlers to return: serveHTTP returns, and the database it uses
// is closed, only after them.
func TestShutdownCancelsHandlersAndWaitsForThem(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	entered := make(chan struct{})
	var returned atomic.Bool
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		<-r.Context().Done() // a search, a wait on a lock...
		time.Sleep(100 * time.Millisecond)
		returned.Store(true)
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- serveHTTP(ctx, ln, h, 200*time.Millisecond, slog.New(slog.NewTextHandler(io.Discard, nil)))
	}()
	client := &http.Client{Timeout: 3 * time.Second}
	go client.Get("http://" + ln.Addr().String() + "/")
	<-entered
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("serveHTTP did not return")
	}
	if !returned.Load() {
		t.Error("serveHTTP returned while a handler was still running: the database would be closed under it")
	}
}

// Every timeout of the server is set: a client that sends slowly, or keeps a
// connection open, does not hold a goroutine for ever.
func TestHTTPServerTimeouts(t *testing.T) {
	srv := newHTTPServer(http.NotFoundHandler(), context.Background())
	// The values: 10 s for the headers, a minute for the
	// whole request (a .torrent of 5 MB), two minutes for the answer (the
	// confirmation of an adoption waits up to 90 s), two for an idle
	// connection.
	for _, c := range []struct {
		name      string
		got, want time.Duration
	}{
		{"header", srv.ReadHeaderTimeout, 10 * time.Second},
		{"read", srv.ReadTimeout, time.Minute},
		{"write", srv.WriteTimeout, 2 * time.Minute},
		{"idle", srv.IdleTimeout, 2 * time.Minute},
	} {
		if c.got != c.want {
			t.Errorf("%s timeout = %s, want %s", c.name, c.got, c.want)
		}
	}
	if srv.BaseContext == nil {
		t.Error("no base context: shutting down cannot cancel the handlers")
	}
}
