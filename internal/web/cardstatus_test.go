package web

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/svcerr"
)

var rePState = regexp.MustCompile(`<p class="pstate[^"]*">([^<]*)</p>`)

// The badge of a card of the library has as its title the status of the panel
// of its request, the same text (R16, message 662): nothing of it is written
// under the poster. The badge and the bar stay.
func TestCardAndPanelShowTheSameStatus(t *testing.T) {
	e := newEnv(t)
	movie := e.addMovie()
	g := e.addGrab(movie, hash40("a"), store.GrabDownloading, .3)
	e.lister.torrents = []download.Torrent{{Hash: g.InfoHash, State: download.StateActive, Progress: .42, DLSpeed: 4_200_000, ETA: 720}}
	show := e.addShow()
	if err := e.st.SetItem(context.Background(), show.ID, 1, 0, store.StateNotFound, ""); err != nil {
		t.Fatal(err)
	}

	check := func(when string) {
		t.Helper()
		grid := body(e.get("/richieste"))
		for _, part := range []string{"Download letti", "dato delle", "non risponde", `class="state"`, `class="dlline"`, `class="pstate`} {
			if strings.Contains(grid, part) {
				t.Errorf("%s: the grid still has %q", when, part)
			}
		}
		for _, part := range []string{`class="badge`, `class="dlbar`} {
			if !strings.Contains(grid, part) {
				t.Errorf("%s: the grid has no %q", when, part)
			}
		}
		var cards []string
		for _, m := range reBadgeTitle.FindAllStringSubmatch(grid, -1) {
			cards = append(cards, m[1])
		}
		var panels []string
		for _, r := range []store.Request{show, movie} { // the order of the grid: the newest first
			m := rePState.FindStringSubmatch(e.panelOf(r))
			if m == nil {
				t.Fatalf("%s: no status in the panel of request %d", when, r.ID)
			}
			panels = append(panels, m[1])
		}
		if strings.Join(cards, " | ") != strings.Join(panels, " | ") {
			t.Errorf("%s: cards %q, panels %q", when, cards, panels)
		}
	}
	check("read")
	if !strings.Contains(body(e.get("/richieste")), `title="In download 42%, 4,0 MiB/s, tra 12 min">In download 42%</span>`) {
		t.Error("the card of the movie does not say «In download 42%, 4,0 MiB/s, tra 12 min»")
	}
	e.lister.err = svcerr.New("qBittorrent", svcerr.Unreachable, errors.New("refused"))
	e.now = e.now.Add(10e9)
	check("qBittorrent down")
	if !strings.Contains(body(e.get("/richieste")), `title="In download 30% · qBittorrent offline">In download 30%</span>`) {
		t.Error("qBittorrent down: the card of the movie does not say «In download 30% · qBittorrent offline»")
	}
}
