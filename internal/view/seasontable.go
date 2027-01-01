package view

import (
	"fmt"
	"sort"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// SeasonRow is a line of the table of the seasons of a show: its number,
// the state of its item, and its episodes in a sentence (Episodes).
type SeasonRow struct {
	Number   int
	State    string // the state of the season, in Italian; empty when it has no item of its own
	Asked    bool   // the request has items of the season: it can be deleted on its own
	Total    int    // episodes known; 0 when not read from TMDB yet
	Library  int    // episodes in the library
	Download int    // episodes in download, not in the library yet
	// PackDownload: a pack of the season is in download while its episodes
	// are not known (Total 0), so they cannot be counted.
	PackDownload bool
	// PackHeld: a season pack that was blocked without alternatives is kept
	// in the downloader while the episodes are searched one by one (D42). It
	// is not a pack for the table: it marks no episode as in download.
	PackHeld bool
	// Failed is the first grab of the season whose import failed, 0 when
	// none: the row says «import non riuscito» and has «Risolvi…» for it
	// (message 420, U2).
	Failed int64
	// ToChoose: the person has to choose a release for it, or for some of its
	// episodes (MarkToChoose); nil when there is nothing to choose.
	ToChoose *ToChoose
	Year     int // the year the season came out (SeasonYears), 0 when not known
}

// SeasonYears is the year each season came out: the one of its date on TMDB,
// or of its first episode with a date. A season with no date has none.
func SeasonYears(seasons []store.Season, eps []store.Episode) map[int]int {
	years := map[int]int{}
	for _, sn := range seasons {
		if !sn.AirDate.IsZero() {
			years[sn.Season] = sn.AirDate.Year()
		}
	}
	for _, e := range eps { // in order (Store.Episodes)
		if _, ok := years[e.Season]; !ok && !e.AirDate.IsZero() {
			years[e.Season] = e.AirDate.Year()
		}
	}
	return years
}

// Episodes says where the episodes of the season are: "18 di 18 in
// libreria", "3 di 8 in libreria, 2 in download", "8 di 8 in download";
// with the episodes not read yet "8 in libreria" or "pacchetto in
// download"; "—" when there is nothing to say.
func (r SeasonRow) Episodes() string {
	s := r.episodes()
	if r.PackHeld {
		return s + "; pacchetto bloccato in sospeso, si cercano le puntate"
	}
	return s
}

func (r SeasonRow) episodes() string {
	switch {
	case r.Total > 0 && r.Library == 0 && r.Download > 0:
		return fmt.Sprintf("%d di %d in download", r.Download, r.Total)
	case r.Total > 0:
		return r.withDownload(fmt.Sprintf("%d di %d in libreria", r.Library, r.Total))
	case r.Library > 0:
		return r.withDownload(fmt.Sprintf("%d in libreria", r.Library))
	case r.Download > 0:
		return fmt.Sprintf("%d in download", r.Download)
	case r.PackDownload:
		return "pacchetto in download"
	}
	return "—"
}

func (r SeasonRow) withDownload(s string) string {
	switch {
	case r.Download > 0:
		return fmt.Sprintf("%s, %d in download", s, r.Download)
	case r.PackDownload:
		return s + ", pacchetto in download"
	}
	return s
}

// inDownload reports whether the torrent of a grab is still on its way to
// the library: sent, downloading (paused, queued and checked included),
// blocked, or complete and waiting for its import.
func inDownload(s store.GrabState) bool {
	return s == store.GrabDownloading || s == store.GrabReserved || s == store.GrabStalled || s == store.GrabCompleted
}

// SeasonRows makes the table of the seasons of a show from what is saved:
// every season asked for (an item) or known (episodes, a grab, an import),
// in order. An episode counts once: in the library if a file holds it, in
// download if a torrent that is on its way holds it (a pack: every episode
// of the season). A held pack (D42) counts for none, and a partial one only
// through the imports of its episodes.
func SeasonRows(eps []store.Episode, items []store.Item, imports []store.Import, grabs []store.Grab) []SeasonRow {
	by := seasonFacts(eps, items, imports, grabs)
	var out []SeasonRow
	for n, s := range by {
		if n <= 0 {
			continue // the specials have their own row (SeasonRowOf)
		}
		out = append(out, s.finish())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Number < out[j].Number })
	return out
}

