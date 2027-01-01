// Package view turns what the database and qBittorrent know about requests
// into the data and the Italian texts that the command line and the web
// interface show. It decides nothing and writes nothing.
package view

import (
	"fmt"
	"math"
	"time"

	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// Percent is the percentage shown everywhere for a progress from 0 to 1:
// rounded, never cut, so that the header, the line of a download, the list
// and the monitor say the same number.
func Percent(progress float64) int { return int(math.Round(progress * 100)) }

// timeLayout is how times are shown to people: the local time of the
// process (TZ; UTC in a container without it) with the zone, e.g.
// "2026-10-26 18:21 CET". Logs stay in UTC.
const timeLayout = "2006-01-02 15:04 MST"

// When formats a time for people; "-" for the zero time.
func When(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.In(time.Local).Format(timeLayout)
}

// Plural picks the singular for 1 and the plural for any other number.
func Plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// AttemptsText is "1 tentativo" or "N tentativi".
func AttemptsText(n int) string { return fmt.Sprintf("%d %s", n, Plural(n, "tentativo", "tentativi")) }

// OrDash is s, or "-" when it is empty.
func OrDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

var stateLabels = map[store.State]string{
	store.StateRequested: "richiesta",
	store.StateChosen:    "scelta",
	store.StateNotFound:  "nessuna release",
	store.StatePartial:   "parziale",
	store.StateSent:      "inviata",
}

// StateLabel is the Italian name of the state of an item.
func StateLabel(s store.State) string {
	if l, ok := stateLabels[s]; ok {
		return l
	}
	return string(s)
}

var grabStateLabels = map[store.GrabState]string{
	store.GrabDownloading:  "in download",
	store.GrabStalled:      "bloccato",
	store.GrabCompleted:    "scaricato",
	store.GrabImported:     "importato",
	store.GrabImportFailed: "import non riuscito",
	store.GrabReplaced:     "sostituito",
	store.GrabMissing:      "non più fra i download",
	store.GrabReserved:     "in invio",
	store.GrabHeld:         "pacchetto in sospeso",
	store.GrabPartial:      "importato in parte",
}

// GrabStateLabel is the Italian name of the state of a download.
func GrabStateLabel(s store.GrabState) string {
	if l, ok := grabStateLabels[s]; ok {
		return l
	}
	return string(s)
}

// GrabUseLabel is the state of a download an item uses in plain words, for its
// row in the list of the releases (message 597); "" for the states that need
// something from the user, or that are not there yet.
func GrabUseLabel(s store.GrabState) string {
	switch s {
	case store.GrabDownloading:
		return "in download"
	case store.GrabCompleted:
		return "scaricato"
	case store.GrabImported:
		return "in libreria"
	case store.GrabPartial:
		return "in libreria in parte"
	}
	return ""
}

// ItemName names an item: "Film", "S01E02" or "Stagione 1".
func ItemName(season, episode int, kind string) string {
	switch {
	case kind == string(tmdb.KindMovie):
		return "Film"
	case episode > 0:
		return fmt.Sprintf("S%02dE%02d", season, episode)
	}
	return fmt.Sprintf("Stagione %d", season)
}

// ScheduleItemName is ItemName, with the season as a pack when it has no
// episode.
func ScheduleItemName(r store.Request, season, episode int) string {
	if episode == 0 && season > 0 {
		return fmt.Sprintf("Stagione %d (pacchetto)", season)
	}
	return ItemName(season, episode, r.Kind)
}

// RequestTitle is "Title (Year), film|serie, TMDB id".
func RequestTitle(r store.Request) string {
	kind := "film"
	if r.Kind == string(tmdb.KindShow) {
		kind = "serie"
	}
	return fmt.Sprintf("%s, %s, TMDB %d", NameYear(r), kind, r.TMDBID)
}

// NameYear is "Title (Year)", or the title alone without a year.
func NameYear(r store.Request) string {
	title := r.Title
	if r.Year > 0 {
		title += fmt.Sprintf(" (%d)", r.Year)
	}
	return title
}

// RoundEnd is how the round of a search ended: with its list, cut before
// the end (an error, the server shutting down), or stopped by a search that
// failed (the rest waits for the next round).
type RoundEnd int

const (
	RoundWhole RoundEnd = iota
	RoundCut
	RoundFailed
)

// KickoffSummary says what the search of a request just made did (R20g):
// how many items were searched and, when some were left for the next
// rounds, how many. The search of a request just made runs only with the
// automatic searches on, so it can say they go on by themselves.
func KickoffSummary(searches, left int, end RoundEnd) string {
	var s string
	switch searches {
	case 0:
		s = "Per ora niente da cercare: le ricerche automatiche ci pensano da sole."
	case 1:
		s = "Cercata 1 voce."
	default:
		s = fmt.Sprintf("Cercate %d voci.", searches)
	}
	switch {
	case end == RoundCut:
		s += " Interrotta prima della fine."
	case end == RoundFailed:
		s += " Un indexer non ha risposto: le voci rimaste si riprovano al prossimo giro."
	case searches > 0 && left == 1:
		s += " L'altra si cerca da sola nei prossimi giri."
	case searches > 0 && left > 1:
		s += fmt.Sprintf(" Le altre %d si cercano da sole nei prossimi giri.", left)
	}
	return s
}

// SearchHeading is the start of the line of the last search of a request
// (R20g): «Ricerca delle 14:05» today, «Ricerca del 30/11 alle 21:55»
// another day, with the year when it is not this one; never the time zone.
func SearchHeading(t, now time.Time) string {
	t, now = t.In(time.Local), now.In(time.Local)
	switch {
	case t.Year() == now.Year() && t.YearDay() == now.YearDay():
		return "Ricerca delle " + t.Format("15:04")
	case t.Year() == now.Year():
		return "Ricerca del " + t.Format("02/01") + " alle " + t.Format("15:04")
	}
	return "Ricerca del " + t.Format("02/01/2006") + " alle " + t.Format("15:04")
}

// SearchStart says whether the search of a request just made can start at
// once. A title that is not out yet (its release date plus the delay of the
// scheduler, FOLLOW_DELAY_HOURS) waits: the text says when it comes out and
// that the search starts by itself. An unknown date is not a reason to wait.
func SearchStart(kind string, release, now time.Time, delay time.Duration) (due bool, text string) {
	if release.IsZero() || !release.Add(delay).After(now) {
		return true, ""
	}
	what := "Uscita"
	if kind == string(tmdb.KindShow) {
		what = "Prima puntata"
	}
	return false, fmt.Sprintf("%s il %s: la ricerca partirà da sola.", what, release.In(time.Local).Format("02/01/2006"))
}
