package web

import (
	"context"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/search"
	"github.com/manuwazhere/eminenza/internal/store"
)

// packHash is the hash of the magnet of the pack.
var packHash = strings.Repeat("5e", 20)

var reSeriesForm = regexp.MustCompile(`(?s)<form class="serie"([^>]*)>(.*?)</form>`)

// seriesFormsIn are the forms of «Prendi la serie completa» in markup, as
// the browser would send them from the page at path.
func seriesFormsIn(markup, path, page string) []sentForm {
	return failedFormsIn(reSeriesForm.ReplaceAllString(markup, `<form class="fallito"$1>$2</form>`), path, page)
}

// seriesClient is the fake downloader that takes what is sent.
type seriesClient struct {
	*cancelClient
	mu    sync.Mutex
	added []download.AddOptions
}

func (c *seriesClient) Add(_ context.Context, o download.AddOptions) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.added = append(c.added, o)
	return nil
}

// magnetIndexer gives the magnet of hash for any release.
type magnetIndexer struct{ hash string }

func (magnetIndexer) Name() string { return "finto" }
func (magnetIndexer) Search(context.Context, indexer.Query) ([]indexer.Release, []indexer.Status, error) {
	return nil, nil, nil
}
func (m magnetIndexer) Download(context.Context, indexer.Release) (indexer.Payload, error) {
	return indexer.Payload{Magnet: "magnet:?xt=urn:btih:" + m.hash + "&dn=Chernobyl"}, nil
}

// A pack of both seasons that the search left out for a request of season
// 1 has «Prendi la serie completa» in the place of «Accetta comunque»: the
// form of the row leads to the plan, and its confirmation sends the torrent
// once, with a grab for each season and season 2 added.
func TestSeriesFromTheListOfTheReleases(t *testing.T) {
	client := &seriesClient{cancelClient: &cancelClient{torrents: map[string]download.Torrent{}}}
	e := newEnvWith(t, func(o *Options) {
		o.Adopter = &requests.Service{Store: o.Store, TMDB: o.TMDB, Torrents: client, Indexer: magnetIndexer{packHash}, SavePath: "/downloads",
			Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	})
	r := e.addShow()
	ctx := context.Background()
	const pack = "Chernobyl.S01-S02.ITA.1080p-GRP"
	if err := e.st.ReplaceFound(ctx, r.ID, 1, 0, []store.FoundRelease{
		{ReleaseID: "serie", Status: store.FoundFiltered, Title: pack, Reason: "serie completa · S01-S02 · 8 puntate: la stagione 2 non è nella richiesta o ha già qualcosa", ReasonCode: string(search.CodePackTaken), FoundAt: e.now},
		{ReleaseID: "altra", Status: store.FoundRejected, Title: "Chernobyl.S01.ENG.1080p-GRP", Reason: "non italiana", FoundAt: e.now},
	}); err != nil {
		t.Fatal(err)
	}
	listPath := fmt.Sprintf("/richieste/%d/release?stagione=1&episodio=0", r.ID)
	list := body(e.get(listPath))
	cell := releaseCell(t, list, pack)
	if strings.Contains(cell, "Accetta comunque") {
		t.Errorf("the pack still has «Accetta comunque»: %q", cell)
	}
	if f := formsIn(releaseCell(t, list, "Chernobyl.S01.ENG.1080p-GRP"), listPath, list); len(f) != 1 || f[0].label != "Accetta comunque" {
		t.Errorf("another release refused = %+v", f)
	}
	forms := seriesFormsIn(cell, listPath, list)
	if len(forms) != 1 || forms[0].label != "Prendi la serie completa" || forms[0].action != fmt.Sprintf("/richieste/%d/release/serie", r.ID) ||
		forms[0].values.Get("release") != "serie" || forms[0].values.Get("stagione") != "1" ||
		formAttr(forms[0].attrs, "action") != formAttr(forms[0].attrs, "hx-post") || formAttr(forms[0].attrs, "hx-target") != "body" {
		t.Fatalf("forms = %+v", forms)
	}
	w := e.post(forms[0].action, forms[0].values)
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Prendere la serie completa?", "stagione 1, 5 puntate su TMDB: va con questo torrent",
		"stagione 2, 3 puntate su TMDB: si aggiunge alla richiesta e va con questo torrent", "si invia ai download")
	if len(client.added) != 0 {
		t.Fatal("the plan sent something")
	}
	if got := html.UnescapeString(confirmButton(t, body(w))); got != "Prendi la serie completa" {
		t.Errorf("confirm button = %q", got)
	}
	action, form := formOf(t, body(w))
	if action != fmt.Sprintf("/richieste/%d/release/serie/conferma", r.ID) {
		t.Errorf("confirmation to %s", action)
	}
	w = e.post(action, form)
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "stagioni aggiunte alla richiesta: 2", "torrent inviato ai download")
	if len(client.added) != 1 {
		t.Errorf("added %d torrents", len(client.added))
	}
	gs, err := e.st.Grabs(ctx, r.ID)
	if err != nil || len(gs) != 2 || gs[0].Season != 1 || gs[1].Season != 2 || gs[0].InfoHash != packHash || gs[1].InfoHash != packHash {
		t.Errorf("grabs = %+v, %v", gs, err)
	}
	mustStatus(t, e.post(action, form), http.StatusGone)
}

