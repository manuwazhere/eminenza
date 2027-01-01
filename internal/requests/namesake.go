package requests

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/manuwazhere/eminenza/internal/search"
	"github.com/manuwazhere/eminenza/internal/titles"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// ShowSearcher is the part of TMDB that finds shows by title (tmdb.Cache
// has it): with it the search of a show knows its namesakes (message 420,
// K3); without it, none, as before.
type ShowSearcher interface {
	SearchShows(ctx context.Context, query string, opts tmdb.SearchOptions) ([]tmdb.SearchResult, error)
}

// maxNamesakes bounds the namesakes read for a show (one TMDB call each).
const maxNamesakes = 5

// namesakes are the other shows on TMDB with the Italian or the original
// title of the show of the run and another first year, with their seasons:
// «DuckTales» (2017) for the show of 1987. They are read once per run, by
// run.search while the lock of the request is let go (TMDB answers with no
// lock held, through its cache). When TMDB does not answer the run has
// none: releases with no year are decided as before, and the log says so
// once.
func (r *run) namesakesOf(ctx context.Context, log *slog.Logger) []search.Namesake {
	if r.namesakesRead || r.show.Title == "" && r.show.OriginalTitle == "" {
		return r.namesakes
	}
	r.namesakesRead = true
	ss, ok := r.TMDB.(ShowSearcher)
	if !ok {
		return nil
	}
	sh := r.show
	keys := map[string]bool{}
	var queries []string
	for _, t := range []string{sh.Title, sh.OriginalTitle} {
		if k := titles.Key(t); k != "" && !keys[k] {
			keys[k] = true
			queries = append(queries, t)
		}
	}
	seen := map[int]bool{r.req.TMDBID: true, sh.ID: true}
	var out []search.Namesake
	for _, q := range queries {
		found, err := ss.SearchShows(ctx, q, tmdb.SearchOptions{})
		if err != nil {
			log.Warn("namesakes of the show not read from TMDB: releases with no year decided as before", "query", q, "err", err)
			return nil
		}
		for _, f := range found {
			if seen[f.ID] || f.Year == 0 || f.Year == sh.Year || !keys[titles.Key(f.Title)] && !keys[titles.Key(f.OriginalTitle)] {
				continue
			}
			seen[f.ID] = true
			if len(out) == maxNamesakes {
				break
			}
			other, err := r.TMDB.Show(ctx, f.ID)
			if err != nil {
				log.Warn("namesakes of the show not read from TMDB: releases with no year decided as before", "namesake", f.ID, "err", err)
				return nil
			}
			ns := search.Namesake{Title: cmp.Or(f.Title, f.OriginalTitle), Year: f.Year, Episodes: map[int]int{}}
			for _, s := range other.Seasons {
				ns.Episodes[s.Number] = s.EpisodeCount
			}
			if len(ns.Episodes) > 0 {
				out = append(out, ns)
			}
		}
	}
	if len(out) > 0 {
		names := make([]string, len(out))
		for i, ns := range out {
			names[i] = fmt.Sprintf("%s (%d)", ns.Title, ns.Year)
		}
		log.Info("namesakes of the show on TMDB: releases with no year and their numbers are left out", "namesakes", strings.Join(names, ", "))
	}
	r.namesakes = out
	return out
}
