package web

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/view"
)

// inUse reports whether g is a download its item uses now: neither replaced
// nor gone from the downloads.
func inUse(g store.Grab) bool { return liveGrab(g) && g.State != store.GrabMissing }

// usedBy reports whether g is a download the item cur itself uses.
func usedBy(g store.Grab, cur itemKey) bool {
	return g.Season == cur.s && g.Episode == cur.e && inUse(g)
}

// sayInUse makes a row that is the torrent of a download in use say so
// (message 597): «in uso» in green in the place of «non più in elenco», of the
// badge of the search and of its reason, which nobody cares about for what is
// already there, and the state in plain words. A torrent added by hand keeps
// its amber «a mano» (message 488), with «in uso» beside it.
func (r *releaseRow) sayInUse(grabs []store.Grab, cur itemKey) {
	if !r.InUse {
		return
	}
	if !r.Hand {
		r.Label, r.Tone = "in uso", view.ToneOK
	}
	r.Reason, r.Discard = "", ""
	for _, g := range grabs {
		if usedBy(g, cur) && r.Taken == view.GrabStateLabel(g.State) {
			r.Use = view.GrabUseLabel(g.State)
		}
	}
}

// inUseInSight moves to the top the rows of the downloads in use that would
// not be among the first shown.
func inUseInSight(rows []releaseRow, shown int) []releaseRow {
	var top, rest []releaseRow
	for i, r := range rows {
		if i >= shown && (r.InUse || slices.ContainsFunc(r.Copies, func(c releaseRow) bool { return c.InUse })) {
			top = append(top, r)
		} else {
			rest = append(rest, r)
		}
	}
	return append(top, rest...)
}

// fillInUse gives the row of the download g what neither its grab nor the
// search of its item say: the indexers, the codec, the points, the quality and
// the page on the indexer, from the grab of the request that sent the same
// torrent and from its row in the search of that one's item. The codec, when no
// search says it, is the one of the name.
func (s *Server) fillInUse(ctx context.Context, row *releaseRow, g store.Grab, grabs []store.Grab, req store.Request) {
	row.InUse = true
	if row.Hand {
		return
	}
	known := row.Scored && row.Status != store.FoundFiltered && row.Codec != ""
	if known && row.Indexers != "" {
		return
	}
	same := []store.Grab{g}
	for _, o := range grabs {
		if o.ID != g.ID && slices.ContainsFunc(o.IDs(), func(id string) bool { return id != "" && slices.Contains(g.IDs(), id) }) {
			same = append(same, o)
		}
	}
	// The grab of the same release first: it is the one that downloaded it.
	slices.SortStableFunc(same, func(a, b store.Grab) int {
		return cmp.Compare(btoi(a.ReleaseID != g.ReleaseID), btoi(b.ReleaseID != g.ReleaseID))
	})
	copies, names := []string{row.rawIndexers}, []string{}
	for _, c := range row.ofGrab {
		copies = append(copies, c.rawIndexers)
	}
	score, codec, quality := 0, "", ""
	for _, o := range same {
		score, quality = cmp.Or(score, o.Score), cmp.Or(quality, o.Quality)
		if o.Indexer == "" || len(names) > 0 {
			continue
		}
		found, err := s.opt.Store.Found(ctx, g.RequestID, o.Season, o.Episode)
		if err != nil {
			s.log.Warn("search of a download in use not read for the list of the releases", "request", g.RequestID, "grab", o.ID, "err", err)
		}
		from := o.Indexer
		if i := slices.IndexFunc(found, func(f store.FoundRelease) bool { return f.ReleaseID == o.ReleaseID }); i >= 0 {
			f := found[i]
			from = cmp.Or(f.Indexers, from)
			row.Details = cmp.Or(row.Details, indexer.DetailsURL(f.Details, ""))
			if f.Status != store.FoundFiltered {
				score, codec, quality = cmp.Or(score, f.Score), cmp.Or(codec, f.Codec), cmp.Or(quality, f.Quality)
			}
		}
		names = append(names, from)
	}
	row.rawIndexers = strings.Join(slices.DeleteFunc(append(names, copies...), func(n string) bool { return n == "" }), ",")
	row.Indexers = view.IndexerList(row.rawIndexers)
	if known {
		return
	}
	if row.Quality = cmp.Or(quality, row.Quality); score != 0 {
		row.Score, row.Scored = score, true
	} else if row.Status == store.FoundFiltered || row.Found {
		row.Scored = false
	}
	if row.Codec = cmp.Or(row.Codec, codec); row.Codec == "" && s.opt.TorrentBrowser != nil {
		row.Codec = s.opt.TorrentBrowser.Annotate(indexer.Release{Title: g.Title, Size: g.Size}, req.OriginalLanguage, requests.ItalianTitles(req)).Codec
	}
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}
