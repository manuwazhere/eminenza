package requests

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/download/downloadtest"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// fakeSearcher answers by "query|year"; a search with no entry finds nothing.
type fakeSearcher struct {
	movies, shows map[string][]tmdb.SearchResult
	err           error
	calls         []string
}

func (f *fakeSearcher) find(m map[string][]tmdb.SearchResult, kind string, q string, o tmdb.SearchOptions) ([]tmdb.SearchResult, error) {
	f.calls = append(f.calls, fmt.Sprintf("%s:%s|%d", kind, q, o.Year))
	if f.err != nil {
		return nil, f.err
	}
	return m[fmt.Sprintf("%s|%d", q, o.Year)], nil
}

func (f *fakeSearcher) SearchMovies(_ context.Context, q string, o tmdb.SearchOptions) ([]tmdb.SearchResult, error) {
	return f.find(f.movies, "movie", q, o)
}

func (f *fakeSearcher) SearchShows(_ context.Context, q string, o tmdb.SearchOptions) ([]tmdb.SearchResult, error) {
	return f.find(f.shows, "tv", q, o)
}

func movie(id int, title, original string, year int) tmdb.SearchResult {
	return tmdb.SearchResult{Kind: tmdb.KindMovie, ID: id, Title: title, OriginalTitle: original, Year: year}
}

func show(id int, title string, year int) tmdb.SearchResult {
	return tmdb.SearchResult{Kind: tmdb.KindShow, ID: id, Title: title, OriginalTitle: title, Year: year}
}

func TestSuggest(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	existing := []store.Request{{ID: 4, Kind: "movie", TMDBID: 192}, {ID: 5, Kind: "tv", TMDBID: 7}}
	rosa := movie(192, "Il nome della rosa", "The Name of the Rose", 1986)
	serie := show(7, "Serie Finta", 2025)

	for _, c := range []struct {
		name   string
		torr   string
		movies map[string][]tmdb.SearchResult
		shows  map[string][]tmdb.SearchResult
		check  func(t *testing.T, sg Suggestion)
	}{
		{"movie with a request", "Il.Nome.Della.Rosa.1986.1080p.BluRay.x264.ITA-GRP",
			map[string][]tmdb.SearchResult{"Il Nome Della Rosa|1986": {rosa, movie(1, "Il nome della rosa 2", "x", 1990)}}, nil,
			func(t *testing.T, sg Suggestion) {
				if sg.Match == nil || sg.Match.TMDBID != 192 || sg.Request == nil || sg.Request.ID != 4 || sg.Target != nil || sg.Note != "" {
					t.Errorf("suggestion = %+v", sg)
				}
			}},
		{"movie without a request", "Altro.Film.2000.1080p.ITA",
			map[string][]tmdb.SearchResult{"Altro Film|2000": {movie(9, "Altro film", "Other", 2000)}}, nil,
			func(t *testing.T, sg Suggestion) {
				if sg.Match == nil || sg.Match.TMDBID != 9 || sg.Request != nil {
					t.Errorf("suggestion = %+v", sg)
				}
			}},
		{"the year search is empty, the one without a year finds it", "Altro.Film.2000.1080p.ITA",
			map[string][]tmdb.SearchResult{"Altro Film|0": {movie(9, "Altro film", "Other", 2001)}}, nil,
			func(t *testing.T, sg Suggestion) {
				if sg.Match == nil || sg.Match.TMDBID != 9 {
					t.Errorf("suggestion = %+v", sg)
				}
			}},
		{"original title matches", "The.Name.of.the.Rose.1986.1080p",
			map[string][]tmdb.SearchResult{"The Name of the Rose|1986": {rosa}}, nil,
			func(t *testing.T, sg Suggestion) {
				if sg.Match == nil || sg.Match.TMDBID != 192 {
					t.Errorf("suggestion = %+v", sg)
				}
			}},
		{"a year far from the name's is no match", "Heat.1995.1080p",
			map[string][]tmdb.SearchResult{"Heat|1995": {movie(1, "Heat", "Heat", 1986), movie(2, "Heat", "Heat", 2010)}}, nil,
			func(t *testing.T, sg Suggestion) {
				if sg.Match != nil || len(sg.Candidates) != 2 || !strings.Contains(sg.Note, "più vicini") {
					t.Errorf("suggestion = %+v", sg)
				}
			}},
		{"two exact titles are ambiguous", "Heat.1080p.ITA",
			map[string][]tmdb.SearchResult{"Heat|0": {movie(1, "Heat", "Heat", 1995), movie(2, "Heat", "Heat", 1986), movie(3, "Heat", "Heat", 2000), movie(4, "Heat", "Heat", 2010)}}, nil,
			func(t *testing.T, sg Suggestion) {
				if sg.Match != nil || sg.Request != nil || len(sg.Candidates) != 3 || !strings.Contains(sg.Note, "scegli tu") {
					t.Errorf("suggestion = %+v", sg)
				}
			}},
		{"nothing found", "Introvabile.2020.1080p",
			nil, nil,
			func(t *testing.T, sg Suggestion) {
				if sg.Match != nil || !strings.Contains(sg.Note, "nessun risultato su TMDB") {
					t.Errorf("suggestion = %+v", sg)
				}
			}},
		{"nothing reads like the name", "Cose.Strane.2020.1080p",
			map[string][]tmdb.SearchResult{"Cose Strane|2020": {movie(1, "Tutt'altro", "x", 2020)}}, nil,
			func(t *testing.T, sg Suggestion) {
				if sg.Match != nil || len(sg.Candidates) != 1 || !strings.Contains(sg.Note, "nessun titolo corrisponde") {
					t.Errorf("suggestion = %+v", sg)
				}
			}},
		{"season pack", "Serie.Finta.S01.1080p.WEB-DL.ITA-GRP",
			nil, map[string][]tmdb.SearchResult{"Serie Finta|0": {serie}},
			func(t *testing.T, sg Suggestion) {
				if sg.Match == nil || sg.Match.Kind != tmdb.KindShow || sg.Request == nil || sg.Request.ID != 5 ||
					sg.Target == nil || sg.Target.Season != 1 || !sg.Target.Pack() {
					t.Errorf("suggestion = %+v", sg)
				}
			}},
		{"episodes", "Serie.Finta.S02E03E04.1080p.ITA",
			nil, map[string][]tmdb.SearchResult{"Serie Finta|0": {serie}},
			func(t *testing.T, sg Suggestion) {
				if sg.Target == nil || sg.Target.Season != 2 || !slices.Equal(sg.Target.Episodes, []int{3, 4}) {
					t.Errorf("suggestion = %+v", sg)
				}
			}},
		{"show with absolute numbering", "Serie.Finta.E03.1080p",
			nil, map[string][]tmdb.SearchResult{"Serie Finta|0": {serie}},
			func(t *testing.T, sg Suggestion) {
				if sg.Match == nil || sg.Target != nil || !strings.Contains(sg.Note, "stagione ed episodi non leggibili") {
					t.Errorf("suggestion = %+v", sg)
				}
			}},
		{"unreadable name", "", nil, nil,
			func(t *testing.T, sg Suggestion) {
				if sg.Match != nil || sg.Note != "nome non leggibile" {
					t.Errorf("suggestion = %+v", sg)
				}
			}},
	} {
		t.Run(c.name, func(t *testing.T) {
			ts := &fakeSearcher{movies: c.movies, shows: c.shows}
			sg, err := suggest(ctx, ts, existing, c.torr)
			if err != nil {
				t.Fatal(err)
			}
			c.check(t, sg)
		})
	}
}

