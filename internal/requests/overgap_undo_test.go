package requests

import (
	"testing"

	"github.com/manuwazhere/eminenza/internal/schedule"
	"github.com/manuwazhere/eminenza/internal/store"
)

// A release over the size limit taken for the missing episodes, a magnet, whose
// files are no good in the end (message 658, 4): what is in the library stays,
// the missing episodes are to be searched, the release is discarded and not
// taken again.
func TestAReleaseOverTheLimitWhoseFilesAreNoGood(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		files []namedFile
	}{
		{"names that say nothing", []namedFile{{"a.mkv", nil, 30}, {"b.mkv", nil, 30}, {"c.mkv", nil, 30}}},
		{"only those that are there", []namedFile{{"Serie.Finta.S01E01.mkv", []int{1}, 30}, {"Serie.Finta.S01E02.mkv", []int{2}, 30}, {"Serie.Finta.S01E03.mkv", []int{3}, 30}}},
		{"no video", []namedFile{{"leggimi.txt", nil, 90}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w := newNamedWorld(t, 6, 6)
			w.svc.Bands = func(string) schedule.Policy { return WaitBands }
			for e := 1; e <= 3; e++ {
				w.thereAs(t, e, e, "1080p", "A", "torrent")
				if err := w.st.SetItem(ctx, w.req.ID, 1, e, store.StateSent, ""); err != nil {
					t.Fatal(err)
				}
			}
			lib := w.snap(t)
			w.put(t, "Serie.Finta.S01.1080p.WEB-DL.x264.ITA-BIG", c.files, true)
			if _, err := w.svc.Process(ctx, w.req.ID, false); err != nil {
				t.Fatal(err)
			}
			if !w.sentGroup(t, "BIG") {
				t.Fatal("setup: the large release was not sent")
			}
			w.arrive(t)
			for range 3 {
				w.check(t)
			}
			if now := w.snap(t); !now.sameLibrary(lib) {
				t.Errorf("the library changed:\n%s\nit was\n%s", now, lib)
			}
			grabs, _ := w.st.Grabs(ctx, w.req.ID)
			if g := w.grabOf(t, "BIG"); g.State != store.GrabReplaced || g.RemovePending || w.has(g.InfoHash) {
				t.Errorf("the large one is %s %q, pending %v, in the client %v", g.State, g.Note, g.RemovePending, w.has(g.InfoHash))
			}
			for e := 4; e <= 6; e++ {
				if it := w.itemsOf(t, 1)[e]; it.State != store.StateRequested {
					t.Errorf("the episode %d is %s %q, want to be searched", e, it.State, it.Note)
				}
			}
			n := len(grabs)
			if _, err := w.svc.Process(ctx, w.req.ID, false); err != nil {
				t.Fatal(err)
			}
			if grabs, _ = w.st.Grabs(ctx, w.req.ID); len(grabs) != n {
				t.Errorf("taken again: %d downloads, they were %d", len(grabs), n)
			}
		})
	}
}
