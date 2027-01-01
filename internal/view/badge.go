package view

import (
	"fmt"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// BadgeKey identifies the status shown on a poster or a card.
type BadgeKey string

const (
	BadgeAvailable   BadgeKey = "available"   // Disponibile
	BadgePartial     BadgeKey = "partial"     // Parzialmente disponibile
	BadgeDownloading BadgeKey = "downloading" // In download N%
	BadgeDownloaded  BadgeKey = "downloaded"  // Scaricato, being imported
	BadgeSearching   BadgeKey = "searching"   // In ricerca
	BadgeRequested   BadgeKey = "requested"   // Richiesto
	BadgeWaiting     BadgeKey = "waiting"     // In attesa: followed, nothing in the library, nothing under way
	BadgeNotFound    BadgeKey = "not_found"   // Non trovato
	BadgeToChoose    BadgeKey = "to_choose"   // Da scegliere: by hand, with releases that fit
	BadgeBlocked     BadgeKey = "blocked"     // Bloccato
	BadgeImportFail  BadgeKey = "import_fail" // Import non riuscito
	BadgeMissing     BadgeKey = "missing"     // Torrent scomparso
	BadgeRefused     BadgeKey = "refused"     // Invio rifiutato
)

// Badge is the status of a request in a word, for posters and cards.
type Badge struct {
	Key     BadgeKey
	Label   string // in Italian, with the percentage when it has one
	Percent int    // downloads only
	Problem bool   // listed under "problemi"
}

// StatusOf computes the badge of a request from what is saved (grabs are
// the ones as qBittorrent reports them now, when it answered). Problems come
// first: a blocked download, a failed import, a vanished torrent, a release
// qBittorrent keeps refusing. Then downloads in progress, then what is done,
// then the state of the search. searching says a search runs right now.
func StatusOf(r store.Request, items []store.Item, grabs []store.Grab, concluded, imported bool, scheds []store.Schedule, searching bool) Badge {
	var sum float64
	var pending, stalled, failed, missing, done int
	for _, g := range grabs {
		switch g.State {
		case store.GrabReplaced:
			continue
		case store.GrabImported, store.GrabPartial:
			done++
			continue
		}
		pending++
		sum += g.Progress
		switch g.State {
		case store.GrabStalled:
			stalled++
		case store.GrabImportFailed:
			failed++
		case store.GrabMissing:
			missing++
		}
	}
	pct := 0
	if pending > 0 {
		pct = Percent(sum / float64(pending))
	}
	refused := false
	for _, s := range scheds {
		if s.LastResult == "refused" && s.State == store.ScheduleActive {
			refused = true
		}
	}
	switch {
	case stalled > 0:
		return Badge{BadgeBlocked, fmt.Sprintf("Bloccato %d%%", pct), pct, true}
	case failed > 0:
		return Badge{BadgeImportFail, "Import non riuscito", pct, true}
	case missing > 0:
		return Badge{BadgeMissing, "Torrent scomparso", pct, true}
	case refused:
		return Badge{BadgeRefused, "Invio rifiutato", 0, true}
	case pending > 0 && sum/float64(pending) >= 1:
		return Badge{BadgeDownloaded, "Scaricato", 100, false}
	case pending > 0:
		return Badge{BadgeDownloading, fmt.Sprintf("In download %d%%", pct), pct, false}
	case concluded && imported:
		return Badge{Key: BadgeAvailable, Label: "Disponibile"}
	case searching:
		return Badge{Key: BadgeSearching, Label: "In ricerca"}
	}
	var notFound, searchingItems bool
	for _, it := range items {
		if requests.IsSpecial(it) {
			continue // a special is searched by hand: its state says nothing of the search of the request
		}
		switch it.State {
		case store.StateNotFound:
			notFound = true
		case store.StateChosen, store.StatePartial:
			searchingItems = true
		}
	}
	switch {
	case r.Kind == string(tmdb.KindShow) && r.Followed && !anySeason(items) && done == 0 && !imported:
		// Followed, no season asked for, no episode in the library, nothing
		// under way (the cases above came first): it waits for new seasons.
		return Badge{Key: BadgeWaiting, Label: "In attesa"}
	case notFound:
		return Badge{Key: BadgeNotFound, Label: "Non trovato", Problem: true}
	case done > 0:
		return Badge{Key: BadgePartial, Label: "Parzialmente disponibile"}
	case searchingItems:
		return Badge{Key: BadgeSearching, Label: "In ricerca"}
	}
	return Badge{Key: BadgeRequested, Label: "Richiesto"}
}

// Pill is the text of the badge on a poster, which has room for one short
// line: "Parziale" for "Parzialmente disponibile", the label for the others.
func (b Badge) Pill() string {
	if b.Key == BadgePartial {
		return "Parziale"
	}
	return b.Label
}
