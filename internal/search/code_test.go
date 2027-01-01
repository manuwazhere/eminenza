package search

import (
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/absolute"
	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/release"
)

// Every release the filters leave out carries the code of its reason, one
// per case, with the Italian reason it always had (message 426, B-a).
func TestEveryLeftOutReleaseHasTheCodeOfItsReason(t *testing.T) {
	const gib = 1 << 30
	duck := map[int]int{1: 65, 2: 10, 3: 18, 4: 7}
	series := func(free ...int) *Series {
		f := map[int]bool{}
		for _, n := range free {
			f[n] = true
		}
		return &Series{Episodes: duck, Free: f, Asked: map[int]bool{1: true, 2: true, 3: true, 4: true}}
	}
	tv1 := indexer.Query{TV: true, Season: 1}
	movie := indexer.Query{Year: 2003}
	cases := []struct {
		name   string
		title  string
		size   int64
		cats   []int
		q      indexer.Query
		opts   Options
		code   Code
		reason string // the start of the reason
	}{
		{"category", "DuckTales.S01E01.ITA.1080p.WEB-DL.x264", gib, []int{3000}, indexer.Query{TV: true, Season: 1, Episode: 1}, Options{}, CodeCategory, "categoria 3000 (audio)"},
		{"size unknown", "DuckTales.S01E01.ITA.1080p.WEB-DL.x264", 0, nil, indexer.Query{TV: true, Season: 1, Episode: 1}, Options{}, CodeSizeUnknown, "dimensione sconosciuta"},
		{"size small", "DuckTales.S01E01.ITA.1080p.WEB-DL.x264", 10 << 20, nil, indexer.Query{TV: true, Season: 1, Episode: 1}, Options{}, CodeSizeSmall, "dimensione 10 MiB, sotto i 50 MiB"},
		{"other title", "Topolino.S01E01.ITA.1080p.WEB-DL.x264", gib, nil, indexer.Query{TV: true, Season: 1, Episode: 1}, Options{}, CodeOtherTitle, "nessun nome cercato"},
		{"pack unsupported", "DuckTales.S01-S03.ITA.1080p.WEB-DL.x264", 30 * gib, nil, tv1, Options{}, CodePackUnsupported, "pacchetto di più stagioni (S01-S03): non supportato"},
		{"pack unknown season", "DuckTales.S01-S06.ITA.1080p.WEB-DL.x264", 30 * gib, nil, tv1, Options{Series: series(1, 2, 3, 4)}, CodePackUnknownSeason, "serie completa (S01-S06): TMDB non ha"},
		{"pack for an episode", "DuckTales.S01-S04.ITA.1080p.WEB-DL.x264", 30 * gib, nil, indexer.Query{TV: true, Season: 1, Episode: 5}, Options{Series: series(1, 2, 3, 4)}, CodePackEpisode, "serie completa · S01-S04 · 100 puntate: si cerca S01E05"},
		{"pack without the season", "DuckTales.S01-S03.ITA.1080p.WEB-DL.x264", 30 * gib, nil, indexer.Query{TV: true, Season: 4}, Options{Series: series(1, 2, 3, 4)}, CodePackOtherSeason, "serie completa · S01-S03 · 93 puntate: si cerca la stagione 4"},
		{"pack with the season taken", "DuckTales.S01-S04.ITA.1080p.WEB-DL.x264", 30 * gib, nil, tv1, Options{Series: series(2, 3, 4)}, CodePackTaken, "serie completa · S01-S04 · 100 puntate: la stagione 1 non è nella richiesta"},
		{"pack with another season taken", "DuckTales.S01-S04.ITA.1080p.WEB-DL.x264", 30 * gib, nil, tv1, Options{Series: series(1, 3, 4)}, CodePackTaken, "serie completa · S01-S04 · 100 puntate: la stagione 2 non è nella richiesta"},
		{"pack of another year", "DuckTales.2017.S01-S04.ITA.1080p.WEB-DL.x264", 30 * gib, nil, tv1, Options{Series: series(1, 2, 3, 4), FirstYear: 1987, LastYear: 1990}, CodeYearOutside, "anno 2017 nel nome, la serie è del 1987-1990"},
		{"no episode", "DuckTales.ITA.1080p.WEB-DL.x264", gib, nil, tv1, Options{}, CodeNoEpisode, "non indica stagione ed episodio"},
		{"episode of another year", "DuckTales.2017.S01E01.ITA.1080p.WEB-DL.x264", gib, nil, indexer.Query{TV: true, Season: 1, Episode: 1}, Options{FirstYear: 1987, LastYear: 1990}, CodeYearOutside, "anno 2017 nel nome, la serie è del 1987-1990"},
		{"the title of another episode", "DuckTales.S01E02.Le.nozze.ITA.1080p.WEB-DL.x264", gib, nil, indexer.Query{TV: true, Season: 1, Episode: 2}, Options{Titles: someTitles}, CodeOtherEpisodeTitle, "il titolo è quello della S01E03"},
		{"unknown episode", "DuckTales.S01E11.ITA.1080p.WEB-DL.x264", gib, nil, tv1, Options{KnownEpisodes: []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}}, CodeUnknownEpisode, "contiene E11, TMDB ne ha 10"},
		{"partial pack", "DuckTales.S01E01-E06.ITA.1080p.WEB-DL.x264", 6 * gib, nil, tv1, Options{SeasonEpisodes: 10}, CodePartialPack, "pacchetto parziale (6 di 10 episodi)"},
		{"season 0 pack", "DuckTales.S00.ITA.1080p.WEB-DL.x264", 6 * gib, nil, indexer.Query{TV: true, Season: 0, Episode: 5}, Options{}, CodeSeason0Pack, "pacchetto della stagione 0"},
		{"season 0 untagged", "DuckTales.E05.ITA.1080p.WEB-DL.x264", gib, nil, indexer.Query{TV: true, Season: 0, Episode: 5}, Options{}, CodeSeason0Untagged, "non indica la stagione 0"},
		{"wrong episode", "DuckTales.S02E03.ITA.1080p.WEB-DL.x264", gib, nil, indexer.Query{TV: true, Season: 1, Episode: 5}, Options{}, CodeWrongEpisode, "contiene S02E03, cercato S01E05"},
		{"namesake", "DuckTales.S01E05.ITA.1080p.WEB-DL.x264", gib, nil, indexer.Query{TV: true, Season: 1, Episode: 5}, Options{Namesakes: []Namesake{duck17}}, CodeNamesake, "nome senza anno, può essere DuckTales (2017)"},
		{"movie is a show of seasons", "Il.Film.S01-S03.ITA.1080p.WEB-DL.x264", gib, nil, movie, Options{}, CodeMovieIsShow, "è una serie con più stagioni"},
		{"movie is an episode", "Il.Film.E03.ITA.1080p.WEB-DL.x264", gib, nil, movie, Options{}, CodeMovieIsShow, "è una puntata di una serie"},
		{"movie is a season", "Il.Film.S01.ITA.1080p.WEB-DL.x264", gib, nil, movie, Options{}, CodeMovieIsShow, "è una serie (stagione 1)"},
		{"movie of another year", "Il.Film.1999.ITA.1080p.WEB-DL.x264", gib, nil, movie, Options{}, CodeYearOff, "anno 1999, cercato 2003"},
		{"no year, loose", "Altro.Il.Film.ITA.1080p.WEB-DL.x264", gib, nil, movie, Options{}, CodeNoYearLoose, "anno mancante e titolo letto"},
		{"no year, loose, true", "Altro.Il.Film.ITA.1080p.WEB-DL.x264", gib, nil, movie, Options{NoYear: config.NoYearTrue}, CodeNoYearLoose, "anno mancante e titolo letto"},
		{"no year, small", "Il.Film.ITA.1080p.WEB-DL.x264", 400 << 20, nil, movie, Options{}, CodeNoYearSmall, "anno mancante e dimensione 400 MiB sotto i 600 MiB"},
		{"no year, false", "Il.Film.ITA.1080p.WEB-DL.x264", gib, nil, movie, Options{NoYear: config.NoYearFalse}, CodeNoYearOff, "anno mancante nel nome (ALLOW_NO_YEAR=false)"},
	}
	seen := map[Code]bool{}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			names := []string{"DuckTales"}
			if !c.q.TV {
				names = []string{"Il Film"}
			}
			rel := indexer.Release{Title: c.title, InfoHash: "h", Size: c.size, Categories: c.cats}
			r := Evaluate([]indexer.Release{rel}, names, "en", c.q, profile(t), c.opts)
			if len(r.Unmatched) != 1 {
				t.Fatalf("unmatched = %+v, decisions = %+v: want the release left out", r.Unmatched, r.Decisions)
			}
			u := r.Unmatched[0]
			if u.Code != c.code || !strings.HasPrefix(u.Reason, c.reason) {
				t.Errorf("code %q, reason %q; want %q and a reason starting %q", u.Code, u.Reason, c.code, c.reason)
			}
		})
		seen[c.code] = true
	}
	for _, c := range []Code{CodeCategory, CodeSizeUnknown, CodeSizeSmall, CodeOtherTitle, CodePackUnsupported, CodePackUnknownSeason,
		CodePackEpisode, CodePackOtherSeason, CodePackTaken, CodeYearOutside, CodeNoEpisode, CodeUnknownEpisode, CodeOtherEpisodeTitle, CodePartialPack,
		CodeSeason0Pack, CodeSeason0Untagged, CodeWrongEpisode, CodeNamesake, CodeMovieIsShow, CodeYearOff, CodeNoYearLoose,
		CodeNoYearSmall, CodeNoYearOff} {
		if !seen[c] {
			t.Errorf("no case for code %q", c)
		}
	}
}

