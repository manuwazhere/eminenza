package requests

import (
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/download/downloadtest"
	"github.com/manuwazhere/eminenza/internal/store"
)

// What was found while the corrections of message 574 were made.

// A pack complete waits for the one chosen by hand that has not said its files
// only until that one is blocked (point 1): a dead magnet would keep it out of
// the library for ever. If the magnet wakes up later, nothing of the library is
// overwritten or goes in silence.
func TestAPackCompleteDoesNotWaitForABlockedChoice(t *testing.T) {
	t.Parallel()
	for _, ext := range []string{".mkv", ".avi"} {
		t.Run(ext, func(t *testing.T) {
			t.Parallel()
			w := newNamedWorld(t, 6, 6)
			w.season(t, ".Parte.1", "1080p", "A", 1, 3)
			w.round(t, true)
			second := w.season(t, ".Parte.2", "1080p", "B", 3, 6)
			w.asMagnet(second)
			for i := range w.files[second.InfoHash] {
				f := &w.files[second.InfoHash][i]
				f.name = strings.TrimSuffix(f.name, ".mkv") + ext
			}
			w.search(t)
			b := w.grabOf(t, "B")
			w.exec(t, "UPDATE grabs SET method=? WHERE id=?", MethodManual, b.ID)
			w.completes(t, "A")
			w.check(t)
			w.all(t, "")
			w.now = w.now.Add(w.svc.stallAfter() * 2)
			for i := range w.qbt.Entries {
				if w.qbt.Entries[i].Hash == b.InfoHash {
					w.qbt.Entries[i].State = download.StateMeta
				}
			}
			w.check(t)
			w.check(t)
			if g := w.grabOf(t, "B"); g.State != store.GrabStalled {
				t.Fatalf("setup: the choice is %s %q", g.State, g.Note)
			}
			w.all(t, "1-3")
			before := w.owners(t)
			for i := range w.qbt.Entries {
				if w.qbt.Entries[i].Hash == b.InfoHash {
					w.qbt.Entries[i].State = download.StateActive
				}
			}
			w.arrive(t)
			for range 3 {
				w.check(t)
			}
			if g := w.grabOf(t, "B"); g.State != store.GrabImportFailed || !strings.Contains(g.Note, "non viene sovrascritto") {
				t.Errorf("the choice woke up: %s %q", g.State, g.Note)
			}
			// The import stops at the file in the way: those before it, in the
			// order of the torrent, are in the library, and are no harm.
			if got := w.owners(t); !strings.HasPrefix(got, before) || strings.Count(got, "03:") != 1 {
				t.Errorf("library = %s, want %s and what comes before the third in the torrent", got, before)
			}
			w.right(t)
		})
	}
}

// What an automatic download gives of a season on the air is what came out
// (message 572, 2); a choice by hand is imported as it is, and a season over
// whose dates TMDB does not have all loses nothing.
func TestAnImportLeavesOutWhatIsStillToCome(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		aired int
		dates string // what is done to the dates of the episodes
		hand  bool
		want  string
	}{
		{"on the air", 3, "", false, "1-3"},
		{"chosen by hand", 3, "", true, "1-4"},
		{"over, with a date missing in the middle", 4, "UPDATE episodes SET air_date=0 WHERE episode=2", false, "1-4"},
		{"over, with the last date missing", 4, "UPDATE episodes SET air_date=0 WHERE episode=4", false, "1-4"},
		{"on the air, no date after the next one", 2, "UPDATE episodes SET air_date=0 WHERE episode=4", false, "1-2"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w := newNamedWorld(t, 4, c.aired)
			r := w.season(t, "", "1080p", "P", 1, 4)
			if c.dates != "" {
				w.exec(t, c.dates)
			}
			g, err := w.st.AddGrab(ctx, store.Grab{RequestID: w.req.ID, Season: 1, ReleaseID: r.InfoHash, InfoHash: r.InfoHash, Title: r.Title,
				Indexer: "fake", Size: r.Size, Quality: "WEBDL-1080p", Method: "torrent", State: store.GrabDownloading, SentAt: w.now, ProgressAt: w.now})
			if err != nil {
				t.Fatal(err)
			}
			if c.hand {
				w.exec(t, "UPDATE grabs SET method=? WHERE id=?", MethodManual, g.ID)
			}
			// It holds the episode to come, whose item is sent under it.
			if err := w.st.SetItem(ctx, w.req.ID, 1, 0, store.StatePartial, ""); err != nil {
				t.Fatal(err)
			}
			if err := w.st.SetItem(ctx, w.req.ID, 1, 4, store.StateSent, ""); err != nil {
				t.Fatal(err)
			}
			w.qbt.Entries = append(w.qbt.Entries, downloadtest.Ours(download.Torrent{Hash: r.InfoHash, Name: r.Title, State: download.StateActive, SavePath: w.downloads()}))
			w.completes(t, "P")
			w.check(t)
			w.all(t, c.want)
			if st := w.states(t); c.want != "1-4" && (st[4] == store.StateSent || st[0] == store.StateSent) {
				t.Errorf("items = %v: the fourth is not searched when it airs", st)
			}
		})
	}
}
