package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/store"
)

// withSpecial gives the show of twoSeasons a special (S00E05) saved from TMDB,
// sent, with its torrent in the downloader.
func (e *env) withSpecial(r store.Request) string {
	e.t.Helper()
	ctx := context.Background()
	if err := e.st.ReplaceSeason(ctx, r.ID, 0, time.Time{}, []store.Episode{{RequestID: r.ID, Season: 0, Episode: 5}}, e.now); err != nil {
		e.t.Fatal(err)
	}
	if err := e.st.SetItem(ctx, r.ID, 0, 5, store.StateSent, ""); err != nil {
		e.t.Fatal(err)
	}
	h := hash40("special")
	if _, err := e.st.AddGrab(ctx, store.Grab{RequestID: r.ID, Season: 0, Episode: 5, ReleaseID: "sp5", InfoHash: h, Title: "Chernobyl.S00E05.ITA", Method: "magnet"}); err != nil {
		e.t.Fatal(err)
	}
	e.remover.torrents[h] = download.Torrent{Hash: h, Name: "Chernobyl.S00E05", ContentPath: "/downloads/Chernobyl.S00E05", Progress: .3}
	return h
}

// Specials in the delete pages: the table has no «Elimina» for season 0, the
// plan of a season does not list the special, the plan of the request does,
// in a group «Speciali (stagione 0)» (never «film»), and confirming it
// removes the torrent of the special with the rest.
func TestDeleteWithSpecialsFromTheWeb(t *testing.T) {
	e := newEnv(t)
	r := e.twoSeasons(false, 0)
	h := e.withSpecial(r)

	links := reSeasonDelete.FindAllStringSubmatch(e.panelOf(r), -1)
	if len(links) != 2 || links[0][2] != "1" || links[1][2] != "2" {
		t.Fatalf("season links = %v: none for season 0", links)
	}
	w := e.get(fmt.Sprintf("/richieste/%d/elimina?stagione=1", r.ID))
	mustStatus(t, w, http.StatusOK)
	mustNotContain(t, w, "S00E05", "Speciali")

	w = e.get(fmt.Sprintf("/richieste/%d/elimina", r.ID))
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Speciali (stagione 0)", `Chernobyl.S00E05&#34;, con i file in /downloads/Chernobyl.S00E05`)
	mustNotContain(t, w, "Senza stagione")
	m := reConfirm.FindStringSubmatch(body(w))
	if m == nil {
		t.Fatal("no confirmation form")
	}
	form := url.Values{}
	for _, in := range reInput.FindAllStringSubmatch(m[2], -1) {
		form.Add(in[1], in[2])
	}
	at, _ := url.Parse("http://arr.lan/")
	action, _ := at.Parse(m[1])
	mustStatus(t, e.post(action.Path, form), http.StatusOK)
	if !slices.Contains(e.remover.deleted, h+" true") {
		t.Errorf("deleted = %v, want the torrent of the special too", e.remover.deleted)
	}
	if _, err := e.st.Request(context.Background(), r.ID); err == nil {
		t.Error("the request is still there")
	}
}
