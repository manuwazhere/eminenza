// Package find turns a search typed by a person into a list of titles worth
// showing: the words that mean a year are taken out, the results of TMDB are
// ranked by how well their title matches, the ones that are only noise are
// hidden, and the person's filters are applied. It is pure apart from the
// reading of the pages, which a Pager does.
package find

import (
	"context"
	"errors"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/manuwazhere/eminenza/internal/titles"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// Orders of the results.
const (
	OrderRelevance  = "rilevanza"
	OrderPopularity = "popolarita"
	OrderNewest     = "recenti"
	OrderRating     = "voto"
)

// Original languages a person can filter by.
const (
	LangIt    = "it"
	LangEn    = "en"
	LangOther = "altra"
)

// Query is a search with its filters.
type Query struct {
	Text     string // what is searched, without the year taken out of it
	Kind     tmdb.Kind
	Year     int // exactly this year; 0 for any
	YearFrom int // from this year; 0 for no limit
	YearTo   int // up to this year; 0 for no limit
	Lang     string
	Order    string
}

// Year words: a year of cinema and television that cannot be part of a title
// by accident ("Blade Runner 2049" is not a year, "1984" alone is a title).
func plausibleYear(n int, now time.Time) bool { return n >= 1900 && n <= now.Year()+2 }

// SplitYear takes a year out of the end of the text ("spiderman 2002",
// "Dune (2021)"), leaving the title. The text is left alone when it is only a
// year, or when there is no year at its end. A title that ends with a number
// that looks like a year ("Wonder Woman 1984") is why the caller must be
// ready to search again with the whole text.
func SplitYear(raw string, now time.Time) (text string, year int) {
	text = strings.TrimSpace(raw)
	fields := strings.Fields(text)
	if len(fields) < 2 {
		return text, 0
	}
	last := strings.Trim(fields[len(fields)-1], "()[]")
	n, err := strconv.Atoi(last)
	if err != nil || len(last) != 4 || !plausibleYear(n, now) {
		return text, 0
	}
	return strings.Join(fields[:len(fields)-1], " "), n
}

// Tiers of how well a title matches the words searched.
const (
	TierNone  = 0 // nothing alike: TMDB found it through another title or a description
	TierPart  = 1 // the words run together are inside the title ("spiderman" in "Spider-Man")
	TierWords = 2 // every word searched is a whole word of the title
	TierExact = 3 // the title is what was searched
)

// Match says how well the title (or the original title) of r matches text.
func Match(text string, r tmdb.SearchResult) int {
	q := titles.QueryText(text)
	if q == "" {
		return TierNone
	}
	best := TierNone
	for _, t := range []string{r.Title, r.OriginalTitle} {
		if t = titles.QueryText(t); t == "" {
			continue
		}
		best = max(best, matchOne(q, t))
	}
	return best
}

func matchOne(q, t string) int {
	if q == t || strings.ReplaceAll(q, " ", "") == strings.ReplaceAll(t, " ", "") {
		return TierExact
	}
	have := map[string]bool{}
	for _, w := range strings.Fields(t) {
		have[w] = true
	}
	all := true
	for _, w := range strings.Fields(q) {
		if !have[w] {
			all = false
			break
		}
	}
	if all {
		return TierWords
	}
	if strings.Contains(strings.ReplaceAll(t, " ", ""), strings.ReplaceAll(q, " ", "")) {
		return TierPart
	}
	return TierNone
}

// Noise reports a result nobody asks for: no poster and no vote at all.
func Noise(r tmdb.SearchResult) bool { return r.PosterPath == "" && r.VoteCount == 0 }

// Keep applies the filters of the query to a result.
func (q Query) Keep(r tmdb.SearchResult) bool {
	if q.Kind != "" && r.Kind != q.Kind {
		return false
	}
	switch {
	case q.Year > 0:
		if r.Year != q.Year {
			return false
		}
	default:
		if q.YearFrom > 0 && (r.Year == 0 || r.Year < q.YearFrom) {
			return false
		}
		if q.YearTo > 0 && (r.Year == 0 || r.Year > q.YearTo) {
			return false
		}
	}
	switch q.Lang {
	case LangIt:
		return r.OriginalLanguage == "it"
	case LangEn:
		return r.OriginalLanguage == "en"
	case LangOther:
		return r.OriginalLanguage != "" && r.OriginalLanguage != "it" && r.OriginalLanguage != "en"
	}
	return true
}

// Item is a result with how well it matches.
type Item struct {
	tmdb.SearchResult
	Tier int
}

// Rank sorts the results as the query's order says. By relevance the better
// matches of the title come first and, inside a tier, the more popular ones;
// the other orders ignore the match.
func (q Query) Rank(items []Item) {
	less := func(a, b Item) bool { return a.Popularity > b.Popularity }
	switch q.Order {
	case OrderPopularity:
	case OrderNewest:
		less = func(a, b Item) bool {
			switch {
			case a.ReleaseDate.IsZero() != b.ReleaseDate.IsZero():
				return !a.ReleaseDate.IsZero()
			case !a.ReleaseDate.Equal(b.ReleaseDate):
				return a.ReleaseDate.After(b.ReleaseDate)
			}
			return a.Popularity > b.Popularity
		}
	case OrderRating:
		less = func(a, b Item) bool {
			switch {
			case (a.VoteCount == 0) != (b.VoteCount == 0):
				return a.VoteCount > 0
			case a.VoteAverage != b.VoteAverage:
				return a.VoteAverage > b.VoteAverage
			}
			return a.VoteCount > b.VoteCount
		}
	default:
		sort.SliceStable(items, func(i, j int) bool {
			if items[i].Tier != items[j].Tier {
				return items[i].Tier > items[j].Tier
			}
			return less(items[i], items[j])
		})
		return
	}
	sort.SliceStable(items, func(i, j int) bool { return less(items[i], items[j]) })
}

// Pager reads one page of the search of a kind (the cache of TMDB is one).
type Pager interface {
	SearchPage(ctx context.Context, kind tmdb.Kind, query string, opts tmdb.SearchOptions) (tmdb.SearchPage, error)
}

// Result is a search done.
type Result struct {
	Items []Item
	Pages int  // pages read for each kind
	More  bool // TMDB has more pages than were read
}

// Run reads pages of results for movies and shows (only the kind asked for,
// when the query names one) until at least enough results pass the filters,
// TMDB has no more pages or maxPages were read. An exact year is given to
// TMDB, which then looks for that year only.
func Run(ctx context.Context, p Pager, q Query, maxPages, enough int) (Result, error) {
	if strings.TrimSpace(q.Text) == "" {
		return Result{}, errors.New("empty search")
	}
	kinds := []tmdb.Kind{tmdb.KindMovie, tmdb.KindShow}
	if q.Kind != "" {
		kinds = []tmdb.Kind{q.Kind}
	}
	var all []tmdb.SearchResult
	more := map[tmdb.Kind]bool{}
	for _, k := range kinds {
		more[k] = true
	}
	pages := 0
	var out []Item
	for page := 1; page <= maxPages; page++ {
		var wg sync.WaitGroup
		got := make([]tmdb.SearchPage, len(kinds))
		errs := make([]error, len(kinds))
		for i, k := range kinds {
			if !more[k] {
				continue
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				got[i], errs[i] = p.SearchPage(ctx, k, q.Text, tmdb.SearchOptions{Year: q.Year, Page: page})
			}()
		}
		wg.Wait()
		if err := errors.Join(errs...); err != nil {
			return Result{}, err
		}
		pages = page
		for i, k := range kinds {
			if !more[k] {
				continue
			}
			all = append(all, got[i].Results...)
			more[k] = got[i].More()
		}
		out = out[:0]
		for _, r := range all {
			if !Noise(r) && q.Keep(r) {
				out = append(out, Item{SearchResult: r, Tier: Match(q.Text, r)})
			}
		}
		if len(out) >= enough || !anyMore(more) {
			break
		}
	}
	q.Rank(out)
	return Result{Items: out, Pages: pages, More: anyMore(more)}, nil
}

func anyMore(m map[tmdb.Kind]bool) bool {
	for _, v := range m {
		if v {
			return true
		}
	}
	return false
}
