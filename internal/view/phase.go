package view

import (
	"fmt"
	"strings"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// A request has two things to say, and they are not the same thing:
//
//   - the search: it is "conclusa" when there is nothing left to look for
//     (requests.completed_at: an ended show, or the backlog of the seasons
//     asked for, all sent);
//   - the downloads: where the torrents sent for it stand.
//
// "Completata" is both at once: the search is over and every download is
// imported.

// DownloadSummary says in Italian where the downloads of a request stand and
// whether every one of them is imported. Torrents replaced by an alternative
// are not counted. The percentage is the average of the downloads not yet
// imported; with some imported and some not both are said ("1 importato, 1
// in download 13%").
func DownloadSummary(grabs []store.Grab) (text string, allImported bool) {
	var imported int
	var pending []store.Grab
	for _, g := range grabs {
		switch g.State {
		case store.GrabReplaced:
		case store.GrabImported, store.GrabPartial:
			// A partial pack (D42) gave the episodes the library lacked and
			// its torrent is gone: its files are imported.
			imported++
		default:
			pending = append(pending, g)
		}
	}
	if imported+len(pending) == 0 {
		return "nessun download", false
	}
	if len(pending) == 0 {
		return "importato", requests.AllImported(grabs)
	}

	var sum float64
	var failed, stalled, missing, downloading, queued int
	for _, g := range pending {
		sum += g.Progress
		switch g.State {
		case store.GrabImportFailed:
			failed++
		case store.GrabStalled:
			stalled++
		case store.GrabMissing:
			missing++
		case store.GrabDownloading, store.GrabReserved:
			downloading++
			if g.Note == requests.QueuedNote {
				queued++
			}
		}
	}
	pct := Percent(sum / float64(len(pending)))
	var state string
	switch {
	case failed > 0:
		state = "import non riuscito"
	case stalled > 0:
		state = fmt.Sprintf("bloccato (%d%%)", pct)
	case missing > 0:
		state = "torrent scomparso"
	case downloading > 0 && queued == downloading:
		state = fmt.Sprintf("in coda (%d%%)", pct)
	case downloading > 0:
		state = fmt.Sprintf("in download %d%%", pct)
	default:
		state = "scaricato, da importare"
		if len(pending) > 1 {
			state = "scaricati, da importare"
		}
	}
	if imported == 0 {
		switch {
		case failed > 0, missing > 0:
			return "download: " + state, false
		case downloading > 0 || stalled > 0:
			return "download " + strings.TrimPrefix(state, "in download "), false
		}
		return "download " + state, false
	}
	done := fmt.Sprintf("%d importato", imported)
	if imported > 1 {
		done = fmt.Sprintf("%d importati", imported)
	}
	return fmt.Sprintf("%s, %d %s", done, len(pending), state), false
}

// SearchPhase is the label of the search of a request (concluded: see
// requests.SearchConcluded): "ricerca conclusa" when nothing is left to look
// for, "completata" when in addition every
// download is imported, otherwise the state of its items.
func SearchPhase(concluded bool, itemStates []string, allImported bool) string {
	switch {
	case concluded && allImported:
		return "completata"
	case concluded:
		return "ricerca conclusa"
	}
	return joinStates(itemStates)
}

func joinStates(states []string) string {
	out := ""
	for i, s := range states {
		if i > 0 {
			out += ", "
		}
		out += s
	}
	return out
}
