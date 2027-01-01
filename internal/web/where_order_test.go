package web

import (
	"context"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

// R20d: «Dove guardarlo in Italia» comes after the form (after «Richiedi»
// or «Segui la serie»), before «Cast principale». «Hai già il torrent?
// Aggiungilo a mano» is in the line of «Richiedi» of a show not requested,
// after the summary; for a movie not requested (no form) it stays under the
// synopsis, before «Dove guardarlo».
func TestWhereAfterTheFormAndTheLineOfTheTorrent(t *testing.T) {
	e := newEnv(t)
	e.tmdb.whereAll = true
	const torrent = "Hai già il torrent? Aggiungilo a mano"
	order := func(page string, marks ...string) {
		t.Helper()
		at := -1
		for _, m := range marks {
			i := strings.Index(page, m)
			if i < 0 {
				t.Errorf("no %q in the page", m)
				return
			}
			if i < at {
				t.Errorf("%q comes before the mark that should precede it (order %q)", m, marks)
			}
			at = i
		}
	}

	movie := body(e.get("/titolo/movie/192"))
	order(movie, `class="overview"`, torrent, `id="h-where"`, `id="h-cast"`)
	if strings.Count(movie, torrent) != 1 {
		t.Errorf("%d lines of the torrent on the page of a movie", strings.Count(movie, torrent))
	}

	show := body(e.get("/titolo/tv/1399"))
	order(show, `id="stagioni"`, `id="riepilogo"`, torrent, `id="h-where"`)
	send := show[strings.Index(show, `<div class="reqsend">`):]
	send = send[:strings.Index(send, "</div>")]
	if !strings.Contains(send, `<p class="note torrentnote"><a href="titolo/tv/1399/torrent">`+torrent+`</a></p>`) || strings.Count(show, torrent) != 1 {
		t.Errorf("the line of the torrent is not once, in the line of «Richiedi»:\n%s", send)
	}

	// A show requested: no line of the torrent (the panel has «Aggiungi un
	// torrent…»), «Dove guardarlo» after the button «Segui le future stagioni».
	if _, _, err := e.st.AddRequest(context.Background(), store.Request{Kind: "tv", TMDBID: 1399, Title: "Serie in corso", Year: 2024}, []store.Item{{Season: 1}, {Season: 2}}); err != nil {
		t.Fatal(err)
	}
	asked := body(e.get("/titolo/tv/1399"))
	order(asked, `id="richiesta"`, `id="stagioni"`, `>Segui le future stagioni</button>`, `id="h-where"`)
	if strings.Contains(asked, torrent) {
		t.Error("the line of the torrent on the page of a show requested")
	}
}
