package find

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/tmdb"
)

var now = time.Date(2026, 10, 30, 0, 0, 0, 0, time.UTC)

func TestSplitYear(t *testing.T) {
	cases := []struct {
		in, text string
		year     int
	}{
		{"spiderman 2002", "spiderman", 2002},
		{"Dune (2021)", "Dune", 2021},
		{"  dune   2021 ", "dune", 2021},
		{"1917", "1917", 0},                           // only a year: it is the title
		{"2012", "2012", 0},                           // same
		{"Blade Runner 2049", "Blade Runner 2049", 0}, // not a year of ours
		{"spider man brand new day", "spider man brand new day", 0},
		{"Fahrenheit 451", "Fahrenheit 451", 0},
		{"matrix 1999 reloaded", "matrix 1999 reloaded", 0}, // a year in the middle stays
		{"film 1850", "film 1850", 0},
		{"film 2031", "film 2031", 0}, // too far ahead
		{"film 2028", "film", 2028},
	}
	for _, c := range cases {
		text, year := SplitYear(c.in, now)
		if text != c.text || year != c.year {
			t.Errorf("SplitYear(%q) = %q, %d; want %q, %d", c.in, text, year, c.text, c.year)
		}
	}
}

func TestMatchTiers(t *testing.T) {
	r := func(title, original string) tmdb.SearchResult {
		return tmdb.SearchResult{Title: title, OriginalTitle: original}
	}
	cases := []struct {
		text string
		res  tmdb.SearchResult
		want int
	}{
		{"spider man brand new day", r("Spider-Man: Brand New Day", "Spider-Man: Brand New Day"), TierExact},
		{"spiderman brand new day", r("Spider-Man: Brand New Day", ""), TierExact}, // run together
		{"Il nome della rosa", r("Il nome della rosa", "The Name of the Rose"), TierExact},
		{"name of the rose", r("Il nome della rosa", "The Name of the Rose"), TierWords}, // inside the original title
		{"spider man", r("Spider-Man: Brand New Day", ""), TierWords},
		{"spiderman", r("Spider-Man 2", ""), TierPart},
		{"spider man brand new day", r("スパイダーマン", "スパイダーマン"), TierNone},
		{"spider man brand new day", r("Spider-Man", "Spider-Man"), TierNone}, // fewer words than searched: not a match
		{"amelie", r("Il favoloso mondo di Amélie", "Le Fabuleux Destin d'Amélie Poulain"), TierWords},
	}
	for _, c := range cases {
		if got := Match(c.text, c.res); got != c.want {
			t.Errorf("Match(%q, %q/%q) = %d, want %d", c.text, c.res.Title, c.res.OriginalTitle, got, c.want)
		}
	}
}

// A fake TMDB with pages of 20 results per kind.
type pager struct {
	mu     sync.Mutex
	calls  []string
	movies []tmdb.SearchResult
	shows  []tmdb.SearchResult
	err    error
}

func (p *pager) SearchPage(_ context.Context, kind tmdb.Kind, q string, o tmdb.SearchOptions) (tmdb.SearchPage, error) {
	p.mu.Lock()
	p.calls = append(p.calls, fmt.Sprintf("%s p%d y%d", kind, max(o.Page, 1), o.Year))
	p.mu.Unlock()
	if p.err != nil {
		return tmdb.SearchPage{}, p.err
	}
	src := p.movies
	if kind == tmdb.KindShow {
		src = p.shows
	}
	page := max(o.Page, 1)
	total := (len(src) + 19) / 20
	lo, hi := (page-1)*20, min(page*20, len(src))
	if lo > hi {
		lo = hi
	}
	return tmdb.SearchPage{Results: src[lo:hi], Page: page, TotalPages: total}, nil
}

func res(kind tmdb.Kind, id int, title string, year int, pop float64, lang string) tmdb.SearchResult {
	return tmdb.SearchResult{Kind: kind, ID: id, Title: title, OriginalTitle: title, Year: year, Popularity: pop, PosterPath: "/p.jpg",
		VoteCount: 10, VoteAverage: 6, OriginalLanguage: lang, ReleaseDate: time.Date(max(year, 1), 6, 1, 0, 0, 0, 0, time.UTC)}
}