// «Prendi la serie completa» on the page «Risolvi…» of a failed import of a
// pack: its plan, from the button the page has, keeps the torrent there and
// adds season 2; the confirmation goes where the page says.
func TestSeriesFromAFailedImport(t *testing.T) {
	client := &cancelClient{torrents: map[string]download.Torrent{}}
	e := newEnvWith(t, func(o *Options) {
		o.Failed = &requests.Service{Store: o.Store, TMDB: o.TMDB, Torrents: client, SavePath: "/downloads", Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	})
	r := e.addShow()
	ctx := context.Background()
	g, err := e.st.AddGrab(ctx, store.Grab{RequestID: r.ID, Season: 1, ReleaseID: "pacchetto", InfoHash: hash40("p"), Title: "Chernobyl S01-S02 ITA", Method: "magnet"})
	if err != nil {
		t.Fatal(err)
	}
	g.State = store.GrabImportFailed
	if err := e.st.UpdateGrab(ctx, g); err != nil {
		t.Fatal(err)
	}
	client.put(hash40("p"), "Chernobyl S01-S02 ITA", download.StateActive, 1)
	if err := e.st.ReplaceFound(ctx, r.ID, 1, 0, []store.FoundRelease{{ReleaseID: "altra", Status: store.FoundAccepted, Title: "Chernobyl.S01.ITA.1080p-GRP", Score: 100, FoundAt: e.now}}); err != nil {
		t.Fatal(err)
	}
	listPath := fmt.Sprintf("/richieste/%d/release?stagione=1&episodio=0", r.ID)
	forms, page := waysOut(t, e, listPath, g.Title, r.ID, g.ID)
	mustContainStr(t, page, "nel torrent ci sono tutte le puntate della serie (S01-S02): aggiunge la stagione 2 alla richiesta")
	f := wayOut(t, forms, "Prendi la serie completa")
	if disabledButton(page, "Prendi la serie completa") {
		t.Error("«Prendi la serie completa» disabled")
	}
	w := e.post(f.action, f.values)
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "stagione 1, 5 puntate su TMDB: ha già questo torrent", "stagione 2, 3 puntate su TMDB: si aggiunge alla richiesta",
		"è già fra i download: niente da scaricare di nuovo", "L&#39;import non riuscito riparte con tutte le stagioni.")
	action, form := formOf(t, body(w))
	if action != fmt.Sprintf("/richieste/%d/import/conferma", r.ID) {
		t.Errorf("confirmation to %s", action)
	}
	w = e.post(action, form)
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "import rimesso in coda per tutte le stagioni")
	gs, err := e.st.Grabs(ctx, r.ID)
	if err != nil || len(gs) != 2 || gs[0].State != store.GrabCompleted || gs[1].Season != 2 || gs[1].State != store.GrabDownloading {
		t.Errorf("grabs = %+v, %v", gs, err)
	}
}

