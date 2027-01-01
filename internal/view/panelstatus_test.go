package view

import (
	"maps"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// The one status of a request in its panel (R11, 30 November; texts of the
// user, messages 164 and 166 and the addition of «offline»).
func TestPanelStatus(t *testing.T) {
	t.Parallel()
	h := func(c string) string {
		s := ""
		for range 40 {
			s += c
		}
		return s
	}
	grab := func(c string, st store.GrabState, p float64) store.Grab {
		return store.Grab{InfoHash: h(c), State: st, Progress: p}
	}
	live := Live{OK: true}
	sched := func(season int, st store.ScheduleState) store.Schedule {
		return store.Schedule{Season: season, State: st}
	}
	movie := store.Request{Kind: "movie"}
	show := store.Request{Kind: "tv"}
	followed := store.Request{Kind: "tv", Followed: true}
	onlyNew := store.Request{Kind: "tv", Followed: true, SeenSeason: 3}
	followedOver := store.Request{Kind: "tv", Followed: true, TMDBStatus: "Ended"}
	item := func(season int, st store.State) store.Item { return store.Item{Season: season, State: st} }
	special := func(ep int, st store.State) store.Item { return store.Item{Season: 0, Episode: ep, State: st} }
	queued := grab("q", store.GrabDownloading, .42)
	queued.Note = requests.QueuedNote

	badges := maps.Clone(badges) // each case takes its own off: what is left has no case
	for _, c := range []struct {
		name      string
		req       store.Request
		items     []store.Item
		grabs     []store.Grab
		concluded bool
		live      *Live
		scheds    []store.Schedule
		off       bool // SCHEDULER=false
		searching bool
		offline   string
		want      string
	}{
		{name: "asked, scheduler on", req: movie, items: []store.Item{item(0, store.StateRequested)}, want: "In ricerca"},
		{name: "asked, scheduler off", req: movie, items: []store.Item{item(0, store.StateRequested)}, off: true, want: "Ricerca sospesa"},
		{name: "a release chosen, not sent", req: movie, items: []store.Item{item(0, store.StateChosen)}, want: "In ricerca"},
		{name: "a search by hand", req: movie, items: []store.Item{item(0, store.StateRequested)}, off: true, searching: true, want: "In ricerca"},
		{name: "downloading", req: movie, items: []store.Item{item(0, store.StateSent)}, grabs: []store.Grab{grab("a", store.GrabDownloading, .42)}, concluded: true, want: "In download 42%"},
		{name: "queued", req: movie, items: []store.Item{item(0, store.StateSent)}, grabs: []store.Grab{queued}, concluded: true, want: "In coda 42%"},
		{name: "checking its pieces", req: movie, items: []store.Item{item(0, store.StateSent)}, grabs: []store.Grab{grab("a", store.GrabDownloading, .42)}, concluded: true,
			live: &Live{OK: true, Torrents: []download.Torrent{{Hash: h("a"), Checking: true}}}, want: "In controllo"},
		{name: "downloaded, to import", req: movie, items: []store.Item{item(0, store.StateSent)}, grabs: []store.Grab{grab("a", store.GrabCompleted, 1)}, concluded: true, want: "Scaricato, in importazione"},
		{name: "blocked", req: movie, items: []store.Item{item(0, store.StateSent)}, grabs: []store.Grab{grab("a", store.GrabStalled, .3)}, concluded: true, want: "Bloccata"},
		{name: "import failed", req: movie, items: []store.Item{item(0, store.StateSent)}, grabs: []store.Grab{grab("a", store.GrabImportFailed, 1)}, concluded: true, want: "Import non riuscito"},
		{name: "torrent vanished", req: movie, items: []store.Item{item(0, store.StateSent)}, grabs: []store.Grab{grab("a", store.GrabMissing, .5)}, concluded: true, want: "Torrent scomparso"},
		{name: "send refused", req: movie, items: []store.Item{item(0, store.StateChosen)}, scheds: []store.Schedule{{State: store.ScheduleActive, LastResult: "refused"}}, want: "Invio rifiutato"},
		{name: "available", req: movie, items: []store.Item{item(0, store.StateSent)}, grabs: []store.Grab{grab("a", store.GrabImported, 1)}, concluded: true, want: "Disponibile"},
		{name: "nothing suitable, searched again", req: movie, items: []store.Item{item(0, store.StateNotFound)}, scheds: []store.Schedule{sched(0, store.ScheduleActive)},
			want: "Nessuna release adatta, proseguo in background"},
		{name: "nothing suitable, scheduler off", req: movie, items: []store.Item{item(0, store.StateNotFound)}, scheds: []store.Schedule{sched(0, store.ScheduleActive)}, off: true,
			want: "Nessuna release adatta, ricerca sospesa"},
		{name: "nothing suitable, given up", req: movie, items: []store.Item{item(0, store.StateNotFound)}, scheds: []store.Schedule{sched(0, store.ScheduleSuspended)},
			want: "Nessuna release adatta, ricerca sospesa"},
		{name: "nothing suitable, no row", req: movie, items: []store.Item{item(0, store.StateNotFound)}, want: "Nessuna release adatta, ricerca sospesa"},
		{name: "partly, searching", req: show, items: []store.Item{item(1, store.StateSent), item(2, store.StateRequested)}, grabs: []store.Grab{grab("a", store.GrabImported, 1)},
			want: "Parziale, in ricerca"},
		{name: "partly, downloading", req: show, items: []store.Item{item(1, store.StateSent), item(2, store.StateSent)},
			grabs: []store.Grab{grab("a", store.GrabImported, 1), grab("b", store.GrabDownloading, .42)}, want: "Parziale, in download 42%"},
		{name: "partly, nothing suitable", req: show, items: []store.Item{item(1, store.StateSent), item(2, store.StateNotFound)}, grabs: []store.Grab{grab("a", store.GrabImported, 1)},
			scheds: []store.Schedule{sched(1, store.ScheduleSuspended), sched(2, store.ScheduleActive)}, want: "Parziale, nessuna release adatta, proseguo in background"},
		{name: "partly, nothing suitable, suspended", req: show, items: []store.Item{item(1, store.StateSent), item(2, store.StateNotFound)}, grabs: []store.Grab{grab("a", store.GrabImported, 1)},
			scheds: []store.Schedule{sched(1, store.ScheduleActive), sched(2, store.ScheduleSuspended)}, want: "Parziale, nessuna release adatta, ricerca sospesa"},
		{name: "partly, blocked", req: show, items: []store.Item{item(1, store.StateSent), item(2, store.StateSent)},
			grabs: []store.Grab{grab("a", store.GrabImported, 1), grab("b", store.GrabStalled, .2), grab("c", store.GrabDownloading, .5)}, want: "Parziale, bloccata"},
		{name: "partly, import failed", req: show, items: []store.Item{item(1, store.StateSent), item(2, store.StateSent)},
			grabs: []store.Grab{grab("a", store.GrabImported, 1), grab("b", store.GrabImportFailed, 1)}, want: "Parziale, import non riuscito"},
		{name: "partly, torrent vanished", req: show, items: []store.Item{item(1, store.StateSent), item(2, store.StateSent)},
			grabs: []store.Grab{grab("a", store.GrabImported, 1), grab("b", store.GrabMissing, .4)}, want: "Parziale, torrent scomparso"},
		{name: "partly, send refused", req: show, items: []store.Item{item(1, store.StateSent), item(2, store.StateChosen)}, grabs: []store.Grab{grab("a", store.GrabImported, 1)},
			scheds: []store.Schedule{{Season: 2, State: store.ScheduleActive, LastResult: "refused"}}, want: "Parziale, invio rifiutato"},
		{name: "partly, checking", req: show, items: []store.Item{item(1, store.StateSent), item(2, store.StateSent)},
			grabs: []store.Grab{grab("a", store.GrabImported, 1), grab("b", store.GrabDownloading, .4)},
			live:  &Live{OK: true, Torrents: []download.Torrent{{Hash: h("b"), Checking: true}}}, want: "Parziale, in controllo"},
		{name: "partly, to import", req: show, items: []store.Item{item(1, store.StateSent), item(2, store.StateSent)},
			grabs: []store.Grab{grab("a", store.GrabImported, 1), grab("b", store.GrabCompleted, 1)}, want: "Parziale, in importazione"},
		{name: "partly, queued", req: show, items: []store.Item{item(1, store.StateSent), item(2, store.StateSent)},
			grabs: []store.Grab{grab("a", store.GrabImported, 1), queued}, want: "Parziale, in coda 42%"},
		{name: "a show concluded, no download to count", req: show, items: []store.Item{item(1, store.StateSent)},
			grabs: []store.Grab{grab("a", store.GrabReplaced, .3)}, concluded: true, want: "Richiesta"},
		{name: "a search by hand, scheduler off, on a show", req: show, items: []store.Item{item(1, store.StateNotFound)}, off: true, searching: true, want: "In ricerca"},
		{name: "partly, waiting, scheduler off", req: show, items: []store.Item{item(1, store.StateSent), item(2, store.StateRequested)}, grabs: []store.Grab{grab("a", store.GrabImported, 1)},
			off: true, want: "Parziale, ricerca sospesa"},
		{name: "a show, every season imported", req: show, items: []store.Item{item(1, store.StateSent)}, grabs: []store.Grab{grab("a", store.GrabImported, 1)}, concluded: true, want: "Disponibile"},
		{name: "followed, every season imported", req: followed, items: []store.Item{item(1, store.StateSent)}, grabs: []store.Grab{grab("a", store.GrabImported, 1)}, concluded: true,
			want: "Disponibile, in attesa di nuovi episodi"},
		{name: "only the new ones, none out yet", req: onlyNew, want: "In attesa di nuovi episodi"},
		{name: "only the new ones, over on TMDB, nothing in the library", req: followedOver, want: "Seguita nel caso riprenda"},
		{name: "only the new ones, an episode in the library", req: onlyNew, grabs: []store.Grab{grab("a", store.GrabImported, 1)}, want: "Disponibile, in attesa di nuovi episodi"},
		{name: "followed, over on TMDB, every season imported", req: followedOver, items: []store.Item{item(1, store.StateSent)}, grabs: []store.Grab{grab("a", store.GrabImported, 1)}, concluded: true,
			want: "Disponibile, seguita nel caso riprenda"}, // D53
		{name: "saved data, qBittorrent", req: movie, items: []store.Item{item(0, store.StateSent)}, grabs: []store.Grab{grab("a", store.GrabDownloading, .42)}, concluded: true,
			live: &Live{}, offline: "qBittorrent", want: "In download 42% · qBittorrent offline"},
		{name: "saved data, the engine", req: movie, items: []store.Item{item(0, store.StateSent)}, grabs: []store.Grab{grab("a", store.GrabDownloading, .42)}, concluded: true,
			live: &Live{NotRead: true}, offline: "motore", want: "In download 42% · motore offline"},
		{name: "nothing pending: no offline", req: movie, items: []store.Item{item(0, store.StateSent)}, grabs: []store.Grab{grab("a", store.GrabImported, 1)}, concluded: true,
			live: &Live{}, offline: "motore", want: "Disponibile"},
		// A request of specials only: nothing is searched for it (SP-3).
		{name: "specials only, scheduler on", req: show, items: []store.Item{special(1, store.StateRequested)}, want: "Solo puntate speciali"},
		// A request of episodes only (D50): the same, with its own words.
		{name: "episodes only, scheduler on", req: show, items: []store.Item{{Season: 2, Episode: 3, State: store.StateSent}}, want: "Solo puntate scelte"},
		{name: "episodes only, downloading", req: show, items: []store.Item{{Season: 2, Episode: 3, State: store.StateSent}}, grabs: []store.Grab{grab("a", store.GrabDownloading, .42)}, want: "In download 42%"},
		{name: "specials only, scheduler off", req: show, items: []store.Item{special(1, store.StateSent), special(2, store.StateNotFound)}, off: true, want: "Solo puntate speciali"},
		{name: "specials only, imported", req: show, items: []store.Item{special(1, store.StateSent)}, grabs: []store.Grab{grab("a", store.GrabImported, 1)}, want: "Solo puntate speciali"},
		{name: "specials only, downloading", req: show, items: []store.Item{special(1, store.StateSent)}, grabs: []store.Grab{grab("a", store.GrabDownloading, .42)}, want: "In download 42%"},
		{name: "specials only, blocked", req: show, items: []store.Item{special(1, store.StateSent)}, grabs: []store.Grab{grab("a", store.GrabStalled, .3)}, want: "Bloccata"},
		{name: "specials only, a search by hand", req: show, items: []store.Item{special(1, store.StateSent)}, searching: true, want: "In ricerca"},
		{name: "specials only, only the new ones", req: onlyNew, items: []store.Item{special(1, store.StateSent)}, want: "In attesa di nuovi episodi"},
		{name: "specials and a season", req: show, items: []store.Item{special(1, store.StateSent), item(1, store.StateRequested)}, want: "In ricerca"},
	} {
		lv := live
		if c.live != nil {
			lv = *c.live
		}
		row := Row{Request: c.req, Items: c.items, Grabs: c.grabs, Concluded: c.concluded, Imported: requests.AllImported(c.grabs)}
		in := PanelIn{Row: row, Live: lv, Schedules: c.scheds, SchedulerOn: !c.off, Searching: c.searching, Offline: c.offline}
		got := PanelState(in).Text
		if got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
		// The badge: the short form of the same state (R17).
		b, ok := badges[c.name]
		if !ok {
			t.Errorf("%s: no badge in the test", c.name)
			continue
		}
		if st := PanelState(in); st.Text != got || st.Label != b.label || st.Key != b.key {
			t.Errorf("%s: state %q, badge %q (%s), want %q, %q (%s)", c.name, st.Text, st.Label, st.Key, got, b.label, b.key)
		}
		delete(badges, c.name)
	}
	for name := range badges {
		t.Errorf("a badge for %q, a case that is not in the test", name)
	}
}

type wantBadge struct {
	label string
	key   BadgeKey
}

// badges is the badge of each case of TestPanelStatus (R17, 30 November):
// the first part of the status, capitalised, without "parziale, "; for a
// show partly imported what happens now, or "Parziale" when nothing does;
// the colour of the badge of before it stands for.
var badges = map[string]wantBadge{
	"asked, scheduler on":                           {"In ricerca", BadgeSearching},
	"asked, scheduler off":                          {"Ricerca sospesa", BadgeRequested},
	"a release chosen, not sent":                    {"In ricerca", BadgeSearching},
	"a search by hand":                              {"In ricerca", BadgeSearching},
	"downloading":                                   {"In download 42%", BadgeDownloading},
	"queued":                                        {"In coda 42%", BadgeDownloading},
	"checking its pieces":                           {"In controllo", BadgeDownloading},
	"downloaded, to import":                         {"In importazione", BadgeDownloaded},
	"blocked":                                       {"Bloccata", BadgeBlocked},
	"import failed":                                 {"Import non riuscito", BadgeImportFail},
	"torrent vanished":                              {"Torrent scomparso", BadgeMissing},
	"send refused":                                  {"Invio rifiutato", BadgeRefused},
	"available":                                     {"Disponibile", BadgeAvailable},
	"nothing suitable, searched again":              {"Nessuna release", BadgeNotFound},
	"nothing suitable, scheduler off":               {"Nessuna release", BadgeNotFound},
	"nothing suitable, given up":                    {"Nessuna release", BadgeNotFound},
	"nothing suitable, no row":                      {"Nessuna release", BadgeNotFound},
	"partly, searching":                             {"Parziale", BadgePartial},
	"partly, downloading":                           {"In download 42%", BadgeDownloading},
	"partly, nothing suitable":                      {"Parziale", BadgeNotFound},
	"partly, nothing suitable, suspended":           {"Parziale", BadgeNotFound},
	"partly, blocked":                               {"Bloccata", BadgeBlocked},
	"partly, import failed":                         {"Import non riuscito", BadgeImportFail},
	"partly, torrent vanished":                      {"Torrent scomparso", BadgeMissing},
	"partly, send refused":                          {"Invio rifiutato", BadgeRefused},
	"partly, checking":                              {"In controllo", BadgeDownloading},
	"partly, to import":                             {"In importazione", BadgeDownloaded},
	"partly, queued":                                {"In coda 42%", BadgeDownloading},
	"partly, waiting, scheduler off":                {"Parziale", BadgePartial},
	"a show concluded, no download to count":        {"Richiesta", BadgeRequested},
	"a search by hand, scheduler off, on a show":    {"In ricerca", BadgeSearching},
	"a show, every season imported":                 {"Disponibile", BadgeAvailable},
	"followed, every season imported":               {"Disponibile", BadgeAvailable},
	"followed, over on TMDB, every season imported": {"Disponibile", BadgeAvailable},
	"only the new ones, none out yet":               {"In attesa", BadgeWaiting},
	"only the new ones, over on TMDB, nothing in the library": {"In attesa", BadgeWaiting},
	"only the new ones, an episode in the library":            {"Disponibile", BadgeAvailable},
	"saved data, qBittorrent":                                 {"In download 42%", BadgeDownloading},
	"saved data, the engine":                                  {"In download 42%", BadgeDownloading},
	"nothing pending: no offline":                             {"Disponibile", BadgeAvailable},
	"specials only, scheduler on":                             {"Solo speciali", BadgeRequested},
	"specials only, scheduler off":                            {"Solo speciali", BadgeRequested},
	"episodes only, scheduler on":                             {"Solo puntate", BadgeRequested},
	"episodes only, downloading":                              {"In download 42%", BadgeDownloading},
	"specials only, imported":                                 {"Solo speciali", BadgeRequested},
	"specials only, downloading":                              {"In download 42%", BadgeDownloading},
	"specials only, blocked":                                  {"Bloccata", BadgeBlocked},
	"specials only, a search by hand":                         {"In ricerca", BadgeSearching},
	"specials only, only the new ones":                        {"In attesa", BadgeWaiting},
	"specials and a season":                                   {"In ricerca", BadgeSearching},
}
