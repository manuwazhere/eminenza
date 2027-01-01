package view

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// PanelIn is what the status of a request on the page of its title is made
// from.
type PanelIn struct {
	Row       Row  // the request with its items and its downloads as read now
	Live      Live // the reading of the downloader
	Schedules []store.Schedule
	// SchedulerOn: the automatic searches run (SCHEDULER is not false).
	SchedulerOn bool
	// Searching: a search by hand of the request runs now.
	Searching bool
	// Offline is the downloader in the words «… offline» when its data
	// are not read now: "motore", "qBittorrent".
	Offline string
}

// State is the status of a request: its text, and its short form for the
// badge on a poster (R17), with the colour of its kind.
type State struct {
	Text  string
	Label string   // the badge: the first part of the text, capitalised, without "parziale, "; "Parziale" when nothing happens now
	Key   BadgeKey // its colour
}

// PanelState is the one status of a request on the page of its title (R11,
// 30 November), in place of the badge, the phase of the search, the line of
// the downloads and its note: "in ricerca", "in download 42%", "in
// controllo", "disponibile", "bloccata", "nessuna release adatta, proseguo
// in background"... A show with something already imported says "parziale, "
// first ("parziale, in importazione" for a download complete and not yet
// imported). The problems come first, as on the badge; then the downloads, then
// what is done, then the search. When the downloads are the saved ones (the
// downloader was not read now) it ends with "· motore offline" or
// "· qBittorrent offline".
//
// With it goes the badge that says the same in short (R17, 30 November):
// the first part of the status, with a capital letter, without "parziale, ".
// A show partly imported says what happens now
// ("In download 42%", "Bloccata"); when nothing happens ("parziale, in
// ricerca", "parziale, nessuna release adatta, …", "parziale, ricerca
// sospesa") it says "Parziale", with the colour of «Nessuna release» when
// the rest has nothing suitable (R17b). Each badge has the colour of the
// badge of before it stands for.
func PanelState(in PanelIn) State {
	r := in.Row
	var sum float64
	var pending, stalled, failed, missing, done, downloading, queued, checking int
	for _, g := range r.Grabs {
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
		case store.GrabDownloading, store.GrabReserved:
			downloading++
			if g.Note == requests.QueuedNote {
				queued++
			}
		}
		if in.Live.OK && in.Live.checking(g) {
			checking++
		}
	}
	refused := false
	for _, s := range in.Schedules {
		if s.LastResult == "refused" && s.State == store.ScheduleActive {
			refused = true
		}
	}
	partial := r.Request.Kind == string(tmdb.KindShow) && done > 0
	var st State
	// now: something happens, said with "parziale, " first for a show partly
	// imported, the badge says it.
	now := func(text, label string, key BadgeKey) {
		st = State{Text: text, Label: label, Key: key}
		if partial {
			st.Text = "parziale, " + text
		}
	}
	// idle: nothing happens now; for a show partly imported the badge says
	// "Parziale".
	idle := func(text, label string, key BadgeKey) {
		now(text, label, key)
		if partial {
			st.Label, st.Key = "Parziale", BadgePartial
		}
	}
	whole := func(text, label string, key BadgeKey) { st = State{Text: text, Label: label, Key: key} }
	pct := 0
	if pending > 0 {
		pct = Percent(sum / float64(pending))
	}

	switch {
	case stalled > 0:
		now("bloccata", "Bloccata", BadgeBlocked)
	case failed > 0:
		now("import non riuscito", "Import non riuscito", BadgeImportFail)
	case missing > 0:
		now("torrent scomparso", "Torrent scomparso", BadgeMissing)
	case refused:
		now("invio rifiutato", "Invio rifiutato", BadgeRefused)
	case checking > 0:
		now("in controllo", "In controllo", BadgeDownloading)
	case pending > 0 && sum/float64(pending) >= 1 && partial:
		whole("parziale, in importazione", "In importazione", BadgeDownloaded)
	case pending > 0 && sum/float64(pending) >= 1:
		whole("scaricato, in importazione", "In importazione", BadgeDownloaded)
	case pending > 0 && downloading > 0 && queued == downloading:
		now(fmt.Sprintf("in coda %d%%", pct), fmt.Sprintf("In coda %d%%", pct), BadgeDownloading)
	case pending > 0:
		now(fmt.Sprintf("in download %d%%", pct), fmt.Sprintf("In download %d%%", pct), BadgeDownloading)
	case (r.Concluded && r.Imported && r.Request.Followed || r.Out) && ShowEnded(r.Request.TMDBStatus):
		// Over on TMDB: followed in case it comes back (D53).
		whole("disponibile, seguita nel caso riprenda", "Disponibile", BadgeAvailable)
	case r.Concluded && r.Imported && r.Request.Followed, r.Out:
		// Also with a season half way: all that is out is in the library
		// (message 662).
		whole("disponibile, in attesa di nuovi episodi", "Disponibile", BadgeAvailable)
	case r.Concluded && r.Imported:
		whole("disponibile", "Disponibile", BadgeAvailable)
	case in.Searching:
		idle("in ricerca", "In ricerca", BadgeSearching)
	case r.Request.Kind == string(tmdb.KindShow) && r.Concluded && pending == 0 && done == 0:
		// Nothing left to search and no download to count (every torrent
		// replaced, say).
		whole("richiesta", "Richiesta", BadgeRequested)
	case len(r.ToChoose) > 0:
		// By hand, with something to choose from: it waits for the person, also
		// a show partly in the library (message 684).
		now(toChooseLabel, "Da scegliere", BadgeToChoose)
	case notFound(r):
		then := "ricerca sospesa"
		if in.SchedulerOn && rescheduled(r.Items, in.Schedules) {
			then = "proseguo in background"
		}
		// Partly imported, the rest with nothing suitable: "Parziale" with
		// the colour of «Nessuna release» (R17b).
		now("nessuna release adatta, "+then, "Nessuna release", BadgeNotFound)
		if partial {
			st.Label = "Parziale"
		}
	case r.Request.Kind == string(tmdb.KindShow) && r.Request.Followed && !anySeason(r.Items) && done == 0 && !r.Imported && ShowEnded(r.Request.TMDBStatus):
		// Followed, over on TMDB, nothing in the library: kept in case it comes back.
		whole("seguita nel caso riprenda", "In attesa", BadgeWaiting)
	case r.Request.Kind == string(tmdb.KindShow) && r.Request.Followed && !anySeason(r.Items) && done == 0 && !r.Imported:
		// Followed with no season asked for and nothing in the library: it waits for the next one.
		whole("in attesa di nuovi episodi", "In attesa", BadgeWaiting)
	case r.Request.Kind == string(tmdb.KindShow) && r.Request.Followed && !anySeason(r.Items):
		// Followed with no season asked for, with episodes in the library: it waits for the next one.
		whole("disponibile, in attesa di nuovi episodi", "Disponibile", BadgeAvailable)
	case r.Request.Kind == string(tmdb.KindShow) && specialsOnly(r.Items):
		// A request of specials only (made by adopting a torrent for a
		// special of a show with no request): the specials are never searched
		// automatically, so it says neither «In ricerca» nor «Ricerca
		// sospesa». Everything real (a download, a problem, a search by hand
		// running) came first. It stays so when the specials are imported: it
		// is not «Disponibile», nothing is asked for beyond them, and the
		// request is never concluded (requests.Done needs a season).
		whole("solo puntate speciali", "Solo speciali", BadgeRequested)
	case r.Request.Kind == string(tmdb.KindShow) && episodesOnly(r.Items):
		// The same for a request made for episodes of a season (adopting a
		// torrent for an episode of a show with no request): no item of the
		// season, so nothing is searched for the rest of it.
		whole("solo puntate scelte", "Solo puntate", BadgeRequested)
	case in.SchedulerOn:
		idle("in ricerca", "In ricerca", BadgeSearching)
	default:
		idle("ricerca sospesa", "Ricerca sospesa", BadgeRequested)
	}
	st.Text = withBar(st, r.Bar)
	st.Text = upperFirst(st.Text)
	if AnyPending(r.Grabs) && !in.Live.OK {
		st.Text += " · " + in.Offline + " offline"
	}
	return st
}