func titlesOf(items []Item) []string {
	var out []string
	for _, it := range items {
		out = append(out, it.Title)
	}
	return out
}

func TestRunRanksTheTitleMatchBeforePopularity(t *testing.T) {
	p := &pager{movies: []tmdb.SearchResult{
		res(tmdb.KindMovie, 1, "スパイダーマン", 1978, 90, "ja"),
		res(tmdb.KindMovie, 2, "Spider-Man: Brand New Day", 2026, 40, "en"),
		res(tmdb.KindMovie, 3, "Spider-Man", 2002, 70, "en"),
		res(tmdb.KindMovie, 4, "Brand New Day", 2010, 5, "en"),
	}}
	got, err := Run(context.Background(), p, Query{Text: "spider man brand new day"}, 3, 20)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"Spider-Man: Brand New Day", "Brand New Day", "スパイダーマン", "Spider-Man"}
	_ = want
	if g := titlesOf(got.Items); g[0] != "Spider-Man: Brand New Day" {
		t.Errorf("order = %v", g)
	}
	// Those that do not match at all follow, the most popular first.
	g := titlesOf(got.Items)
	if g[1] != "スパイダーマン" || g[2] != "Spider-Man" {
		t.Errorf("order = %v", g)
	}
	if got.Items[0].Tier != TierExact || got.Items[len(g)-1].Tier != TierNone {
		t.Errorf("tiers = %+v", got.Items)
	}
}

func TestRunHidesNoiseAndAppliesFilters(t *testing.T) {
	noPosterNoVotes := res(tmdb.KindMovie, 9, "Rosa fantasma", 2020, 1, "it")
	noPosterNoVotes.PosterPath, noPosterNoVotes.VoteCount = "", 0
	noPoster := res(tmdb.KindMovie, 8, "Rosa senza locandina", 2020, 1, "it")
	noPoster.PosterPath = ""
	p := &pager{
		movies: []tmdb.SearchResult{
			res(tmdb.KindMovie, 1, "Rosa 2002", 2002, 50, "en"),
			res(tmdb.KindMovie, 2, "Rosa italiana", 2010, 30, "it"),
			res(tmdb.KindMovie, 3, "Rosa giapponese", 2015, 20, "ja"),
			noPosterNoVotes, noPoster,
		},
		shows: []tmdb.SearchResult{res(tmdb.KindShow, 4, "Rosa serie", 2018, 60, "en")},
	}
	ctx := context.Background()
	all, _ := Run(ctx, p, Query{Text: "rosa"}, 1, 20)
	for _, it := range all.Items {
		if it.ID == 9 {
			t.Errorf("a result with no poster and no votes is shown")
		}
	}
	if len(all.Items) != 5 { // 6 minus the ghost; the one with votes but no poster stays
		t.Errorf("results = %v", titlesOf(all.Items))
	}

	check := func(name string, q Query, want ...string) {
		t.Helper()
		q.Text = "rosa"
		got, err := Run(ctx, p, q, 1, 20)
		if err != nil {
			t.Fatal(err)
		}
		if g := fmt.Sprint(titlesOf(got.Items)); g != fmt.Sprint(want) {
			t.Errorf("%s: %s, want %v", name, g, want)
		}
	}
	check("movies", Query{Kind: tmdb.KindMovie}, "Rosa 2002", "Rosa italiana", "Rosa giapponese", "Rosa senza locandina")
	check("shows", Query{Kind: tmdb.KindShow}, "Rosa serie")
	check("italian", Query{Lang: LangIt}, "Rosa italiana", "Rosa senza locandina")
	check("english", Query{Lang: LangEn}, "Rosa serie", "Rosa 2002")
	check("other", Query{Lang: LangOther}, "Rosa giapponese")
	check("year", Query{Year: 2010}, "Rosa italiana")
	check("range", Query{YearFrom: 2010, YearTo: 2016}, "Rosa italiana", "Rosa giapponese")
	check("from", Query{YearFrom: 2016}, "Rosa serie", "Rosa senza locandina")
	check("newest", Query{Order: OrderNewest, Kind: tmdb.KindMovie}, "Rosa senza locandina", "Rosa giapponese", "Rosa italiana", "Rosa 2002")
	check("popularity", Query{Order: OrderPopularity}, "Rosa serie", "Rosa 2002", "Rosa italiana", "Rosa giapponese", "Rosa senza locandina")
}

