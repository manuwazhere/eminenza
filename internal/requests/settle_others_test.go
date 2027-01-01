package requests

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

// The season said it was sent for all its episodes; the one of a failed import is
// searched again, and the others, that are in the library, say it for themselves,
// or they would be searched too (message 579; message 624, 0).
func TestTheOthersOfASeasonOpenedAgain(t *testing.T) {
	t.Parallel()
	w := newNamedWorld(t, 4, 4)
	e3 := w.grab(t, 1, 3, "Serie.Finta.S01E03.1080p.WEB-DL.x264.ITA-M", store.GrabReplaced) // discarded, as its caller writes first
	p := w.grab(t, 1, 0, "Serie.Finta.S01.1080p.WEB-DL.x264.ITA-P", store.GrabPartial)
	for _, e := range []int{1, 2, 4} {
		w.oldFile(t, p, filepath.Join(w.root, "series", "Serie Finta", fmt.Sprintf("Serie Finta - S01E%02d.mkv", e)), "p", 1, e)
	}
	w.setItem(t, 1, 0, store.StateSent, "")
	if err := w.svc.reopenItems(ctx, e3, store.StateChosen, "scartata"); err != nil {
		t.Fatal(err)
	}
	items := w.itemsOf(t, 1)
	for e, want := range map[int]store.State{0: store.StatePartial, 1: store.StateSent, 2: store.StateSent, 3: store.StateChosen, 4: store.StateSent} {
		if items[e].State != want {
			t.Errorf("episode %d: %q, want %q", e, items[e].State, want)
		}
	}
}