func TestSuggestSearchesTheKindOfTheName(t *testing.T) {
	t.Parallel()
	ts := &fakeSearcher{}
	suggest(context.Background(), ts, nil, "Serie.Finta.S01E01.1080p")
	suggest(context.Background(), ts, nil, "Film.Finto.2001.1080p")
	if want := []string{"tv:Serie Finta|0", "movie:Film Finto|2001", "movie:Film Finto|0"}; !slices.Equal(ts.calls, want) {
		t.Errorf("calls = %v, want %v", ts.calls, want)
	}
}

// A failed TMDB search is a note on that torrent; the others are still listed.
func TestOrphansListsOnlyOrphansAndNeverChangesAnything(t *testing.T) {
	t.Parallel()
	e := newAdoptEnv(t)
	ctx := context.Background()
	linked := e.ours(movieName, 0.5)
	e.mustAdopt(t, AdoptRequest{RequestID: e.movie.ID, Hash: linked})
	orphan := e.ours("Altro.Film.2000.1080p.ITA", 1)
	e.qbt.Entries = append(e.qbt.Entries, notOurs())

	ts := &fakeSearcher{movies: map[string][]tmdb.SearchResult{"Altro Film|2000": {movie(9, "Altro film", "Other", 2000)}}}
	got, err := e.svc.Orphans(ctx, ts)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Torrent.Hash != orphan || got[0].Suggestion.Match == nil || got[0].Suggestion.Match.TMDBID != 9 {
		t.Fatalf("orphans = %+v", got)
	}
	if len(e.qbt.deletes) != 0 || len(e.qbt.added) != 0 {
		t.Errorf("qBittorrent changed: deletes %v, added %v", e.qbt.deletes, e.qbt.added)
	}
	if gs, _ := e.st.Grabs(ctx, e.movie.ID); len(gs) != 1 {
		t.Errorf("grabs = %+v, listing orphans must not link anything", gs)
	}

	ts.err = tmdb.ErrNoToken
	got, err = e.svc.Orphans(ctx, ts)
	if err != nil || len(got) != 1 || got[0].Suggestion.Match != nil || !strings.Contains(got[0].Suggestion.Note, "TMDB_READ_TOKEN") {
		t.Errorf("without a token: %+v, %v", got, err)
	}
	ts.err = errors.New("boom")
	got, _ = e.svc.Orphans(ctx, ts)
	if len(got) != 1 || !strings.Contains(got[0].Suggestion.Note, "non riuscita") {
		t.Errorf("TMDB down: %+v", got)
	}
}

func notOurs() downloadtest.Entry {
	return downloadtest.Theirs(download.Torrent{Hash: strings.Repeat("9", 40), Name: "Film.Di.Radarr.2010", Progress: 1})
}
