package view

import (
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/store"
)

func TestSplitHomePutsEveryRequestInOneRow(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)
	row := func(id int64, mod func(*Row)) Row {
		r := Row{Request: store.Request{ID: id}}
		mod(&r)
		return r
	}
	rows := []Row{
		row(1, func(r *Row) { r.Bar = Bar{Show: true, Percent: 20} }),
		row(2, func(r *Row) { r.Bar = Bar{Show: true, Percent: 80} }),
		row(3, func(r *Row) { r.Bar = Bar{Show: true, Percent: 50, Blocked: true}; r.Badge = Badge{Problem: true} }), // blocked: a problem, not a download
		row(4, func(r *Row) { r.Concluded, r.Imported = true, true }),                                                // imported yesterday
		row(5, func(r *Row) { r.Concluded, r.Imported = true, true }),                                                // imported long ago: nowhere
		row(6, func(r *Row) {}),                                                                        // waiting
		row(7, func(r *Row) { r.Badge = Badge{Problem: true} }),                                        // not found
		row(8, func(r *Row) { r.Imported = true }),                                                     // followed show, an episode came yesterday
		row(9, func(r *Row) { r.Imported = true }),                                                     // followed show, quiet for a month: still being followed
		row(10, func(r *Row) { r.Concluded, r.Imported = true, true; r.Badge = Badge{Problem: true} }), // imported but with a problem
	}
	last := map[int64]time.Time{4: now.Add(-24 * time.Hour), 5: now.Add(-30 * 24 * time.Hour), 8: now.Add(-2 * time.Hour), 9: now.Add(-30 * 24 * time.Hour), 10: now.Add(-time.Hour)}
	h := SplitHome(rows, last, now, 7*24*time.Hour)

	ids := func(rs []Row) []int64 {
		var out []int64
		for _, r := range rs {
			out = append(out, r.Request.ID)
		}
		return out
	}
	eq := func(name string, got, want []int64) {
		t.Helper()
		if len(got) != len(want) {
			t.Errorf("%s = %v, want %v", name, got, want)
			return
		}
		for i := range got {
			if got[i] != want[i] {
				t.Errorf("%s = %v, want %v", name, got, want)
				return
			}
		}
	}
	eq("downloading (furthest first)", ids(h.Downloading), []int64{2, 1})
	eq("recent (latest first)", ids(h.Recent), []int64{8, 4})
	eq("mine (problems first)", ids(h.Mine), []int64{3, 7, 10, 6, 9})
	seen := map[int64]int{}
	for _, rs := range [][]Row{h.Downloading, h.Recent, h.Mine} {
		for _, r := range rs {
			seen[r.Request.ID]++
		}
	}
	for id, n := range seen {
		if n != 1 {
			t.Errorf("request %d is on %d rows", id, n)
		}
	}
}
