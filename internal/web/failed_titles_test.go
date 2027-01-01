package web

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/library"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// An import stopped because the numbers and the titles of its files are of
// different episodes: «Risolvi…» recommends the titles, its plan says first which
// files change, and the confirmation saves the choice (message 556, 3).
func TestFailedImportByTheTitles(t *testing.T) {
	naming, err := library.ParseNaming("", "")
	if err != nil {
		t.Fatal(err)
	}
	client := &cancelClient{torrents: map[string]download.Torrent{}, files: map[string][]download.File{}}
	e := newEnvWith(t, func(o *Options) {
		o.Failed = &requests.Service{Store: o.Store, Torrents: client, SavePath: "/downloads", Library: &library.Importer{TVDir: t.TempDir(), Naming: naming},
			Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	})
	r := e.addShow()
	ctx := context.Background()
	titles := map[int][2]string{1: {"Il pilota", ""}, 2: {"Le nozze", ""}, 3: {"Vecchi rancori", ""}}
	var eps []store.Episode
	for n := 1; n <= 3; n++ {
		eps = append(eps, store.Episode{Episode: n, AirDate: e.now.AddDate(0, 0, -30)})
	}
	if err := e.st.ReplaceSeason(ctx, r.ID, 1, e.now, eps, e.now); err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetTitles(ctx, r.ID, 1, titles); err != nil {
		t.Fatal(err)
	}
	g, err := e.st.AddGrab(ctx, store.Grab{RequestID: r.ID, Season: 1, ReleaseID: "sparita", InfoHash: hash40("d"), Title: "Serie S01 ITA", Method: "magnet"})
	if err != nil {
		t.Fatal(err)
	}
	g.State, g.Note = store.GrabImportFailed, "import non riuscito: in 2 file il numero e il titolo sono di due puntate diverse: apri «Risolvi…» per scegliere se vale il numero o il titolo"
	if err := e.st.UpdateGrab(ctx, g); err != nil {
		t.Fatal(err)
	}
	if err := e.st.ReplaceFound(ctx, r.ID, 1, 0, []store.FoundRelease{{ReleaseID: "altra", Status: store.FoundAccepted, Title: "Chernobyl.S01.ITA.1080p-GRP", Score: 100, FoundAt: e.now}}); err != nil {
		t.Fatal(err)
	}
	client.put(hash40("d"), "Serie", download.StateActive, 1)
	client.mu.Lock()
	tr := client.torrents[hash40("d")]
	tr.SavePath = "/downloads"
	client.torrents[hash40("d")] = tr
	client.files[hash40("d")] = []download.File{
		{Name: "Serie/Serie S01E01 - Le nozze.mkv", Size: 1 << 30, Wanted: true, Progress: 1},
		{Name: "Serie/Serie S01E02 - Il pilota.mkv", Size: 1 << 30, Wanted: true, Progress: 1},
		{Name: "Serie/Serie S01E03 - Vecchi rancori.mkv", Size: 1 << 30, Wanted: true, Progress: 1},
	}
	client.mu.Unlock()
	listPath := fmt.Sprintf("/richieste/%d/release?stagione=1&episodio=0", r.ID)

	forms, page := waysOut(t, e, listPath, g.Title, r.ID, g.ID)
	if len(forms) == 0 || forms[0].label != "Importa secondo i titoli" || strings.Count(page, `<span class="badge rec">`) != 1 {
		t.Fatalf("the first way is not the one by the titles: %+v", forms)
	}
	mustContainStr(t, page, "Serie S01E01 - Le nozze.mkv → S01E02 «Le nozze»")
	if strings.Contains(page, "Riconosci le puntate con TMDB") {
		t.Error("the matching of numbered files is offered for files that say their episodes")
	}
	f := wayOut(t, forms, "Importa secondo i numeri")
	w := e.post(f.action, f.values)
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Vanno alla puntata del numero, anche se il titolo è di un&#39;altra:", "Serie S01E01 - Le nozze.mkv → S01E01 «Il pilota»")

	w = e.post(forms[0].action, forms[0].values)
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Importare secondo i titoli?", "Vanno alla puntata del titolo, non a quella del numero:", "Stagione 1: 3 file")
	mustContain(t, w, `<button class="btn primary" type="submit">Importa secondo i titoli</button>`)
	action, form := formOf(t, body(w))
	w = e.post(action, form)
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "secondo i titoli): 3 file", "import rimesso in coda")
	rows, how, err := e.st.AbsoluteMap(ctx, r.ID, hash40("d"))
	if err != nil || how != store.MapConfirmed || len(rows) != 3 || rows[1].Path != "Serie/Serie S01E01 - Le nozze.mkv" || rows[1].First != 2 {
		t.Errorf("saved %+v, %q, %v", rows, how, err)
	}
	if g, _ := e.st.Grab(ctx, g.ID); g.State != store.GrabCompleted {
		t.Errorf("the download is %s", g.State)
	}
}
