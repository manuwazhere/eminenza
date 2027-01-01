package view

import (
	"context"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// ItemDetail is an item of a request with its downloads and the releases
// the last search found for it.
type ItemDetail struct {
	Item  store.Item
	Grabs []store.Grab // as shown (live when qBittorrent answered)
	Found []store.FoundRelease
}

// Detail is everything `request show` says about a request.
type Detail struct {
	Request   store.Request
	Runtime   string // "durata 131 min"...
	Items     []ItemDetail
	Grabs     []store.Grab // as shown
	Live      Live
	Downloads string // "download 12%"...
	Imported  bool   // every download is imported
	Concluded bool   // nothing left to search
	DataNote  string // where the numbers of the downloads come from
	Imports   []store.Import
	Schedules []store.Schedule // the rows of the items of the request (not the library rows)
	// Library are the rows of the library items of the request searched
	// again for a better release (D48).
	Library []store.Schedule
	Events  []store.Event
	Badge   Badge
}

// LoadDetail reads a request with everything around it. fetch reads
// qBittorrent for its pending downloads; fallback gives the length the size
// limits use when TMDB gives none. A missing request is store.ErrNotFound.
func LoadDetail(ctx context.Context, st *store.Store, id int64, fetch FetchFunc, fallback func(episode bool) (int, bool), searching bool) (Detail, error) {
	r, err := st.Request(ctx, id)
	if err != nil {
		return Detail{}, err
	}
	items, err := st.Items(ctx, id)
	if err != nil {
		return Detail{}, err
	}
	saved, err := st.Grabs(ctx, id)
	if err != nil {
		return Detail{}, err
	}
	eps, err := st.Episodes(ctx, id)
	if err != nil {
		return Detail{}, err
	}
	d := Detail{Request: r, Runtime: RuntimeText(r, eps, fallback)}
	d.Live = fetch(ctx, saved)
	d.Grabs = d.Live.Overlay(saved)
	d.Downloads, d.Imported = DownloadSummary(d.Grabs)
	d.DataNote = d.Live.DataNote(d.Grabs)
	d.Concluded = requests.SearchConcluded(r, items)
	for _, it := range items {
		idt := ItemDetail{Item: it}
		for _, g := range d.Grabs {
			if g.Season == it.Season && g.Episode == it.Episode {
				idt.Grabs = append(idt.Grabs, g)
			}
		}
		if idt.Found, err = st.Found(ctx, r.ID, it.Season, it.Episode); err != nil {
			return Detail{}, err
		}
		d.Items = append(d.Items, idt)
	}
	if d.Imports, err = st.Imports(ctx, r.ID); err != nil {
		return Detail{}, err
	}
	d.Schedules, _ = st.Schedules(ctx, r.ID) // a failure here only hides the automatic search
	d.Library = LibraryRows(d.Schedules)
	d.Schedules = ItemRows(d.Schedules) // not the library rows (D48)
	if d.Events, err = st.Events(ctx, r.ID); err != nil {
		return Detail{}, err
	}
	d.Badge = StatusOf(r, items, d.Grabs, d.Concluded, d.Imported, d.Schedules, searching)
	return d, nil
}
