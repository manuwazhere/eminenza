package search

import (
	"slices"
	"testing"

	"github.com/manuwazhere/eminenza/internal/indexer"
)

// A pack of several seasons (deviation 13): kept when the season searched
// is free, sized on the sum of the episodes of all its seasons, used for all
// of them when every one is free and for the free ones otherwise (K4c);
// left out, with the label of the series, for a season searched already
// covered, a search of an episode or of a season it does not hold.
func TestSeriesPack(t *testing.T) {
	const gib = 1 << 30
	pack := indexer.Release{Title: "DuckTales.S01-S04.ITA.720p.WEB-DL.x264-GRP", InfoHash: "pack", Size: 8 * gib, Seeders: 5}
	complete := indexer.Release{Title: "DuckTales.COMPLETE.SERIES.ITA.720p.WEB-DL.x264-ALL", InfoHash: "all", Size: 9 * gib, Seeders: 5}
	huge := indexer.Release{Title: "DuckTales.S01-S04.ITA.1080p.BluRay.x264-BIG", InfoHash: "big", Size: 400 * gib, Seeders: 50}
	one := indexer.Release{Title: "DuckTales.S01.ITA.720p.WEB-DL.x264-ONE", InfoHash: "one", Size: 5 * gib, Seeders: 1}
	rels := []indexer.Release{pack, complete, huge, one}
	episodes := map[int]int{1: 65, 2: 10, 3: 19, 4: 7}
	all := map[int]bool{1: true, 2: true, 3: true, 4: true}
	eval := func(q indexer.Query, free map[int]bool) Report {
		return Evaluate(rels, []string{"DuckTales"}, "en", q, profile(t), Options{SeasonEpisodes: 65, Runtime: 22, Series: &Series{Episodes: episodes, Free: free}})
	}

	// The whole series requested and free: the packs are kept, the one
	// beyond the limit of 101 episodes of 22 minutes is over it.
	r := eval(indexer.Query{TV: true, Season: 1}, all)
	got := acceptedTitles(r)
	for _, want := range []string{pack.Title, complete.Title, one.Title} {
		if !slices.Contains(got, want) {
			t.Errorf("accepted %v: %q missing", got, want)
		}
	}
	for _, d := range r.Decisions {
		switch d.Name {
		case pack.Title, complete.Title:
			if d.OverLimit {
				t.Errorf("%q over the limit of the whole series", d.Name)
			}
		case huge.Title:
			if !d.OverLimit {
				t.Errorf("%q within the limit: the episodes of the series do not size it", d.Name)
			}
		}
	}
	if r.Notes["pack"] != "pacchetto di più stagioni: un download per tutte" {
		t.Errorf("note = %q", r.Notes["pack"])
	}

	// A partial request (message 416, K4c): kept, used for the free
	// seasons only, with a note that says so.
	for _, tc := range []struct {
		free map[int]bool
		note string
	}{{map[int]bool{1: true}, "pacchetto con le stagioni da 1 a 4: si usa solo per la 1, l'unica richiesta"}, {map[int]bool{1: true, 2: true, 3: true}, "pacchetto con le stagioni da 1 a 4: si usa solo per la 1, la 2 e la 3, le sole richieste"}} {
		r = eval(indexer.Query{TV: true, Season: 1}, tc.free)
		if got := acceptedTitles(r); !slices.Contains(got, pack.Title) || !slices.Contains(got, complete.Title) || !slices.Contains(got, one.Title) {
			t.Errorf("free %v: accepted %v", tc.free, got)
		}
		if r.Notes["pack"] != tc.note || r.Notes["all"] != tc.note {
			t.Errorf("free %v: notes %q, %q", tc.free, r.Notes["pack"], r.Notes["all"])
		}
	}
	// The season searched with something already: left out.
	r = eval(indexer.Query{TV: true, Season: 1}, map[int]bool{2: true, 3: true, 4: true})
	if reason := reasonOf(r, pack.Title); reason != "serie completa · S01-S04 · 101 puntate: la stagione 1 non è nella richiesta o ha già qualcosa" {
		t.Errorf("season taken: reason %q", reason)
	}
	if got := acceptedTitles(r); !slices.Equal(got, []string{one.Title}) {
		t.Errorf("season taken: accepted %v", got)
	}
	// An episode, or a season the pack does not hold.
	r = eval(indexer.Query{TV: true, Season: 1, Episode: 3}, all)
	if reason := reasonOf(r, pack.Title); reason != "serie completa · S01-S04 · 101 puntate: si cerca S01E03" {
		t.Errorf("episode: reason %q", reason)
	}
	r = eval(indexer.Query{TV: true, Season: 5}, map[int]bool{1: true, 2: true, 3: true, 4: true, 5: true})
	if reason := reasonOf(r, pack.Title); reason != "serie completa · S01-S04 · 101 puntate: si cerca la stagione 5" {
		t.Errorf("season 5: reason %q", reason)
	}
	// A season TMDB does not have.
	r = Evaluate([]indexer.Release{{Title: "DuckTales.S01-S06.ITA.720p-X", InfoHash: "six", Size: 9 * gib}}, []string{"DuckTales"}, "en",
		indexer.Query{TV: true, Season: 1}, profile(t), Options{Series: &Series{Episodes: episodes, Free: all}})
	if reason := reasonOf(r, "DuckTales.S01-S06.ITA.720p-X"); reason != "serie completa (S01-S06): TMDB non ha S05, S06" {
		t.Errorf("seasons TMDB does not have: reason %q", reason)
	}
}
