package requests

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/release"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/titles"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// TitleSearcher is the part of the TMDB client the suggestions use.
type TitleSearcher interface {
	SearchMovies(ctx context.Context, query string, opts tmdb.SearchOptions) ([]tmdb.SearchResult, error)
	SearchShows(ctx context.Context, query string, opts tmdb.SearchOptions) ([]tmdb.SearchResult, error)
}

// Candidate is a title found on TMDB for the name of a torrent.
type Candidate struct {
	Kind   tmdb.Kind
	TMDBID int
	Title  string
	Year   int
}

func (c Candidate) String() string {
	kind := "film"
	if c.Kind == tmdb.KindShow {
		kind = "serie"
	}
	title := c.Title
	if c.Year > 0 {
		title += fmt.Sprintf(" (%d)", c.Year)
	}
	return fmt.Sprintf("%s, %s, TMDB %d", title, kind, c.TMDBID)
}

// Suggestion is what the name of an orphan torrent suggests. It is only a
// suggestion: linking the torrent always needs the user's confirmation.
type Suggestion struct {
	Match      *Candidate     // the one title that fits; nil when none or several do
	Candidates []Candidate    // several titles fit (at most 3), or the closest ones
	Request    *store.Request // the existing request for Match; nil when there is none
	Target     *AdoptTarget   // shows: season and episodes read from the name; nil when not readable
	Note       string         // in Italian: why there is no match, or what is missing
}

// Orphan is a torrent in our category that no request has, with the
// suggestion calculated from its name.
type Orphan struct {
	Torrent    download.Torrent
	Suggestion Suggestion
}

// OrphanTorrents lists the torrents of our category that no request has,
// without any suggestion: it asks qBittorrent and the database, nothing else.
func (s *Service) OrphanTorrents(ctx context.Context) ([]download.Torrent, error) {
	torrents, err := s.Torrents.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("list torrents: %w", err)
	}
	var orphans []download.Torrent
	for _, t := range torrents {
		ids, err := s.Store.RequestsWithHashes(ctx, t.IDs()...)
		if err != nil {
			return nil, err
		}
		if len(ids) == 0 {
			orphans = append(orphans, t)
		}
	}
	return orphans, nil
}

// Orphans lists the torrents of our category that no request has, with a
// suggestion each. Nothing is changed.
func (s *Service) Orphans(ctx context.Context, ts TitleSearcher) ([]Orphan, error) {
	orphans, err := s.OrphanTorrents(ctx)
	if err != nil {
		return nil, err
	}
	return s.Suggest(ctx, ts, orphans)
}

// Suggest calculates the suggestion for each orphan torrent: it reads title,
// year, season and episodes from the name and searches TMDB for them. A
// search that fails is a note on that torrent, not an error.
func (s *Service) Suggest(ctx context.Context, ts TitleSearcher, orphans []download.Torrent) ([]Orphan, error) {
	reqs, err := s.Store.Requests(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Orphan, 0, len(orphans))
	for _, t := range orphans {
		sg, err := suggest(ctx, ts, reqs, t.Name)
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		if err != nil {
			s.log().Warn("cannot search TMDB for an orphan torrent", "name", t.Name, "err", err)
			sg.Note = tmdbNote(err)
		}
		out = append(out, Orphan{Torrent: t, Suggestion: sg})
	}
	return out, nil
}

func tmdbNote(err error) string {
	if errors.Is(err, tmdb.ErrNoToken) {
		return "ricerca TMDB non possibile: TMDB_READ_TOKEN non impostato"
	}
	return "ricerca TMDB non riuscita (vedi il log)"
}

// suggest finds the title of a torrent name on TMDB.
func suggest(ctx context.Context, ts TitleSearcher, reqs []store.Request, name string) (Suggestion, error) {
	var sg Suggestion
	info := release.Parse(name)
	if info.Title == "" {
		sg.Note = "nome non leggibile"
		return sg, nil
	}
	kind := tmdb.KindMovie
	if info.TV {
		kind = tmdb.KindShow
		switch {
		case info.Season != 0:
			sg.Target = &AdoptTarget{Season: info.Season, Episodes: sortedCopy(info.Episodes)}
		case release.SpecialEpisodes(name) != nil: // S00E05: a special
			sg.Target = &AdoptTarget{Episodes: sortedCopy(release.SpecialEpisodes(name)), Kind: TargetSpecial}
		}
	}
	results, err := searchTitle(ctx, ts, kind, append([]string{info.Title}, info.AltTitles...), info.Year)
	if err != nil {
		return sg, err
	}
	if len(results) == 0 {
		sg.Note = fmt.Sprintf("nessun risultato su TMDB per «%s»", info.Title)
		return sg, nil
	}

	// TMDB search is loose: only a title that reads like the name counts.
	want := []string{titles.Key(info.Title)}
	for _, a := range info.AltTitles {
		want = append(want, titles.Key(a))
	}
	var exact []Candidate
	for _, r := range results {
		c := Candidate{Kind: r.Kind, TMDBID: r.ID, Title: r.Title, Year: r.Year}
		if kind == tmdb.KindMovie && info.Year != 0 && r.Year != 0 && (r.Year < info.Year-1 || r.Year > info.Year+1) {
			continue
		}
		if slices.Contains(want, titles.Key(r.Title)) || slices.Contains(want, titles.Key(r.OriginalTitle)) {
			exact = append(exact, c)
		}
	}
	switch {
	case len(exact) == 1:
		sg.Match = &exact[0]
		for i := range reqs {
			if reqs[i].Kind == string(exact[0].Kind) && reqs[i].TMDBID == exact[0].TMDBID {
				sg.Request = &reqs[i]
			}
		}
		if kind == tmdb.KindShow && sg.Target == nil {
			sg.Note = "stagione ed episodi non leggibili dal nome: indicali a mano"
		}
	case len(exact) > 1:
		sg.Candidates = exact[:min(len(exact), 3)]
		sg.Note = "più titoli corrispondono al nome: scegli tu"
	default:
		for _, r := range results[:min(len(results), 3)] {
			sg.Candidates = append(sg.Candidates, Candidate{Kind: r.Kind, TMDBID: r.ID, Title: r.Title, Year: r.Year})
		}
		sg.Note = "nessun titolo corrisponde esattamente al nome: i più vicini"
	}
	return sg, nil
}

// searchTitle searches for the first name that gives results, with the year
// first and then without it.
func searchTitle(ctx context.Context, ts TitleSearcher, kind tmdb.Kind, names []string, year int) ([]tmdb.SearchResult, error) {
	search := ts.SearchMovies
	if kind == tmdb.KindShow {
		search = ts.SearchShows
	}
	years := []int{0}
	if year != 0 {
		years = []int{year, 0}
	}
	for _, name := range names {
		for _, y := range years {
			res, err := search(ctx, name, tmdb.SearchOptions{Year: y})
			if err != nil {
				return nil, err
			}
			if len(res) > 0 {
				return res, nil
			}
		}
	}
	return nil, nil
}

// AdoptFlags writes a target as the flags of request adopt, e.g. "-season 1
// -pack" or "-season 1 -episodes 1,2,3"; empty for a movie.
func (t AdoptTarget) AdoptFlags() string {
	switch {
	case t.Movie():
		return ""
	case t.Pack():
		return fmt.Sprintf("-season %d -pack", t.Season)
	}
	eps := make([]string, len(t.Episodes))
	for i, e := range t.Episodes {
		eps[i] = fmt.Sprint(e)
	}
	return fmt.Sprintf("-season %d -episodes %s", t.Season, strings.Join(eps, ","))
}
