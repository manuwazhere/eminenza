package view

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/manuwazhere/eminenza/internal/release"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/scheduler"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// ItemRows keeps the rows of the schedule that are items of a request, and
// takes away the rows of the kind library (D48): the badge, the status of
// the panel and the line of the automatic search are about what is still to
// be found, and a library item searched again for a better release is not
// that. The rows of the library are shown apart (LibraryRows).
func ItemRows(scheds []store.Schedule) []store.Schedule {
	var out []store.Schedule
	for _, s := range scheds {
		if s.Kind != store.ScheduleLibrary {
			out = append(out, s)
		}
	}
	return out
}

// LibraryRows keeps the rows of the kind library, the ones ItemRows takes away.
func LibraryRows(scheds []store.Schedule) []store.Schedule {
	var out []store.Schedule
	for _, s := range scheds {
		if s.Kind == store.ScheduleLibrary {
			out = append(out, s)
		}
	}
	return out
}

// LibraryNextText is the line of a library row (D48), on the status page,
// in the command line and in `request show`: «in libreria: prossima ricerca
// di una versione migliore (1080p o più): 12/12», the day and the month of
// the next search.
func LibraryNextText(next time.Time) string {
	return scheduler.TextLibraryNext + next.In(time.Local).Format("02/01")
}

// RetryRowText is the line of a library item searched again for the quality of
// its title: «In libreria in 2160p, 109 GiB. MagnetoDue non aveva risposto:
// cerco una versione più leggera alle 21:40.», or what was found and why it was
// not taken: «… Trovata una versione da 42 GiB, ma manca lo spazio: riprovo alle
// 21:40.»
func RetryRowText(row store.Schedule, now time.Time) string {
	switch at, now := row.NextAt.Local(), now.Local(); {
	case !at.After(now):
		return row.LastNote + " tra poco."
	case at.Format(time.DateOnly) == now.Format(time.DateOnly):
		return row.LastNote + " alle " + at.Format("15:04") + "."
	default:
		return row.LastNote + " il " + at.Format("02/01") + " alle " + at.Format("15:04") + "."
	}
}

// TitleNote is a paragraph of «Dettagli», beside the status of a title
// (message 662).
type TitleNote struct {
	Title    string
	Text     string
	Releases bool // after Text a link to «Release trovate», then After
	After    string
	Waiting  bool // something is waited for: the amber dot of the button
}

// TitleNotes are the notes of «Dettagli» of a request: its quality when it is
// not the automatic one, what is searched again, what the size limit did.
func TitleNotes(row Row, now time.Time) []TitleNote {
	var out []TitleNote
	show := row.Request.Kind == string(tmdb.KindShow)
	if row.Request.Quality != scoring.QualityAuto {
		for _, q := range QualityChoices(row.Request.Quality, 0, show, true) {
			if q.Chosen {
				out = append(out, TitleNote{Title: q.Label, Text: q.Note})
			}
		}
	}
	if row.Request.ByHand {
		// The words of before the request, which stay true: the others are of
		// the moment of the change («Da ora…»).
		for _, c := range ChoiceOptions(true, false) {
			if c.Chosen {
				out = append(out, TitleNote{Title: c.Label, Text: c.Note})
			}
		}
	}
	if n, ok := RetrySummary(row.Request, row.Library, now); ok {
		out = append(out, n)
	}
	return append(out, LimitNotes(row.Items, row.Grabs)...)
}

// The parts of the notes of package requests that «Dettagli» says in its own
// way: the last words of requests.Silence.Note, the first of requests.RetryText
// for a title already in 2160p.
const (
	releasesText  = "Per prenderla subito scegli da «Release trovate»."
	inLibrary2160 = "In libreria in 2160p"
)

// ofSeason is the title of a note: «Stagione 5 · trovata solo sopra il
// limite», and of a film «Trovata solo sopra il limite».
func ofSeason(who, what string) string {
	if who == "" {
		return upperFirst(what)
	}
	return who + " · " + what
}

// LimitNotes are the notes of the items about the size limit, each once a
// season: a release that waits for an indexer that did not answer, or one taken
// over the limit for the missing episodes (message 656, 1), until it is in the
// library: the note of the item stays there for good.
func LimitNotes(items []store.Item, grabs []store.Grab) []TitleNote {
	var out []TitleNote
	for _, it := range items {
		n := TitleNote{Text: it.Note}
		who := ""
		if it.Season > 0 {
			who = SeasonName(it.Season)
		}
		switch {
		case strings.HasPrefix(it.Note, requests.SilentText):
			n.Title, n.Waiting = ofSeason(who, "trovata solo sopra il limite"), true
			n.Text = strings.TrimPrefix(it.Note, requests.SilentText)
			if before, after, ok := strings.Cut(n.Text, releasesText); ok {
				n.Text, n.Releases, n.After = before+"Per prenderla subito: ", true, after
			}
		case it.Note == requests.OverGapNote && onItsWay(it, grabs):
			n.Title = ofSeason(who, "presa sopra il limite")
		default:
			continue
		}
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

// onItsWay reports whether the last download that holds it is not in the
// library yet.
func onItsWay(it store.Item, grabs []store.Grab) bool {
	way := false
	for _, g := range grabs { // oldest first: the last wins
		if g.Season != it.Season {
			continue
		}
		if g.Episode == it.Episode || g.Episode == 0 || slices.Contains(release.Parse(g.Title).Episodes, it.Episode) {
			way = g.State != store.GrabImported && g.State != store.GrabPartial && g.State != store.GrabReplaced
		}
	}
	return way
}

// RetrySummary is RetryRowText of the first library item of a request to be
// searched again, and how many others there are; false when there is none.
func RetrySummary(req store.Request, rows []store.Schedule, now time.Time) (TitleNote, bool) {
	var first store.Schedule
	n := 0
	for _, row := range rows {
		if row.Kind != store.ScheduleLibrary || row.LastResult != scheduler.ResultLibraryRetry {
			continue
		}
		if n++; n == 1 || row.NextAt.Before(first.NextAt) {
			first = row
		}
	}
	if n == 0 {
		return TitleNote{}, false
	}
	text, who, what := RetryRowText(first, now), "", "cerco il 2160p"
	if strings.HasPrefix(first.LastNote, inLibrary2160) {
		what = "cerco una versione più leggera"
	}
	switch {
	case first.Season > 0 && first.Episode == 0:
		who = SeasonName(first.Season)
	case first.Season > 0:
		who = ItemName(first.Season, first.Episode, req.Kind)
	}
	switch {
	case n == 2:
		text += " Lo stesso per un'altra voce."
	case n > 2:
		text += fmt.Sprintf(" Lo stesso per altre %d voci.", n-1)
	}
	return TitleNote{Title: ofSeason(who, what), Text: text, Waiting: true}, true
}

// LibraryRowText is LibraryNextText for a row, with in front the note of an
// automatic replacement on its way: «sostituzione avviata il 06/12 alle
// 10:00; in libreria: prossima ricerca …: 13/12».
func LibraryRowText(row store.Schedule) string {
	if row.LastResult == scheduler.ResultLibraryRetry {
		return RetryRowText(row, time.Now())
	}
	if row.LastResult == requests.ResultLibraryReplacing && row.LastNote != "" {
		return row.LastNote + "; " + LibraryNextText(row.NextAt)
	}
	return LibraryNextText(row.NextAt)
}
