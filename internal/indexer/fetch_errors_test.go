package indexer

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/svcerr"
)

// The download of a .torrent says why it failed in a way the interface can
// tell in Italian (view.FetchMessage): the status of Prowlarr's answer, its
// timeout, Prowlarr not answering at all. Before, a status was only a string
// and a refused connection a bare error: «Errore imprevisto».
func TestDownloadErrorsHaveTheirKind(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/500":
			w.WriteHeader(http.StatusInternalServerError)
		case "/slow":
			<-r.Context().Done()
		}
	}))
	defer srv.Close()
	p, err := NewProwlarr(ProwlarrOptions{URL: srv.URL, APIKey: apiKey, Prefer: PreferTorrent, RequestTimeout: 200 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	_, err = p.Download(ctx, Release{Title: "x", DownloadURL: srv.URL + "/500"})
	var se *StatusError
	if !errors.As(err, &se) || se.Code != 500 || err.Error() != `download "x": download torrent: unexpected status 500` {
		t.Errorf("status: %v", err)
	}

	_, err = p.Download(ctx, Release{Title: "x", DownloadURL: srv.URL + "/slow"})
	var te *TimeoutError
	if !errors.As(err, &te) || te.Limit != 200*time.Millisecond {
		t.Errorf("timeout: %v", err)
	}
	if _, isSvc := svcerr.Message(err); isSvc {
		t.Errorf("a timeout is the indexer's, not Prowlarr down: %v", err)
	}

	// Prowlarr off: nothing listens on the port.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	off, err := NewProwlarr(ProwlarrOptions{URL: "http://" + addr, APIKey: apiKey, Prefer: PreferTorrent})
	if err != nil {
		t.Fatal(err)
	}
	_, err = off.Download(ctx, Release{Title: "x", DownloadURL: "http://" + addr + "/t"})
	if msg, isSvc := svcerr.Message(err); !isSvc || msg != "Prowlarr non risponde: riprova più tardi." {
		t.Errorf("Prowlarr off: %v (%q)", err, msg)
	}
}
