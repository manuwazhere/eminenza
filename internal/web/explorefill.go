package web

import (
	"fmt"
	"net/url"
	"strconv"

	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// exploreFill is a page of Esplora that fills the screen: the client says
// how many columns its grid has (colonne) and how many rows make a screen
// (righe), and asks for a number of titles (titoli) that is whole rows. The
// server reads the pages of TMDB that are needed (the ones already read
// come from the cache), shows the first titoli and gives the address of
// the next load, which adds whole rows. Everything is in the address: no
// state on the server. Without titoli the page works by pages, as before.
type exploreFill struct {
	Titles int // how many titles to show; 0 when the address has no titoli
	Cols   int
	Rows   int
}

// On reports whether the page fills by titles.
func (f exploreFill) On() bool { return f.Titles > 0 }

// exploreMaxTitles is the most titles a page shows: the pages it may read.
const exploreMaxTitles = exploreMaxPages * 20

// readExploreFill reads titoli, colonne and righe from an address, kept
// within what makes sense: titles are whole rows, never more than the limit.
func readExploreFill(q url.Values) exploreFill {
	titles, _ := strconv.Atoi(q.Get("titoli"))
	if titles <= 0 {
		return exploreFill{}
	}
	cols, _ := strconv.Atoi(q.Get("colonne"))
	rows, _ := strconv.Atoi(q.Get("righe"))
	cols = min(max(cols, 1), 12)
	rows = min(max(rows, 1), 10)
	titles = min((titles+cols-1)/cols*cols, exploreMaxTitles)
	return exploreFill{Titles: titles, Cols: cols, Rows: rows}
}

// next is the fill of "Carica altri": a screen of rows more.
func (f exploreFill) next() exploreFill {
	f.Titles = min(f.Titles+f.Cols*f.Rows, exploreMaxTitles)
	return f
}

// query is what an address carries for the fill.
func (f exploreFill) query() string {
	return fmt.Sprintf("titoli=%d&colonne=%d&righe=%d", f.Titles, f.Cols, f.Rows)
}

// addTo adds the fill to an address that has a query already.
func (f exploreFill) addTo(u string) string { return u + "&" + f.query() }

// uniqueWithPoster counts the titles a page would show: the ones with a
// poster, once each.
func uniqueWithPoster(results []tmdb.SearchResult) int {
	seen := map[string]bool{}
	for _, res := range results {
		if res.PosterPath != "" {
			seen[fmt.Sprint(res.Kind, res.ID)] = true
		}
	}
	return len(seen)
}
