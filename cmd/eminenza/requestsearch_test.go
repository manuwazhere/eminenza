package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/app"
	"github.com/manuwazhere/eminenza/internal/qbt"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// searchSetup prepares a movie request with an automatic-search row, the
// fakes of qBittorrent, TMDB and Prowlarr, and returns the row and the saved
// releases to compare after a search.
type searchEnv struct {
	tmdbUp, prowlarrUp *bool
	id                 int64
	row                store.Schedule
	onSearch           *func() // when set, runs once while Prowlarr answers a search
}

func searchSetup(t *testing.T, indexersFail bool) *searchEnv {
	t.Helper()
	_, _ = adoptSetup(t) // DATA_DIR, fake qBittorrent, request 1 (movie 192)
	e := &searchEnv{tmdbUp: new(bool), prowlarrUp: new(bool), onSearch: new(func())}
	*e.tmdbUp, *e.prowlarrUp = true, true

	tm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !*e.tmdbUp {
			http.Error(w, "boom", http.StatusBadGateway)
			return
		}
		w.Write([]byte(`{"id":192,"title":"Il nome della rosa","original_title":"The Name of the Rose","original_language":"en","release_date":"1986-09-24","runtime":131,"overview":"x"}`))
	}))
	t.Cleanup(tm.Close)
	tmdbBaseURL = tm.URL
	t.Cleanup(func() { tmdbBaseURL = "" })
	t.Setenv("TMDB_READ_TOKEN", "SECRET-TOKEN")

	px := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case !*e.prowlarrUp:
			http.Error(w, "boom "+r.URL.RawQuery, http.StatusInternalServerError)
		case r.URL.Path == "/api/v1/indexer":
			w.Write([]byte(`[{"id": 7, "name": "tracker", "enable": true, "protocol": "torrent"}]`))
		case indexersFail:
			http.Error(w, "boom", http.StatusInternalServerError)
		case r.URL.Query().Get("t") == "caps":
			w.Write([]byte(`<caps><searching><search available="yes" supportedParams="q"/><movie-search available="yes" supportedParams="q,imdbid"/></searching></caps>`))
		default:
			if on := *e.onSearch; on != nil {
				*e.onSearch = nil
				on()
			}
			w.Write([]byte(`<rss><channel></channel></rss>`))
		}
	}))
	t.Cleanup(px.Close)
	t.Setenv("PROWLARR_URL", px.URL)
	t.Setenv("PROWLARR_API_KEY", "SECRET-KEY")

	st := e.open(t)
	defer st.Close()
	now := time.Now().Truncate(time.Second)
	e.id = 1
	if err := st.SaveSchedule(context.Background(), store.Schedule{
		RequestID: 1, AirAt: now.AddDate(-1, 0, 0), AnchorAt: now.Add(-48 * time.Hour), LastAt: now.Add(-24 * time.Hour), NextAt: now.Add(6 * time.Hour),
		Attempts: 1, State: store.ScheduleActive, LastResult: "none",
	}); err != nil {
		t.Fatal(err)
	}
	e.row = e.schedule(t)
	return e
}

func (e *searchEnv) open(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(os.Getenv("DATA_DIR"), "eminenza.db"))
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func (e *searchEnv) schedule(t *testing.T) store.Schedule {
	t.Helper()
	st := e.open(t)
	defer st.Close()
	row, err := st.Schedule(context.Background(), e.id, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	return row
}

func (e *searchEnv) found(t *testing.T) int {
	t.Helper()
	st := e.open(t)
	defer st.Close()
	f, err := st.Found(context.Background(), e.id, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	return len(f)
}

// A search by hand that could not be done changes nothing: not the row of the
// automatic search, not the saved releases. The person reads a sentence in
// Italian, not a URL, and never "niente da cercare".
func TestRequestSearchNotDone(t *testing.T) {
	for _, c := range []struct {
		name         string
		indexersFail bool
		breakIt      func(e *searchEnv)
		want         string
	}{
		{"TMDB down", false, func(e *searchEnv) { *e.tmdbUp = false }, "TMDB non risponde: riprova più tardi."},
		{"Prowlarr down", false, func(e *searchEnv) { *e.prowlarrUp = false }, "Prowlarr non risponde: riprova più tardi."},
		{"every indexer failed", true, func(*searchEnv) {}, "Prowlarr non risponde: riprova più tardi."},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := searchSetup(t, c.indexersFail)
			c.breakIt(e)
			var out, errOut bytes.Buffer
			err := runRequest([]string{"search", "1"}, &out, &errOut)
			if err == nil {
				t.Fatalf("no error:\n%s", out.String())
			}
			if got := userError(err); got != c.want {
				t.Errorf("message = %q, want %q", got, c.want)
			}
			for _, bad := range []string{"http", "SECRET", "proxyconnect", "niente da cercare"} {
				if strings.Contains(userError(err), bad) || strings.Contains(out.String(), bad) {
					t.Errorf("%q shown to the user: %q / %q", bad, userError(err), out.String())
				}
			}
			if after := e.schedule(t); after != e.row {
				t.Errorf("the row changed:\nbefore %+v\nafter  %+v", e.row, after)
			}
			if n := e.found(t); n != 0 {
				t.Errorf("%d releases saved", n)
			}
		})
	}
}