// MarkToChoose puts in the rows what the person has to choose (message 684).
func MarkToChoose(rows []SeasonRow, items map[requests.ItemKey]requests.Choice) {
	for i := range rows {
		if rows[i].ToChoose = ToChooseOfSeason(items, rows[i].Number); rows[i].ToChoose != nil && rows[i].Failed == 0 {
			rows[i].State = toChooseLabel
		}
	}
}

// SeasonRowOf is the row of one season, season 0 included (the specials,
// which SeasonRows leaves out), and false when nothing is known of it.
func SeasonRowOf(number int, eps []store.Episode, items []store.Item, imports []store.Import, grabs []store.Grab) (SeasonRow, bool) {
	s, ok := seasonFacts(eps, items, imports, grabs)[number]
	if !ok {
		return SeasonRow{}, false
	}
	return s.finish(), true
}

// seasonFact is what is known of a season: its row and the episodes that
// are in the library and in download.
type seasonFact struct {
	row      SeasonRow
	known    []int
	library  map[int]bool
	download map[int]bool
}

// finish counts the library and the download into the row.
func (s *seasonFact) finish() SeasonRow {
	s.row.Library = len(s.library)
	for e := range s.download {
		if !s.library[e] {
			s.row.Download++
		}
	}
	if s.row.Library > 0 && s.row.Library >= s.row.Total && s.row.Total > 0 {
		s.row.PackDownload = false // everything is in the library already
	}
	if s.row.Failed > 0 {
		s.row.State = "import non riuscito" // not «inviata»: nothing comes of it by itself
	}
	return s.row
}

// seasonFacts collects what is saved of every season, season 0 included.
func seasonFacts(eps []store.Episode, items []store.Item, imports []store.Import, grabs []store.Grab) map[int]*seasonFact {
	by := map[int]*seasonFact{}
	get := func(n int) *seasonFact {
		s := by[n]
		if s == nil {
			s = &seasonFact{row: SeasonRow{Number: n}, library: map[int]bool{}, download: map[int]bool{}}
			by[n] = s
		}
		return s
	}
	for _, e := range eps {
		s := get(e.Season)
		s.row.Total++
		s.known = append(s.known, e.Episode)
	}
	for _, it := range items {
		s := get(it.Season)
		s.row.Asked = true
		if it.Episode == 0 {
			s.row.State = StateLabel(it.State)
		}
	}
	for _, im := range imports {
		s := get(im.Season)
		for _, e := range requests.ImportedEpisodes(im) {
			s.library[e] = true
		}
	}
	for _, g := range grabs {
		if g.State == store.GrabImportFailed {
			if s := get(g.Season); s.row.Failed == 0 || g.ID < s.row.Failed {
				s.row.Failed = g.ID
			}
		}
		if g.State == store.GrabHeld {
			get(g.Season).row.PackHeld = true
			continue
		}
		if !inDownload(g.State) {
			continue
		}
		s := get(g.Season)
		eps := requests.GrabEpisodes(g)
		if g.Episode == 0 { // a pack: the whole season
			eps = s.known
			if len(g.Gives) > 0 { // its files say which ones: the others are searched
				eps = g.Gives
			}
			if len(eps) == 0 {
				s.row.PackDownload = true
			}
		}
		for _, e := range eps {
			s.download[e] = true
		}
	}
	return by
}

// FirstFailed is the oldest grab whose import failed, 0 when none: where
// the status «Import non riuscito · Risolvi…» of a request leads (message
// 420, U2); the page of the ways out leads to the list of the releases,
// where the others are.
func FirstFailed(grabs []store.Grab) int64 {
	var first int64
	for _, g := range grabs {
		if g.State == store.GrabImportFailed && (first == 0 || g.ID < first) {
			first = g.ID
		}
	}
	return first
}