func TestRunRatingOrderPutsUnvotedLast(t *testing.T) {
	a := res(tmdb.KindMovie, 1, "Rosa A", 2000, 1, "it")
	a.VoteAverage, a.VoteCount = 8.1, 500
	b := res(tmdb.KindMovie, 2, "Rosa B", 2000, 9, "it")
	b.VoteAverage, b.VoteCount = 0, 0
	c := res(tmdb.KindMovie, 3, "Rosa C", 2000, 5, "it")
	c.VoteAverage, c.VoteCount = 6.5, 40
	got, _ := Run(context.Background(), &pager{movies: []tmdb.SearchResult{b, c, a}}, Query{Text: "rosa", Order: OrderRating}, 1, 20)
	if g := fmt.Sprint(titlesOf(got.Items)); g != "[Rosa A Rosa C Rosa B]" {
		t.Errorf("order = %s", g)
	}
}

// More pages are read only when the first ones do not give enough.
func TestRunReadsMorePagesOnlyIfNeeded(t *testing.T) {
	var movies []tmdb.SearchResult
	for i := 0; i < 70; i++ {
		lang := "en"
		if i%10 == 0 {
			lang = "it"
		}
		movies = append(movies, res(tmdb.KindMovie, i+1, fmt.Sprintf("Film %d", i), 2000+i%20, float64(100-i), lang))
	}
	ctx := context.Background()

	p := &pager{movies: movies}
	got, _ := Run(ctx, p, Query{Text: "film", Kind: tmdb.KindMovie}, 3, 20)
	if got.Pages != 1 || len(p.calls) != 1 || !got.More {
		t.Errorf("no filter: pages %d, calls %v, more %v", got.Pages, p.calls, got.More)
	}

	// Italian is one in ten: the first page gives 2, so it goes on up to the limit.
	p = &pager{movies: movies}
	got, _ = Run(ctx, p, Query{Text: "film", Kind: tmdb.KindMovie, Lang: LangIt}, 3, 20)
	if got.Pages != 3 || len(p.calls) != 3 || len(got.Items) != 6 || !got.More {
		t.Errorf("filtered: pages %d, calls %v, results %d, more %v", got.Pages, p.calls, len(got.Items), got.More)
	}

	// Stops when TMDB has no more.
	p = &pager{movies: movies[:25]}
	got, _ = Run(ctx, p, Query{Text: "film", Kind: tmdb.KindMovie, Lang: LangIt}, 5, 20)
	if got.Pages != 2 || got.More {
		t.Errorf("end of results: pages %d more %v", got.Pages, got.More)
	}

	// An exact year goes to TMDB.
	p = &pager{movies: movies}
	Run(ctx, p, Query{Text: "film", Kind: tmdb.KindMovie, Year: 2005}, 1, 20)
	if p.calls[0] != "movie p1 y2005" {
		t.Errorf("calls = %v", p.calls)
	}
}

func TestRunErrorsAndEmptyText(t *testing.T) {
	if _, err := Run(context.Background(), &pager{err: fmt.Errorf("down")}, Query{Text: "x y"}, 1, 20); err == nil {
		t.Error("no error from a failing TMDB")
	}
	if _, err := Run(context.Background(), &pager{}, Query{Text: "  "}, 1, 20); err == nil {
		t.Error("no error for an empty search")
	}
}
