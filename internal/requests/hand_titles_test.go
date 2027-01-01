package requests

import (
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

// linkedFor links by hand the torrent name, with files, for some episodes only,
// and lets it finish.
func (w *namedWorld) linkedFor(t *testing.T, name string, files []namedFile, eps ...int) {
	t.Helper()
	plan, err := w.adoptPlan(t, name, &AdoptTarget{Season: 1, Episodes: eps})
	if err != nil {
		t.Fatal(err)
	}
	w.files[plan.InfoHash] = files
	if _, err := w.svc.Adopt(ctx, plan); err != nil {
		t.Fatal(err)
	}
	w.arrive(t)
}

// Of a release of several episodes linked for one, only the files it gives are
// checked, and those that have the title of that episode (finding R3).
func TestARangeLinkedForOneEpisode(t *testing.T) {
	t.Parallel()
	const name = "Serie.Finta.S01E01-E06.1080p.WEB-DL.x264.ITA-H"
	world := func(t *testing.T) *namedWorld {
		w := newNamedWorld(t, 6, 6)
		w.tmdbTitled(t, true)
		return w
	}
	t.Run("two others are swapped", func(t *testing.T) {
		t.Parallel()
		w := world(t)
		w.linkedFor(t, name, []namedFile{numbered(1, 1), numbered(2, 2), numbered(3, 3), numbered(4, 4), numbered(5, 6), numbered(6, 5)}, 2)
		if g := w.grabOf(t, "H"); g.State != store.GrabImported {
			t.Fatalf("the download is %s, %q", g.State, g.Note)
		}
		w.all(t, "2")
		w.right(t)
	})
	t.Run("two others are swapped, and its file says no title", func(t *testing.T) {
		t.Parallel()
		w := world(t)
		w.linkedFor(t, name, []namedFile{numbered(1, 1), untitledFile(2, 2), numbered(3, 3), numbered(4, 4), numbered(5, 6), numbered(6, 5)}, 2)
		w.all(t, "2")
		w.right(t)
	})
	t.Run("two of three are swapped", func(t *testing.T) {
		t.Parallel()
		w := world(t)
		w.linkedFor(t, name, []namedFile{numbered(1, 1), numbered(2, 2), numbered(3, 3), numbered(4, 4), numbered(5, 6), numbered(6, 5)}, 2, 5)
		if g := w.grabOf(t, "H"); !TitlesApart(g.Note) {
			t.Fatalf("the download is %s, %q", g.State, g.Note)
		}
		w.resolve(t, "H", FailedTitles)
		w.check(t)
		w.all(t, "2, 5")
		w.right(t)
	})
	// The file with its number is another one, and it says so: which one it is, is
	// told by the files the download does not take.
	t.Run("it is one of the swapped", func(t *testing.T) {
		t.Parallel()
		w := world(t)
		w.linkedFor(t, name, []namedFile{numbered(1, 1), numbered(2, 5), numbered(3, 3), numbered(4, 4), numbered(5, 2), numbered(6, 6)}, 2)
		if g := w.grabOf(t, "H"); !TitlesApart(g.Note) {
			t.Fatalf("the download is %s, %q", g.State, g.Note)
		}
		w.resolve(t, "H", FailedTitles)
		w.check(t)
		w.all(t, "2")
		w.right(t)
	})
	t.Run("another has its title, and its file says none", func(t *testing.T) {
		t.Parallel()
		w := world(t)
		w.linkedFor(t, name, []namedFile{numbered(1, 1), untitledFile(2, 5), numbered(3, 3), numbered(4, 4), numbered(5, 2), numbered(6, 6)}, 2)
		if g := w.grabOf(t, "H"); !TitlesApart(g.Note) {
			t.Fatalf("the download is %s, %q", g.State, g.Note)
		}
		w.resolve(t, "H", FailedTitles)
		w.check(t)
		w.all(t, "2")
		w.right(t)
	})
}