// A search that was done, even one that found nothing, starts the automatic
// ones over.
func TestRequestSearchDoneRestarts(t *testing.T) {
	e := searchSetup(t, false)
	var out, errOut bytes.Buffer
	if err := runRequest([]string{"search", "1"}, &out, &errOut); err != nil {
		t.Fatalf("%v\n%s", err, errOut.String())
	}
	after := e.schedule(t)
	if after.Attempts != 0 || after.LastResult != "manual" || !after.NextAt.After(e.row.LastAt) {
		t.Errorf("the row was not restarted: %+v", after)
	}
}

// "niente da cercare" is said only when it is true.
func TestPrintResultNothingToSearch(t *testing.T) {
	for _, c := range []struct {
		ok   bool
		want bool
	}{{true, true}, {false, false}} {
		var b bytes.Buffer
		printResult(&b, requests.Result{Request: store.Request{ID: 1, Kind: "movie", Title: "Film"}}, false, c.ok)
		if got := strings.Contains(b.String(), "niente da cercare"); got != c.want {
			t.Errorf("ok=%v: %q", c.ok, b.String())
		}
	}
}

// Errors of the services are sentences in Italian: no URL, no token, no key.
func TestUserError(t *testing.T) {
	dead := httptest.NewServer(nil)
	deadURL := dead.URL
	dead.Close()
	rejecting := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "no", http.StatusUnauthorized) }))
	defer rejecting.Close()

	tm := func(base, token string) error {
		tc, err := tmdb.New(tmdb.Options{Token: token, BaseURL: base})
		if err != nil {
			t.Fatal(err)
		}
		_, err = tc.Movie(context.Background(), 1)
		return err
	}
	qb := func(base string) error {
		qc, err := qbt.New(qbt.Options{URL: base, Category: "eminenza"})
		if err != nil {
			t.Fatal(err)
		}
		_, err = qc.List(context.Background())
		return err
	}
	for _, c := range []struct {
		name string
		err  error
		want string
	}{
		{"TMDB unreachable", tm(deadURL, "SECRET-TOKEN"), "TMDB non risponde: riprova più tardi."},
		{"TMDB rejects the token", tm(rejecting.URL, "SECRET-TOKEN"), "TMDB rifiuta il token: TMDB_READ_TOKEN non è valido o è scaduto."},
		{"TMDB without token", tm(deadURL, ""), "TMDB_READ_TOKEN non è impostato."},
		{"qBittorrent unreachable", qb(deadURL), "qBittorrent non risponde: riprova più tardi."},
		{"wrapped", fmt.Errorf("season 1: %w", tm(deadURL, "SECRET-TOKEN")), "TMDB non risponde: riprova più tardi."},
		{"not a service", errors.New("richiesta 5 non trovata"), "richiesta 5 non trovata"},
	} {
		got := userError(c.err)
		if got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
		if strings.Contains(got, "SECRET") || strings.Contains(got, "127.0.0.1") {
			t.Errorf("%s: %q", c.name, got)
		}
	}
}

// request delete on the command line while request search runs is refused
// (the lock of DATA_DIR, app.LockCommand): the request stays. The request
// deleted meanwhile by another process (here a second Store) is found gone
// by the search when it ends, which says so in a line, without an error.
// With the exclusive lock that branch is reached for real only inside serve
// («Elimina» on the page during a search: TestDeleteStopsASearchOfTheRequest
// in internal/requests); here it stays covered as a defence.
func TestRequestDeletedByAnotherProcessDuringASearch(t *testing.T) {
	e := searchSetup(t, false)
	var delOut, delErr bytes.Buffer
	var delErrV, stayErr, goneErr error
	*e.onSearch = func() {
		delErrV = runRequest([]string{"delete", "-yes", "-db-only", "1"}, &delOut, &delErr)
		st, err := store.Open(filepath.Join(os.Getenv("DATA_DIR"), "eminenza.db"))
		if err != nil {
			goneErr = err
			return
		}
		defer st.Close()
		_, stayErr = st.Request(context.Background(), 1)
		goneErr = st.DeleteRequest(context.Background(), 1)
	}
	var out, errOut bytes.Buffer
	if err := runRequest([]string{"search", "1"}, &out, &errOut); err != nil {
		t.Fatalf("search: %v\n%s", err, errOut.String())
	}
	if !errors.Is(delErrV, app.ErrServeRunning) || !strings.Contains(delErrV.Error(), "in uso dal servizio (serve) o da un altro comando") ||
		strings.Contains(delOut.String(), "eliminata") {
		t.Fatalf("delete during the search: %v\n%s%s; want refused", delErrV, delOut.String(), delErr.String())
	}
	if stayErr != nil {
		t.Errorf("the request after the refused delete: %v", stayErr)
	}
	if goneErr != nil {
		t.Fatalf("delete from another process: %v", goneErr)
	}
	if !strings.Contains(out.String(), "Ricerca interrotta: la richiesta 1 è stata eliminata nel frattempo.") {
		t.Errorf("search output:\n%s", out.String())
	}
	if strings.Contains(out.String(), "niente da cercare") {
		t.Errorf("says there was nothing to search:\n%s", out.String())
	}
}
