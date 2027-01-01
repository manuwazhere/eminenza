package view

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// FetchFunc reads the torrents for a set of pending grabs.
type FetchFunc func(ctx context.Context, pending []store.Grab) Live

// Row is a request of the list, with everything the list says about it.
type Row struct {
	Request   store.Request
	Title     string // "Title (Year)"
	Items     []store.Item
	Grabs     []store.Grab // as qBittorrent reports them now, when it answered
	Search    string       // the search phase, e.g. "ricerca conclusa, seguita"
	Downloads string       // e.g. "download 12%", with the note of a saved value
	Concluded bool         // nothing left to search
	Imported  bool         // every download is imported
	Out       bool         // a followed show with all that is out in the library (allOut)
	Saved     bool         // the downloads are the saved ones, not live
	Badge     Badge
	Bar       Bar // the progress of the downloads in progress
	// Schedules are the rows of search_schedule of the request, for the
	// badge and the status (PanelState).
	Schedules []store.Schedule
	// Library are its rows of the library (LibraryRows), for the notes of
	// «Dettagli» (TitleNotes).
	Library []store.Schedule
	// ToChoose are the items whose release the person has to choose (message
	// 684), only of a title by hand.
	ToChoose map[requests.ItemKey]requests.Choice
}

// Group is the filter of the list a row belongs to.
type Group string

const (
	GroupRunning Group = "running"
	GroupDone    Group = "done"
	GroupProblem Group = "problem"
)

// Group says where the row is listed under the filters «In arrivo»,
// «Disponibili» and «Problemi».
func (r Row) Group() Group {
	switch {
	case r.Badge.Problem:
		return GroupProblem
	case r.Concluded && r.Imported, r.Out:
		return GroupDone
	}
	return GroupRunning
}

// List is the list of the requests.
type List struct {
	Rows []Row
	Live Live
}

// AnySaved reports whether some row shows a saved value instead of a live one.
func (l List) AnySaved() bool {
	for _, r := range l.Rows {
		if r.Saved {
			return true
		}
	}
	return false
}

// LoadList reads the requests with their states. One reading of
// qBittorrent (through fetch) serves the whole list. searching tells the
// requests whose search is running now (may be nil). schedulerOn says
// whether the automatic searches run, for the badge (PanelState). most is the
// maximum of the settings, for what there is to choose (Row.ToChoose).
func LoadList(ctx context.Context, st *store.Store, fetch FetchFunc, searching func(id int64) bool, schedulerOn bool, most ...MaxFunc) (List, error) {
	rs, err := st.Requests(ctx)
	if err != nil {
		return List{}, err
	}
	all := map[int64][]store.Grab{}
	var pending []store.Grab
	for _, r := range rs {
		grabs, err := st.Grabs(ctx, r.ID)
		if err != nil {
			return List{}, err
		}
		all[r.ID] = grabs
		pending = append(pending, grabs...)
	}
	lv := fetch(ctx, pending)
	out := List{Live: lv}
	for _, r := range rs {
		row, err := buildRow(ctx, st, r, all[r.ID], lv, searching != nil && searching(r.ID), schedulerOn, most...)
		if err != nil {
			return List{}, err
		}
		out.Rows = append(out.Rows, row)
	}
	return out, nil
}

// LoadRow reads one request the way the list shows it, for the panel of a
// title that refreshes by itself. A missing request is store.ErrNotFound.
func LoadRow(ctx context.Context, st *store.Store, id int64, fetch FetchFunc, searching, schedulerOn bool, most ...MaxFunc) (Row, Live, error) {
	r, err := st.Request(ctx, id)
	if err != nil {
		return Row{}, Live{}, err
	}
	grabs, err := st.Grabs(ctx, id)
	if err != nil {
		return Row{}, Live{}, err
	}
	lv := fetch(ctx, grabs)
	row, err := buildRow(ctx, st, r, grabs, lv, searching, schedulerOn, most...)
	return row, lv, err
}