// A release kept by the filters has no code, even with a note.
func TestAKeptReleaseHasNoCode(t *testing.T) {
	rel := indexer.Release{Title: "Il.Film.ITA.1080p.WEB-DL.x264", InfoHash: "h", Size: 1 << 30}
	code, reason, note := filter(rel, release.Parse(rel.Title), []string{"Il Film"}, indexer.Query{Year: 2003}, Options{})
	if code != "" || reason != "" || note == "" {
		t.Errorf("code %q, reason %q, note %q: want only the note", code, reason, note)
	}
}

// A category the site has and that could not be read leaves the release out
// of the choice, with its reason: it could be a book or a game. One the
// definition does not give keeps it, as before.
func TestCategoryNotRead(t *testing.T) {
	rel := indexer.Release{Title: "Il.Film.2003.ITA.1080p.WEB-DL.x264", InfoHash: "h", Size: 4 << 30}
	q := indexer.Query{Year: 2003}
	if r := Evaluate([]indexer.Release{rel}, []string{"Il Film"}, "en", q, profile(t), Options{}); len(r.Unmatched) != 0 {
		t.Errorf("without categories: %+v", r.Unmatched)
	}
	rel.NoCategory = true
	r := Evaluate([]indexer.Release{rel}, []string{"Il Film"}, "en", q, profile(t), Options{})
	if len(r.Unmatched) != 1 || r.Unmatched[0].Code != CodeCategory || r.Unmatched[0].Reason != "categoria sconosciuta: non letta dall'indexer" {
		t.Errorf("category not read: %+v", r.Unmatched)
	}
}

