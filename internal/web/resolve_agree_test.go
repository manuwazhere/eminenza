package web

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/library"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// An import stopped for the titles; TMDB then corrects its titles, and now the
// numbers and the titles agree: the plan says «Riprova l'import», and the page must
// recommend it, and not to throw the good download away for ever (finding R1).
func TestTheRecommendedWayWhenTheTitlesAgreeNow(t *testing.T) {
	naming, err := library.ParseNaming("", "")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	client := &cancelClient{torrents: map[string]download.Torrent{}, files: map[string][]download.File{}}
	var svc *requests.Service
	e := newEnvWith(t, func(o *Options) {
		svc = &requests.Service{Store: o.Store, Torrents: client, SavePath: root + "/downloads", Library: &library.Importer{TVDir: root + "/series", Naming: naming},
			Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
		o.Failed = svc
	})
	r := e.addShow()
	ctx := context.Background()
	var eps []store.Episode
	for n := 1; n <= 3; n++ {
		eps = append(eps, store.Episode{Episode: n, AirDate: e.now.AddDate(0, 0, -30)})
	}
	if err := e.st.ReplaceSeason(ctx, r.ID, 1, e.now, eps, e.now); err != nil {
		t.Fatal(err)
	}
	// TMDB has the titles of the first two swapped, as it happens on new shows.
	if err := e.st.SetTitles(ctx, r.ID, 1, map[int][2]string{1: {"Le nozze", ""}, 2: {"Il pilota", ""}, 3: {"Vecchi rancori", ""}}); err != nil {
		t.Fatal(err)
	}
	g, err := e.st.AddGrab(ctx, store.Grab{RequestID: r.ID, Season: 1, ReleaseID: "sparita", InfoHash: hash40("d"), Title: "Serie S01 ITA", Method: "torrent"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.ReplaceFound(ctx, r.ID, 1, 0, []store.FoundRelease{{ReleaseID: "altra", Status: store.FoundAccepted, Title: "Chernobyl.S01.ITA.1080p-GRP", Score: 100, FoundAt: e.now}}); err != nil {
		t.Fatal(err)
	}
	client.put(hash40("d"), "Serie", download.StateActive, 1)
	client.mu.Lock()
	tr := client.torrents[hash40("d")]
	tr.SavePath, tr.ContentPath = root+"/downloads", root+"/downloads/Serie"
	client.torrents[hash40("d")] = tr
	client.files[hash40("d")] = []download.File{
		{Name: "Serie/Serie S01E01 - Il pilota.mkv", Size: 1 << 30, Wanted: true, Progress: 1},
		{Name: "Serie/Serie S01E02 - Le nozze.mkv", Size: 1 << 30, Wanted: true, Progress: 1},
		{Name: "Serie/Serie S01E03 - Vecchi rancori.mkv", Size: 1 << 30, Wanted: true, Progress: 1},
	}
	client.mu.Unlock()
	if _, err := svc.Check(ctx, false); err != nil {
		t.Fatal(err)
	}
	if g, _ = e.st.Grab(ctx, g.ID); g.State != store.GrabImportFailed || !requests.TitlesApart(g.Note) {
		t.Fatalf("setup: the download is %s, %q", g.State, g.Note)
	}
	// TMDB corrects them, and a round reads them (ReadTitles does SetTitles).
	if err := e.st.SetTitles(ctx, r.ID, 1, map[int][2]string{1: {"Il pilota", ""}, 2: {"Le nozze", ""}, 3: {"Vecchi rancori", ""}}); err != nil {
		t.Fatal(err)
	}
	forms, page := waysOut(t, e, fmt.Sprintf("/richieste/%d/release?stagione=1&episodio=0", r.ID), g.Title, r.ID, g.ID)
	if !strings.Contains(page, "scegli «Riprova l&#39;import»") {
		t.Fatalf("setup: the page does not say that the titles agree now")
	}
	i := strings.Index(page, `<span class="badge rec">`)
	if len(forms) == 0 || !strings.HasPrefix(forms[0].label, "Riprova") || i < 0 {
		t.Fatalf("the first way is %+v, badge at %d", forms, i)
	}
}