// withBar puts in the status what the line under the bar said, so that the
// bar needs no words of its own (R18g, 30 November): a download or a queue
// gets its speed and time left, when known ("in download 42%, 3,1 MiB/s, tra
// 10 min"); a blocked one its percentage ("bloccata al 30%"); any other status
// with a bar the words of the bar ("in controllo, 42%").
func withBar(st State, b Bar) string {
	if !b.Show {
		return st.Text
	}
	switch st.Key {
	case BadgeDownloading:
		if strings.Contains(st.Text, "in download ") || strings.Contains(st.Text, "in coda ") {
			for _, p := range []string{b.Speed, b.ETA} {
				if p != "" {
					st.Text += ", " + p
				}
			}
			return st.Text
		}
	case BadgeDownloaded:
		return st.Text // the bar would say 100%
	case BadgeBlocked:
		if b.Blocked {
			return st.Text + fmt.Sprintf(" al %d%%", b.Percent)
		}
	}
	return st.Text + ", " + b.Text
}

// upperFirst is s with a capital first letter: «Disponibile», «Parziale, in
// download 42%» (R18g).
func upperFirst(s string) string {
	for i, r := range s {
		return string(unicode.ToUpper(r)) + s[i+utf8.RuneLen(r):]
	}
	return s
}

// checking reports whether the torrent of a grab is checking its pieces
// now (the judgement of an add, «Ricontrolla»).
func (l Live) checking(g store.Grab) bool {
	for i := range l.Torrents {
		if t := &l.Torrents[i]; t.Has(g.IDs()...) {
			return t.Checking
		}
	}
	return false
}

func notFound(r Row) bool {
	for _, it := range r.Items {
		if it.State == store.StateNotFound && !requests.IsSpecial(it) {
			return true
		}
	}
	return false
}

// rescheduled reports whether the scheduler searches again an item with
// nothing accepted: a row of its own still scheduled, not suspended.
func rescheduled(items []store.Item, scheds []store.Schedule) bool {
	for _, it := range items {
		if it.State != store.StateNotFound {
			continue
		}
		for _, s := range scheds {
			if s.Season == it.Season && s.Episode == it.Episode && s.State == store.ScheduleActive {
				return true
			}
		}
	}
	return false
}

func anySeason(items []store.Item) bool {
	for _, it := range items {
		if it.Episode == 0 {
			return true
		}
	}
	return false
}

// episodesOnly reports whether the items of a show are episodes of seasons
// (season above 0, episode N) and no item of a season itself.
func episodesOnly(items []store.Item) bool {
	for _, it := range items {
		if it.Season <= 0 || it.Episode <= 0 {
			return false
		}
	}
	return len(items) > 0
}

// specialsOnly reports whether the items of a show are specials (season 0,
// episode N) and nothing else: a request made for the specials a torrent holds.
func specialsOnly(items []store.Item) bool {
	special := false
	for _, it := range items {
		if !requests.IsSpecial(it) {
			return false
		}
		special = true
	}
	return special
}
