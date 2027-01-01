package view

import (
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
)

// A retiring torrent goes at once, complete or not, with no yes below the
// minimum: it is never planned as not complete (the guard of
// ErrBecameComplete is for one added by hand), and its completing between
// the plan and the confirmation does not change the plan (fourth review of
// 21 November, note 4). One added by hand still is.
func TestRetiringNeverPlannedIncomplete(t *testing.T) {
	t.Parallel()
	plan := func(progress float64) RemovePlan {
		return BuildRemovePlan(RemoveInput{
			Hashes: []string{"aa", "bb"},
			Items: []DownloadItem{
				{T: download.Torrent{Hash: "aa", Name: "Vecchio", Progress: progress, Role: download.RoleRetiring, ContentPath: "/dl/Vecchio", Ratio: .3}},
				{T: download.Torrent{Hash: "bb", Name: "A mano", Progress: .5, Role: download.RoleManual, ContentPath: "/dl/A mano", Ratio: .3}},
			},
			SaveRoot: "/dl", MinRatio: 1,
		})
	}
	before, after := plan(.5), plan(1)
	if len(before.Retiring) != 1 || before.Retiring[0].Incomplete {
		t.Errorf("retiring not complete = %+v, want not planned as not complete", before.Retiring)
	}
	if len(before.Torrents) != 1 || !before.Torrents[0].Incomplete {
		t.Errorf("added by hand not complete = %+v, want planned as not complete", before.Torrents)
	}
	if before.Hash != after.Hash {
		t.Error("the plan changed when the retiring torrent completed: its confirmation would be refused for nothing")
	}
}
