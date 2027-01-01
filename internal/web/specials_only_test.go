package web

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

// A request of specials only (no season, season 0 saved with the request)
// has the row «Speciali» in its panel, listed at once, and no table of
// seasons, no «lettura da TMDB…» (season 0 is saved, nothing is read), and
// its page opens.
func TestPanelOfARequestOfSpecialsOnly(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	r, _, err := e.st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 1399, Title: "Chernobyl", Year: 2019}, nil)
	if err != nil {
		t.Fatal(err)
	}
	eps := []store.Episode{{RequestID: r.ID, Season: 0, Episode: 1, AirDate: e.now.AddDate(-1, 0, 0)}, {RequestID: r.ID, Season: 0, Episode: 2, AirDate: e.now.AddDate(-1, 0, 0)}}
	if err := e.st.ReplaceSeason(ctx, r.ID, 0, e.now, eps, e.now); err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetItem(ctx, r.ID, 0, 2, store.StateSent, ""); err != nil {
		t.Fatal(err)
	}
	panel := e.panelOf(r)
	for _, want := range []string{`<summary>Speciali — 2 (0 in libreria)</summary>`, `id="stagione-0"`} {
		if !strings.Contains(panel, want) {
			t.Errorf("panel lacks %q:\n%s", want, panel)
		}
	}
	for _, bad := range []string{"lettura da TMDB", `<th scope="row">`} {
		if strings.Contains(panel, bad) {
			t.Errorf("panel has %q:\n%s", bad, panel)
		}
	}
	mustStatus(t, e.get("/titolo/tv/1399"), http.StatusOK)
}
