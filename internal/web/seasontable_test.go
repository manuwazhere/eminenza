package web

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/store"
)

// The table of the seasons of a show, in the panel the page loads: one
// column «Episodi» with the episodes in the library and in download, of
// how many, in place of «Inviati» and «Importati» («inviati» is a word of
// the qBittorrent days).
func TestTheSeasonsTableSaysTheEpisodes(t *testing.T) {
	e := newEnv(t)
	r := e.addShow()
	ctx := context.Background()
	var eps []store.Episode
	for n := 1; n <= 5; n++ {
		eps = append(eps, store.Episode{RequestID: r.ID, Season: 1, Episode: n})
	}
	if err := e.st.ReplaceSeason(ctx, r.ID, 1, time.Time{}, eps, e.now); err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetItem(ctx, r.ID, 1, 0, store.StateSent, ""); err != nil {
		t.Fatal(err)
	}
	done, err := e.st.AddGrab(ctx, store.Grab{RequestID: r.ID, Season: 1, Episode: 1, ReleaseID: "uno", InfoHash: hash40("a"), Title: "Chernobyl.S01E01-E03.ITA.1080p", Method: "magnet"})
	if err != nil {
		t.Fatal(err)
	}
	for _, im := range []store.Import{
		{RequestID: r.ID, GrabID: done.ID, Season: 1, Episode: 1, Source: "/downloads/a/e01.mkv", Dest: "/series/Chernobyl (2019)/Season 01/Chernobyl (2019) - S01E01.mkv", Method: "hardlink"},
		{RequestID: r.ID, GrabID: done.ID, Season: 1, Episode: 2, Source: "/downloads/a/e02e03.mkv", Dest: "/series/Chernobyl (2019)/Season 01/Chernobyl (2019) - S01E02-E03.mkv", Method: "hardlink"},
	} {
		if err := e.st.AddImport(ctx, im); err != nil {
			t.Fatal(err)
		}
	}
	done.State = store.GrabImported
	if err := e.st.UpdateGrab(ctx, done); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.AddGrab(ctx, store.Grab{RequestID: r.ID, Season: 1, ReleaseID: "pacchetto", InfoHash: hash40("b"), Title: "Chernobyl.S01.ITA.1080p", Method: "magnet"}); err != nil {
		t.Fatal(err)
	}

	// As the panel asks for itself (hx-get, every few seconds).
	w := e.do(http.MethodGet, fmt.Sprintf("/richieste/%d/stato", r.ID), nil, htmx)
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, fmt.Sprintf(`hx-get="richieste/%d/stato?parte=tabella"`, r.ID)) // the address the table asks
	mustContain(t, w, `<th scope="col">Episodi</th>`, `<td>3 di 5 in libreria, 2 in download</td>`)
	mustNotContain(t, w, ">Inviati<", ">Importati<")
}