func buildRow(ctx context.Context, st *store.Store, r store.Request, grabs []store.Grab, lv Live, searching, schedulerOn bool, most ...MaxFunc) (Row, error) {
	now := time.Now()
	items, err := st.Items(ctx, r.ID)
	if err != nil {
		return Row{}, err
	}
	var choose map[requests.ItemKey]requests.Choice
	if r.ByHand {
		svc := &requests.Service{Store: st}
		if len(most) > 0 {
			svc.MaxResolution = most[0]
		}
		if choose, err = svc.ToChoose(ctx, r); err != nil {
			return Row{}, err
		}
	}
	var states []string
	for _, it := range items {
		if it.Episode > 0 {
			continue
		}
		label := StateLabel(it.State)
		if _, ok := choose[requests.ItemKey{Season: it.Season}]; ok {
			label = toChooseLabel
		}
		if r.Kind == string(tmdb.KindShow) {
			label = fmt.Sprintf("S%02d %s", it.Season, label)
		}
		states = append(states, label)
	}
	live := lv.Overlay(grabs)
	downloads, imported := DownloadSummary(live)
	row := Row{Request: r, Title: NameYear(r), Items: items, Grabs: live, Imported: imported, ToChoose: choose}
	if note := lv.ShortNote(grabs); note != "" {
		downloads += note
		row.Saved = true
	}
	row.Downloads = downloads
	if len(states) == 0 && r.Kind == string(tmdb.KindShow) && r.Followed {
		// Followed with no season asked for: it waits for the next one.
		states = append(states, fmt.Sprintf("in attesa della stagione %d", r.SeenSeason+1))
	}
	row.Concluded = requests.SearchConcluded(r, items)
	row.Search = SearchPhase(row.Concluded, states, imported)
	if r.Followed {
		row.Search += ", seguita"
	}
	scheds, _ := st.Schedules(ctx, r.ID) // only the badge and the status use them
	row.Library = LibraryRows(scheds)
	scheds = ItemRows(scheds) // not the library rows (D48)
	row.Schedules = scheds
	if r.Kind == string(tmdb.KindShow) && r.Followed && row.Imported && hasLibrary(live) {
		if row.Out, err = allOut(ctx, st, r, items, now); err != nil {
			return Row{}, err
		}
	}
	// The kind of the badge (a problem or not, for the filters) and its
	// percentage are those of before; its words and colour are the short
	// form of the status of the panel, so that the two never disagree (R17).
	row.Badge = StatusOf(r, items, live, row.Concluded, imported, scheds, searching)
	s := PanelState(PanelIn{Row: row, Live: lv, Schedules: scheds, SchedulerOn: schedulerOn, Searching: searching})
	row.Badge.Key, row.Badge.Label = s.Key, s.Label
	if row.Out && s.Key == BadgeAvailable || s.Key == BadgeToChoose {
		row.Badge.Problem = false // what is not found is not out yet, or waits for the person
	}
	row.Bar = BarOf(live, lv)
	return row, nil
}

func hasLibrary(grabs []store.Grab) bool {
	return slices.ContainsFunc(grabs, func(g store.Grab) bool { return g.State == store.GrabImported || g.State == store.GrabPartial })
}

// allOut reports whether every episode out by now of the seasons asked for was
// sent (with every download imported: it is in the library). One whose episodes
// are not known counts as out unless its day is still to come.
func allOut(ctx context.Context, st *store.Store, r store.Request, items []store.Item, now time.Time) (bool, error) {
	eps, err := st.Episodes(ctx, r.ID)
	if err != nil {
		return false, err
	}
	seasons, err := st.Seasons(ctx, r.ID)
	if err != nil {
		return false, err
	}
	sent := map[[2]int]bool{}
	for _, it := range items {
		sent[[2]int{it.Season, it.Episode}] = it.State == store.StateSent
	}
	for _, it := range items {
		if it.Season == 0 || it.Episode != 0 || it.State == store.StateSent {
			continue
		}
		known := false
		for _, e := range eps {
			if e.Season != it.Season {
				continue
			}
			known = true
			if requests.EpisodeAired(e, now) && !sent[[2]int{e.Season, e.Episode}] {
				return false, nil
			}
		}
		if !known && !slices.ContainsFunc(seasons, func(s store.Season) bool { return s.Season == it.Season && s.AirDate.After(now) }) {
			return false, nil
		}
	}
	return true, nil
}
