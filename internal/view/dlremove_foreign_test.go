package view

import (
	"slices"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
)

// The plan of the Download page for a torrent in conflict, or not valid, says
// that the files in its place stay whatever is chosen: they are not its own
// (outcome 509, finding 2).
func TestRemovePlanOfAConflictKeepsTheFiles(t *testing.T) {
	t.Parallel()
	for name, tor := range map[string]download.Torrent{"in conflict": {Conflict: true}, "not valid": {Invalid: true}} {
		tor.Hash, tor.Name, tor.Role, tor.ContentPath = "aa", "Film", download.RoleManual, "/dl/Film"
		p := BuildRemovePlan(RemoveInput{Hashes: []string{"aa"}, Items: []DownloadItem{{T: tor}}, SaveRoot: "/dl", MinRatio: 1})
		if len(p.Torrents) != 1 || p.Torrents[0].FilesRemovable || !slices.Contains(p.Torrents[0].Lines, "i file in /dl/Film non sono suoi: restano in ogni caso") {
			t.Errorf("%s: plan = %+v, want the files kept and said so", name, p.Torrents)
		}
	}
}