// «Prendi la serie completa» on «Risolvi…» with season 2 asked and in
// download by another torrent (G2-6c): the way is open and says it replaces
// that download, the plan lists it, and the confirmation, from the form the
// page has, gives season 2 its grab on the pack and removes the old torrent.
func TestSeriesReplacesFromAFailedImport(t *testing.T) {
	client := &cancelClient{torrents: map[string]download.Torrent{}}
	e := newEnvWith(t, func(o *Options) {
		o.Failed = &requests.Service{Store: o.Store, TMDB: o.TMDB, Torrents: client, SavePath: "/downloads", Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	})
	r := e.addShow()
	ctx := context.Background()
	if err := e.st.Tx(ctx, func(tx *store.Store) error { return tx.AddItems(ctx, r.ID, []store.Item{{Season: 2}}) }); err != nil {
		t.Fatal(err)
	}
	g, err := e.st.AddGrab(ctx, store.Grab{RequestID: r.ID, Season: 1, ReleaseID: "pacchetto", InfoHash: hash40("p"), Title: "Chernobyl S01-S02 ITA", Method: "magnet"})
	if err != nil {
		t.Fatal(err)
	}
	g.State = store.GrabImportFailed
	if err := e.st.UpdateGrab(ctx, g); err != nil {
		t.Fatal(err)
	}
	client.put(hash40("p"), "Chernobyl S01-S02 ITA", download.StateActive, 1)
	old, err := e.st.AddGrab(ctx, store.Grab{RequestID: r.ID, Season: 2, ReleaseID: "vecchia", InfoHash: hash40("o"), Title: "Chernobyl.S02.ITA.720p", Method: "magnet"})
	if err != nil {
		t.Fatal(err)
	}
	client.put(hash40("o"), "Chernobyl.S02.ITA.720p", download.StateActive, 0.3)
	if err := e.st.ReplaceFound(ctx, r.ID, 1, 0, []store.FoundRelease{{ReleaseID: "altra", Status: store.FoundAccepted, Title: "Chernobyl.S01.ITA.1080p-GRP", Score: 100, FoundAt: e.now}}); err != nil {
		t.Fatal(err)
	}
	listPath := fmt.Sprintf("/richieste/%d/release?stagione=1&episodio=0", r.ID)
	forms, page := waysOut(t, e, listPath, g.Title, r.ID, g.ID)
	mustContainStr(t, page, "nel torrent ci sono tutte le puntate della serie (S01-S02): sostituisce l&#39;altro download della stagione 2")
	f := wayOut(t, forms, "Prendi la serie completa")
	if disabledButton(page, "Prendi la serie completa") {
		t.Error("«Prendi la serie completa» disabled")
	}
	w := e.post(f.action, f.values)
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "stagione 2, 3 puntate su TMDB: ha già «Chernobyl.S02.ITA.720p» (in download): si sostituisce, e la stagione va con questo torrent",
		"Sostituisce, nella stessa conferma, gli altri download di queste stagioni:", "torrent tolto")
	if len(client.deleted()) != 0 {
		t.Fatal("the plan removed something")
	}
	action, form := formOf(t, body(w))
	w = e.post(action, form)
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "import rimesso in coda per tutte le stagioni", "Tolto il torrent sostituito "+hash40("o")+".")
	if d := client.deleted(); len(d) != 1 || d[0] != hash40("o")+" true" {
		t.Errorf("deletes = %v", d)
	}
	gs, err := e.st.Grabs(ctx, r.ID)
	if err != nil || len(gs) != 3 || gs[1].ID != old.ID || gs[1].State != store.GrabReplaced || gs[2].Season != 2 || gs[2].InfoHash != hash40("p") {
		t.Errorf("grabs = %+v, %v", gs, err)
	}
}