// someTitles are episodes of the show with their titles; those of the last are
// not known.
var someTitles = []absolute.Entry{{Season: 1, Episode: 1, Titles: []string{"DuckTales"}}, {Season: 1, Episode: 2, Titles: []string{"La lettera rubata"}},
	{Season: 1, Episode: 3, Titles: []string{"Le nozze", "The Wedding"}}, {Season: 1, Episode: 4}}

// A title says nothing against the number when it is its own, unknown, the name
// of the show, or when those of the episode are not known.
func TestTheTitlesThatLeaveARelease(t *testing.T) {
	for name, want := range map[string]Code{
		"DuckTales.S01E03.Le.nozze.ITA.1080p.WEB-DL.x264":             "",
		"DuckTales.S01E03.The.Wedding.ITA.1080p.WEB-DL.x264":          "",
		"DuckTales.S01E02.Tutt.altra.cosa.ITA.1080p.WEB-DL.x264":      "",
		"DuckTales.S01E02.DuckTales.ITA.1080p.WEB-DL.x264":            "",
		"DuckTales.S01E02.ITA.1080p.WEB-DL.x264":                      "",
		"DuckTales.S01E04.Le.nozze.ITA.1080p.WEB-DL.x264":             "",
		"DuckTales.S01E02.The.Wedding.iTALiAN.MULTi.1080p.WEB.x264-G": CodeOtherEpisodeTitle,
	} {
		info := release.Parse(name)
		code, reason, _ := filter(indexer.Release{Title: name, InfoHash: "h", Size: 1 << 30}, info, []string{"DuckTales"},
			indexer.Query{TV: true, Season: 1, Episode: info.Episodes[0]}, Options{Titles: someTitles})
		if code != want {
			t.Errorf("%s: code %q (%s), want %q", name, code, reason, want)
		}
	}
}
