package view

import (
	"fmt"
	"strings"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// ProfileFallback returns the length the size limits use when TMDB gives none
// (the profile's fallback), for a movie or for an episode.
func ProfileFallback(cfg config.Config) func(episode bool) (int, bool) {
	return func(episode bool) (int, bool) {
		p, err := scoring.Load(cfg.ScoringFile, cfg.MinScore)
		if err != nil {
			return 0, false
		}
		m, _ := p.Runtime(0, episode)
		return m, true
	}
}

// RuntimeText says in Italian how long a movie or the episodes of a show
// are, as the size limits will see it: the usual length of the episodes of
// each season from the episodes table (the most common one, like the search
// uses), else the one saved with the request, else "sconosciuta" with the
// fallback in use.
func RuntimeText(r store.Request, eps []store.Episode, fallback func(episode bool) (int, bool)) string {
	show := r.Kind == string(tmdb.KindShow)
	if show {
		bySeason := map[int]*tmdb.Season{}
		var order []int
		for _, e := range eps {
			if e.Season <= 0 {
				continue // the specials are not a season of the length
			}
			sd := bySeason[e.Season]
			if sd == nil {
				sd = &tmdb.Season{Number: e.Season}
				bySeason[e.Season] = sd
				order = append(order, e.Season)
			}
			sd.Episodes = append(sd.Episodes, tmdb.Episode{Number: e.Episode, Runtime: e.Runtime})
		}
		var parts []string
		known := 0
		for _, n := range order {
			if m := bySeason[n].Runtime(); m > 0 {
				known++
				parts = append(parts, fmt.Sprintf("S%02d %d min", n, m))
			}
		}
		switch {
		case known > 0 && allSame(bySeason, order):
			return fmt.Sprintf("durata episodi %d min", bySeason[order[0]].Runtime())
		case known > 0:
			return "durata episodi " + strings.Join(parts, ", ")
		}
	}
	what := "durata"
	if show {
		what = "durata episodi"
	}
	if r.Runtime > 0 {
		return fmt.Sprintf("%s %d min", what, r.Runtime)
	}
	if m, ok := fallback(show); ok {
		return fmt.Sprintf("%s sconosciuta, uso il fallback di %d minuti", what, m)
	}
	return what + " sconosciuta"
}

// allSame reports whether every season has a known length and they are all
// the same.
func allSame(seasons map[int]*tmdb.Season, order []int) bool {
	for _, n := range order {
		if seasons[n].Runtime() <= 0 || seasons[n].Runtime() != seasons[order[0]].Runtime() {
			return false
		}
	}
	return true
}
