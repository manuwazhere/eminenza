package web

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// realTitleEnv is the web with the real service that links torrents (and its
// own TMDB fake), over a downloader that holds the given torrents: the form of
// a title with no request goes through the plan and the confirmation as the
// browser sends it.
func realTitleEnv(t *testing.T, client *cancelClient) *env {
	t.Helper()
	return newEnvWith(t, func(o *Options) {
		o.Adopter = &requests.Service{Store: o.Store, TMDB: o.TMDB, Torrents: client, SavePath: "/downloads", Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
		o.Canceller = nil
	})
}

var reFormAction = regexp.MustCompile(`<form[^>]*class="reqform torrentform"[^>]*action="([^"]+)"`)

// torrentFormOf reads the address the form of a torrent posts to, from the page.
func torrentFormOf(t *testing.T, page string) string {
	t.Helper()
	m := reFormAction.FindStringSubmatch(page)
	if m == nil {
		t.Fatalf("no form of a torrent in:\n%s", page)
	}
	return "/" + m[1]
}

func TestTorrentForAMovieWithNoRequestIsMadeOnlyByTheConfirmation(t *testing.T) {
	client := &cancelClient{torrents: map[string]download.Torrent{}}
	client.put(hash40("a"), "Il.Nome.Della.Rosa.1986.1080p.ITA-GRP", download.StateActive, .3)
	e := realTitleEnv(t, client)
	ctx := context.Background()

	page := body(e.get("/titolo/movie/192/torrent"))
	mustContain(t, e.get("/titolo/movie/192/torrent"), `name="hash"`)
	action := torrentFormOf(t, page)
	w := e.post(action, url.Values{"hash": {hash40("a")}})
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Verrà creata la richiesta per", "Il nome della rosa (1986)", "Nuova richiesta")
	if requestCount(t, e.st) != 0 {
		t.Fatal("the plan made a request")
	}

	// The form of the plan posts under the title, and Annulla goes back to it.
	confirm, form := formWithAction(t, body(w), "/collega/conferma")
	if confirm != "/titolo/movie/192/collega/conferma" {
		t.Errorf("the confirmation posts to %q", confirm)
	}
	mustContain(t, w, `href="titolo/movie/192"`)
	// Cancelling is not sending the form: still no request, and the page of the title is the same.
	mustStatus(t, e.get("/titolo/movie/192"), http.StatusOK)
	if requestCount(t, e.st) != 0 {
		t.Fatal("a plan not confirmed left a request")
	}

	w = e.post(confirm, form)
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Torrent collegato", `href="titolo/movie/192"`)
	r, err := e.st.RequestByTMDB(ctx, "movie", 192)
	if err != nil {
		t.Fatalf("the confirmation made no request: %v", err)
	}
	gs, _ := e.st.Grabs(ctx, r.ID)
	if len(gs) != 1 || gs[0].InfoHash != hash40("a") {
		t.Errorf("grabs = %+v", gs)
	}
	// The plan is used up.
	mustStatus(t, e.post(confirm, form), http.StatusGone)
	if requestCount(t, e.st) != 1 {
		t.Errorf("%d requests", requestCount(t, e.st))
	}
}

func TestTorrentForAShowWithNoRequestIsMadeOnlyByTheConfirmation(t *testing.T) {
	client := &cancelClient{torrents: map[string]download.Torrent{}}
	client.put(hash40("b"), "Chernobyl.S02.ITA.1080p-GRP", download.StateActive, .2)
	e := realTitleEnv(t, client)
	ctx := context.Background()

	page := body(e.get("/titolo/tv/87108/torrent"))
	mustContain(t, e.get("/titolo/tv/87108/torrent"), `value="nome" checked`)
	action := torrentFormOf(t, page)
	// What the browser sends: the hash, «Leggilo dal nome» and the season of the select.
	w := e.post(action, url.Values{"hash": {hash40("b")}, "tipo": {"nome"}, "stagione": {"2"}})
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Verrà creata la richiesta per", "Chernobyl (2019)")
	if requestCount(t, e.st) != 0 {
		t.Fatal("the plan made a request")
	}
	confirm, form := formWithAction(t, body(w), "/collega/conferma")
	if confirm != "/titolo/tv/87108/collega/conferma" {
		t.Errorf("the confirmation posts to %q", confirm)
	}
	mustStatus(t, e.post(confirm, form), http.StatusOK)
	r, err := e.st.RequestByTMDB(ctx, "tv", 87108)
	if err != nil {
		t.Fatalf("the confirmation made no request: %v", err)
	}
	items, _ := e.st.Items(ctx, r.ID)
	if len(items) != 1 || items[0].Season != 2 || items[0].State != store.StateSent {
		t.Errorf("items = %+v, want season 2 sent", items)
	}
	gs, _ := e.st.Grabs(ctx, r.ID)
	if len(gs) != 1 || gs[0].Season != 2 {
		t.Errorf("grabs = %+v", gs)
	}
}

// A request made between the plan and the confirmation: nothing is written,
// and the page says the situation changed.
func TestTorrentForATitleThatGotARequestAfterThePlan(t *testing.T) {
	client := &cancelClient{torrents: map[string]download.Torrent{}}
	client.put(hash40("a"), "Il.Nome.Della.Rosa.1986.1080p.ITA-GRP", download.StateActive, .3)
	e := realTitleEnv(t, client)
	ctx := context.Background()
	w := e.post("/titolo/movie/192/torrent", url.Values{"hash": {hash40("a")}})
	mustStatus(t, w, http.StatusOK)
	confirm, form := formWithAction(t, body(w), "/collega/conferma")
	r := e.addMovie() // the request is made meanwhile, from another page
	w = e.post(confirm, form)
	mustStatus(t, w, http.StatusConflict)
	mustContain(t, w, "la situazione è cambiata")
	if gs, _ := e.st.Grabs(ctx, r.ID); len(gs) != 0 {
		t.Errorf("grabs = %+v, want none", gs)
	}
	if requestCount(t, e.st) != 1 {
		t.Errorf("%d requests, want the one made meanwhile", requestCount(t, e.st))
	}
}
