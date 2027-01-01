package requests

import (
	"fmt"
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

// Finding 1.11 of review 571: a preview of the next season in a folder of extras is no episode of a season
// outside the request.
func TestAnExtraOfTheNextSeasonIsNoSeasonOutside(t *testing.T) {
	for _, name := range []string{"Extra/Serie.Finta.S02E01.Anteprima.mkv", "Serie.Finta.S02E01.Anteprima.mkv"} {
		files := append(episodeFiles(1, 2, 3, 4, 5, 6), namedFile{name, nil, 0.05})
		t.Run("sent by the search/"+name, func(t *testing.T) {
			w := newNamedWorld(t, 6, 6)
			w.put(t, "Serie.Finta.S01.1080p.WEB-DL.x264.ITA-P", files, false)
			w.search(t)
			w.arrive(t)
			p := w.grabOf(t, "P")
			if p.State != store.GrabImported {
				t.Errorf("the pack is %s %q, want imported", p.State, p.Note)
			}
		})
		t.Run("automatic replacement/"+name, func(t *testing.T) {
			u := newUndoWorld(t, 1, 6)
			u.put(t, fmt.Sprintf(undoTitle, "", "U"), files, false)
			res := u.up(t)
			if res.Status != UpgradeSent {
				t.Errorf("%s %q, want sent", res.Status, res.Note)
			}
		})
	}
}

// A real episode of a season the request has not stops the import as ever, alone
// or beside a preview.
func TestARealSeasonOutsideStillStops(t *testing.T) {
	t.Parallel()
	for name, more := range map[string][]namedFile{
		"alone":                               {{"Serie.Finta.S02E01.mkv", nil, 1}},
		"beside a preview":                    {{"Extra/Serie.Finta.S02E01.Anteprima.mkv", nil, 0.05}, {"Serie.Finta.S02E02.mkv", nil, 1}},
		"a big one with a word of the extras": {{"Serie.Finta.S02E01.Il.trailer.mkv", nil, 1}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newNamedWorld(t, 6, 6)
			w.put(t, "Serie.Finta.S01.1080p.WEB-DL.x264.ITA-P", append(episodeFiles(1, 2, 3, 4, 5, 6), more...), false)
			w.search(t)
			w.arrive(t)
			if p := w.grabOf(t, "P"); p.State != store.GrabImportFailed || !OutsideSeasons(p.Note) {
				t.Errorf("the pack is %s %q, want stopped for the season 2", p.State, p.Note)
			}
		})
	}
}
