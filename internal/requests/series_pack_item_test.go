package requests

import (
	"context"
	"fmt"
	"testing"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// seriesEnv4 is a show of four seasons over whose pack search finds a pack
// of all four and a pack of season 1, as for DuckTales (K2).
func seriesEnv4(t *testing.T) (*env, indexer.Release, indexer.Release) {
	t.Helper()
	e := newEnv(t)
	e.tmdb.show.Seasons = []tmdb.SeasonSummary{{Number: 0}, {Number: 1, EpisodeCount: 3}, {Number: 2, EpisodeCount: 2}, {Number: 3, EpisodeCount: 2}, {Number: 4, EpisodeCount: 1}}
	e.tmdb.seasons[1] = season(1, 3, "2025-01-01")
	e.tmdb.seasons[2] = season(2, 2, "2025-03-01")
	e.tmdb.seasons[3] = season(3, 2, "2025-05-01")
	e.tmdb.seasons[4] = season(4, 1, "2025-07-01")
	all := rel("Fake.Show.S01-S04.ITA.1080p.WEB-DL.x264-ALL", gibs(20), 10)
	one := rel("Fake.Show.S01.ITA.1080p.WEB-DL.x264-ONE", gibs(8), 1)
	e.ix.search = func(q indexer.Query) []indexer.Release {
		if q.Episode == 0 {
			return []indexer.Release{all, one}
		}
		return nil
	}
	return e, all, one
}

// The automatic search of the scheduler (ProcessItem on «stagione 1,
// episodio 0», the first search of a new request too) takes the pack of
// every season when all of them are free: one torrent, four grabs, every
// season sent with the note of the pack. Before K2 the pack was left out
// as «non supportato» and the pack of season 1 went.
func TestProcessItemTakesTheSeriesPack(t *testing.T) {
	t.Parallel()
	e, all, _ := seriesEnv4(t)
	req := e.showRequest(t, 1, 2, 3, 4)
	if _, err := e.svc.ProcessItem(context.Background(), req.ID, 1, 0, false); err != nil {
		t.Fatal(err)
	}
	if len(e.qbt.added) != 1 {
		t.Fatalf("added %d torrents, want the pack once", len(e.qbt.added))
	}
	gs := grabsOf(t, e, req.ID)
	if len(gs) != 4 {
		t.Fatalf("grabs = %+v", gs)
	}
	for i, g := range gs {
		if g.Season != i+1 || g.Episode != 0 || g.ReleaseID != all.ID() || g.InfoHash != gs[0].InfoHash {
			t.Errorf("grab %d = %+v", i, g)
		}
	}
	for n := 1; n <= 4; n++ {
		if it := e.item(t, req.ID, n, 0); it.State != store.StateSent || it.Note != "pacchetto serie S01-S04" {
			t.Errorf("season %d = %+v", n, it)
		}
	}
}

// With season 1 only (message 416, K4c; before, decision (b) of 13
// December left the pack of every season out): both packs are kept, the
// pack of the season comes first and goes, though the pack of every
// season ranks higher (more seeders); the pack of every season is
// remembered as accepted, used for season 1.
func TestProcessItemPrefersThePackOfTheSeason(t *testing.T) {
	t.Parallel()
	e, all, one := seriesEnv4(t)
	req := e.showRequest(t, 1)
	if _, err := e.svc.ProcessItem(context.Background(), req.ID, 1, 0, false); err != nil {
		t.Fatal(err)
	}
	gs := grabsOf(t, e, req.ID)
	if len(gs) != 1 || gs[0].ReleaseID != one.ID() || gs[0].Season != 1 {
		t.Fatalf("grabs = %+v", gs)
	}
	if it := e.item(t, req.ID, 1, 0); it.Note != "pacchetto stagione" {
		t.Errorf("season 1 = %+v", it)
	}
	for _, f := range e.remembered(t, req.ID, 1, 0) {
		if f.ReleaseID == all.ID() && (f.Status != store.FoundAccepted || f.Note != "pacchetto con le stagioni da 1 a 4: si usa solo per la 1, l'unica richiesta") {
			t.Errorf("pack of every season = %+v", f)
		}
	}
}

// Season 1 only, and the pack of every season the only release (DuckTales,
// K4c): it is sent for season 1, one grab, and no season is added.
func TestProcessItemSendsTheSeriesPackForTheSeasonAsked(t *testing.T) {
	t.Parallel()
	e, all, _ := seriesEnv4(t)
	e.ix.search = func(q indexer.Query) []indexer.Release {
		if q.Episode == 0 {
			return []indexer.Release{all}
		}
		return nil
	}
	req := e.showRequest(t, 1)
	if _, err := e.svc.ProcessItem(context.Background(), req.ID, 1, 0, false); err != nil {
		t.Fatal(err)
	}
	gs := grabsOf(t, e, req.ID)
	if len(gs) != 1 || gs[0].ReleaseID != all.ID() || gs[0].Season != 1 || len(e.qbt.added) != 1 {
		t.Fatalf("grabs = %+v, %d torrents added", gs, len(e.qbt.added))
	}
	if it := e.item(t, req.ID, 1, 0); it.State != store.StateSent || it.Note != "pacchetto con le stagioni da 1 a 4: si usa solo per la 1, l'unica richiesta" {
		t.Errorf("season 1 = %+v", it)
	}
	items, err := e.st.Items(context.Background(), req.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		if it.Season != 1 {
			t.Errorf("item added: %+v", it)
		}
	}
}

// Seasons 1 and 2 asked, 3 and 4 not: the pack is sent for the two free
// seasons, a grab each, and season 2 is sent with it.
func TestProcessItemSendsTheSeriesPackForTheFreeSeasons(t *testing.T) {
	t.Parallel()
	e, all, _ := seriesEnv4(t)
	e.ix.search = func(q indexer.Query) []indexer.Release { return []indexer.Release{all} }
	req := e.showRequest(t, 1, 2)
	if _, err := e.svc.ProcessItem(context.Background(), req.ID, 1, 0, false); err != nil {
		t.Fatal(err)
	}
	gs := grabsOf(t, e, req.ID)
	if len(gs) != 2 || gs[0].Season != 1 || gs[1].Season != 2 || gs[1].InfoHash != gs[0].InfoHash {
		t.Fatalf("grabs = %+v", gs)
	}
	for n := 1; n <= 2; n++ {
		if it := e.item(t, req.ID, n, 0); it.State != store.StateSent || it.Note != "pacchetto con le stagioni da 1 a 4: si usa solo per la 1 e la 2, le sole richieste" {
			t.Errorf("season %d = %+v", n, it)
		}
	}
}

// Season 1 only, the pack of every season and the episodes accepted: the
// pack goes before the episodes (K4c).
func TestSeasonSearchSendsTheSeriesPackBeforeTheEpisodes(t *testing.T) {
	t.Parallel()
	e, all, _ := seriesEnv4(t)
	e.ix.search = func(q indexer.Query) []indexer.Release {
		if q.Episode == 0 {
			return []indexer.Release{all}
		}
		return []indexer.Release{rel(fmt.Sprintf("Fake.Show.S01E%02d.ITA.1080p.WEB-DL.x264-EP", q.Episode), gibs(1), 5)}
	}
	req := e.showRequest(t, 1)
	if _, err := e.svc.Process(context.Background(), req.ID, false); err != nil {
		t.Fatal(err)
	}
	gs := grabsOf(t, e, req.ID)
	if len(gs) != 1 || gs[0].ReleaseID != all.ID() || gs[0].Season != 1 || gs[0].Episode != 0 {
		t.Fatalf("grabs = %+v", gs)
	}
}

// A season with something already sent: the pack of every season is left
// out (decision 5 of message 388), the pack of season 1 goes.
func TestProcessItemLeavesTheSeriesPackOverASeasonSent(t *testing.T) {
	t.Parallel()
	e, all, one := seriesEnv4(t)
	req := e.showRequest(t, 1, 2, 3, 4)
	if err := e.st.SetItem(context.Background(), req.ID, 3, 0, store.StateSent, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.ProcessItem(context.Background(), req.ID, 1, 0, false); err != nil {
		t.Fatal(err)
	}
	gs := grabsOf(t, e, req.ID)
	if len(gs) != 1 || gs[0].ReleaseID != one.ID() {
		t.Fatalf("grabs = %+v", gs)
	}
	assertPackReason(t, e.remembered(t, req.ID, 1, 0), all.ID(), "serie completa · S01-S04 · 8 puntate: la stagione 3 non è nella richiesta o ha già qualcosa")
}

// The search again for a grab (refresh of a blocked download, the list of
// a taken entry, upgrades) passes the scope too: its season is taken, so the
// pack of every season stays out, with the true reason.
func TestSearchAgainSaysWhyTheSeriesPackIsLeftOut(t *testing.T) {
	t.Parallel()
	e, all, _ := seriesEnv4(t)
	req := e.showRequest(t, 1, 2, 3, 4)
	ctx := context.Background()
	if _, err := e.st.AddGrab(ctx, store.Grab{RequestID: req.ID, Season: 1, ReleaseID: "x", InfoHash: hashOf("old"), Title: "Fake.Show.S01.ITA.1080p.WEB-DL.x264-OLD", Method: "auto"}); err != nil {
		t.Fatal(err)
	}
	items, err := e.st.Items(ctx, req.ID)
	if err != nil {
		t.Fatal(err)
	}
	r := &run{Service: e.svc, req: req, items: items, auto: true}
	rep, err := r.searchAgain(ctx, store.Grab{Season: 1})
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range rep.Unmatched {
		if u.Release.ID() == all.ID() {
			if want := "serie completa · S01-S04 · 8 puntate: la stagione 1 non è nella richiesta o ha già qualcosa"; u.Reason != want {
				t.Errorf("reason = %q, want %q", u.Reason, want)
			}
			return
		}
	}
	t.Errorf("the pack of every season is not left out: %+v", rep)
}

func assertPackReason(t *testing.T, found []store.FoundRelease, id, want string) {
	t.Helper()
	for _, f := range found {
		if f.ReleaseID == id {
			if f.Status != store.FoundFiltered || f.Reason != want {
				t.Errorf("pack of every season = %+v, want filtered with %q", f, want)
			}
			return
		}
	}
	t.Errorf("pack of every season not in the list saved: %+v", found)
}

// A pack written «S01 04» with the signs of a whole series (message 606, 3),
// for the request of the season 1: the pack of the season goes, though the
// other has more seeders. Read as of the season 1 alone, it went.
func TestProcessItemPrefersThePackOfTheSeasonToASpacedOne(t *testing.T) {
	t.Parallel()
	e, _, one := seriesEnv4(t)
	all := rel("Fake Show S01 04 2025 2026 ITA ENG 1080p WEB-DL x264 FULL SERIES Pir8", gibs(8), 100)
	e.ix.search = func(q indexer.Query) []indexer.Release {
		if q.Episode == 0 {
			return []indexer.Release{all, one}
		}
		return nil
	}
	req := e.showRequest(t, 1)
	if _, err := e.svc.ProcessItem(context.Background(), req.ID, 1, 0, false); err != nil {
		t.Fatal(err)
	}
	if gs := grabsOf(t, e, req.ID); len(gs) != 1 || gs[0].ReleaseID != one.ID() {
		t.Fatalf("grabs = %+v", gs)
	}
	for _, f := range e.remembered(t, req.ID, 1, 0) {
		if f.ReleaseID == all.ID() && f.Note != "pacchetto con le stagioni da 1 a 4: si usa solo per la 1, l'unica richiesta" {
			t.Errorf("the pack of every season = %+v", f)
		}
	}
}
