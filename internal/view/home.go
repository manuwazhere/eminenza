package view

import (
	"sort"
	"time"
)

// HomeSplit is the requests of the home page, each in one row only.
type HomeSplit struct {
	Downloading []Row // active downloads, the furthest along first
	Mine        []Row // the rest that is not finished, with the problems first
	Recent      []Row // imported within the recent window, the latest first
}

// SplitHome puts every request in one row, by its state:
//   - Downloading: a download in progress (not a blocked one), by progress,
//     highest first;
//   - Recent: everything is imported and the last import is within recent of
//     now (a finished request older than that is on no row: it is done);
//   - Mine: the rest, problems first. A followed show that is waiting for its
//     next episodes is not finished, so it stays here.
//
// lastImport has the time of the last import of each request.
func SplitHome(rows []Row, lastImport map[int64]time.Time, now time.Time, recent time.Duration) HomeSplit {
	var h HomeSplit
	var problems, others []Row
	for _, r := range rows {
		at, imported := lastImport[r.Request.ID]
		switch {
		case r.Bar.Show && !r.Bar.Blocked:
			h.Downloading = append(h.Downloading, r)
		case r.Imported && imported && !r.Badge.Problem && now.Sub(at) <= recent:
			h.Recent = append(h.Recent, r)
		case r.Concluded && r.Imported && !r.Badge.Problem:
			// finished, and not new any more
		case r.Badge.Problem:
			problems = append(problems, r)
		default:
			others = append(others, r)
		}
	}
	sort.SliceStable(h.Downloading, func(i, j int) bool { return h.Downloading[i].Bar.Percent > h.Downloading[j].Bar.Percent })
	sort.SliceStable(h.Recent, func(i, j int) bool {
		return lastImport[h.Recent[i].Request.ID].After(lastImport[h.Recent[j].Request.ID])
	})
	h.Mine = append(problems, others...)
	return h
}
