package requests

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"slices"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download/downloadtest"
	"github.com/manuwazhere/eminenza/internal/store"
)

// What the three reviews of message 570 found.

// completes ends the download of a group alone, with its files.
func (w *namedWorld) completes(t *testing.T, group string) {
	t.Helper()
	g := w.grabOf(t, group)
	folder, files := w.folderOf(g), map[string]string{}
	for _, f := range w.files[g.InfoHash] {
		files[folder+"/"+f.name] = f.truth()
	}
	for i := range w.qbt.Entries {
		if w.qbt.Entries[i].Hash == g.InfoHash {
			w.qbt.Entries[i].SavePath = w.downloads()
			w.qbt.Entries[i].ContentPath = filepath.Join(w.downloads(), folder)
		}
	}
	w.complete(t, g.InfoHash, files)
}

// exec changes the database as no method of the store does.
func (w *namedWorld) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+w.st.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(query, args...); err != nil {
		t.Fatal(err)
	}
}

// inLibraryByHand is an episode in the library, of a download chosen by hand.
func (w *namedWorld) inLibraryByHand(t *testing.T, e int) {
	t.Helper()
	g := w.grab(t, 1, e, fmt.Sprintf("Serie.Finta.S01E%02d.1080p.WEB-DL.x264.ITA-H%d", e, e), store.GrabImported)
	w.exec(t, "UPDATE grabs SET method=? WHERE id=?", MethodManual, g.ID)
	w.oldFile(t, g, filepath.Join(w.root, "series", "Serie Finta", fmt.Sprintf("Serie Finta - S01E%02d.mkv", e)), "mine", 1, e)
}

// A pack is complete while the one beside it, which has other episodes, has not
// said its files yet: it is imported, and not thrown away as useless.
func TestAPackCompleteBesideOneThatDoesNotSayItsFiles(t *testing.T) {
	t.Parallel()
	for _, magnet := range []bool{true, false} {
		w := newNamedWorld(t, 6, 6)
		w.season(t, ".Parte.1", "1080p", "A", 1, 3)
		w.round(t, true)
		b := w.season(t, ".Parte.2", "1080p", "B", 4, 6)
		if magnet {
			w.asMagnet(b)
		}
		w.search(t)
		if got := w.groups(t); got != "A B" {
			t.Fatalf("sent %q, want both parts", got)
		}
		w.completes(t, "A")
		w.check(t)
		w.check(t)
		if g := w.grabOf(t, "A"); g.State == store.GrabReplaced {
			t.Errorf("magnet %v: the first part is replaced: %s", magnet, g.Note)
		}
		w.all(t, "1-3")
		w.arrive(t)
		w.all(t, "1-6")
		w.right(t)
	}
}

// Nor is it thrown away for a pack chosen by hand that has not said its files,
// one that was not imported, or one gone from the downloader before it said
// them (message 572, 1).
func TestAPackCompleteBesideOneThatMayGiveNothing(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		make func(t *testing.T, w *namedWorld, b store.Grab)
		// what the library has when the first is complete, and when the second
		// is there too (the last one never comes)
		first, then string
	}{
		{"chosen by hand: it waits for its files", func(t *testing.T, w *namedWorld, b store.Grab) {
			w.exec(t, "UPDATE grabs SET method=? WHERE id=?", MethodManual, b.ID)
		}, "", "1-6"},
		{"not imported", func(t *testing.T, w *namedWorld, b store.Grab) {
			w.exec(t, "UPDATE grabs SET state=?, note='import non riuscito: i nomi dei file non dicono le puntate' WHERE id=?", store.GrabImportFailed, b.ID)
		}, "1-3", "1-3"},
		{"gone from the downloader", func(t *testing.T, w *namedWorld, b store.Grab) {
			w.qbt.Entries = slices.DeleteFunc(w.qbt.Entries, func(x downloadtest.Entry) bool { return x.Hash == b.InfoHash })
		}, "1-3", "1-3"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w := newNamedWorld(t, 6, 6)
			w.season(t, ".Parte.1", "1080p", "A", 1, 3)
			w.round(t, true)
			w.asMagnet(w.season(t, ".Parte.2", "1080p", "B", 4, 6))
			w.search(t)
			c.make(t, w, w.grabOf(t, "B"))
			w.completes(t, "A")
			for range 3 {
				w.check(t)
			}
			if g := w.grabOf(t, "A"); g.State == store.GrabReplaced {
				t.Errorf("the first part is replaced: %s", g.Note)
			}
			w.all(t, c.first)
			w.arrive(t)
			w.all(t, c.then)
			w.right(t)
		})
	}
}

// A pack with nothing to give is discarded only when it lacks what it was to
// give: else, when the others lose an episode, it is the one that has it.
func TestAUselessPackIsDiscardedOnlyIfItLacksEpisodes(t *testing.T) {
	t.Parallel()
	for _, last := range []int{4, 3} {
		w := newNamedWorld(t, 4, 4)
		w.season(t, "", "720p", "P", 1, last)
		w.round(t, true)
		// Meanwhile every episode came another way, chosen by hand.
		for e := 1; e <= 4; e++ {
			w.inLibraryByHand(t, e)
		}
		w.completes(t, "P")
		w.check(t)
		if g := w.grabOf(t, "P"); g.State != store.GrabReplaced || g.Note != largerUselessNote {
			t.Fatalf("last %d: the pack is %s, %q", last, g.State, g.Note)
		}
		out, err := w.st.Discarded(ctx, w.req.ID)
		if err != nil {
			t.Fatal(err)
		}
		if (len(out) > 0) != (last < 4) {
			t.Errorf("last %d: discarded %v", last, out)
		}
	}
}
