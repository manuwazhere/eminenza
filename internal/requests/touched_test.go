package requests

import (
	"context"
	"log/slog"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
)

// tellLog closes told at the first line of the log that says msg.
type tellLog struct {
	msg  string
	once *sync.Once
	told chan struct{}
}

func (h tellLog) Enabled(context.Context, slog.Level) bool { return true }
func (h tellLog) WithAttrs([]slog.Attr) slog.Handler       { return h }
func (h tellLog) WithGroup(string) slog.Handler            { return h }
func (h tellLog) Handle(_ context.Context, r slog.Record) error {
	if r.Message == h.msg {
		h.once.Do(func() { close(h.told) })
	}
	return nil
}

// The search of a blocked download has a loop of its own in the server, so it
// can import while a round of the monitor looks at the other requests: the
// grabs it says it changed (touch) are under a lock. It is the race detector
// that sees it: the round begins at the last line of the log before touch,
// and from there to the write nothing makes one wait for the other.
func TestABlockedDownloadImportedDuringARoundOfTheMonitor(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 3, 2)
	w.thereAs(t, 1, 1, "1080p", "A", "torrent")
	r := w.offer(t, 1, 2, "1080p", "B")
	w.search(t)
	big := w.stalls(t, r.Title)
	if big.State != store.GrabStalled {
		t.Fatalf("setup: %s", big.State)
	}
	w.offer(t, 1, 2, "1080p", "C") // the alternative the search finds

	film, _, err := w.st.AddRequest(ctx, store.Request{Kind: "movie", TMDBID: 9, Title: "Film Finto", Year: 2025}, []store.Item{{}})
	if err != nil {
		t.Fatal(err)
	}
	title := "Film.Finto.2025.1080p.WEB-DL.x264.ITA-F"
	other, err := w.st.AddGrab(ctx, store.Grab{RequestID: film.ID, ReleaseID: title, InfoHash: hashOf(title), Title: title, Method: "torrent"})
	if err != nil {
		t.Fatal(err)
	}
	w.partial(title)

	// The blocked one completes while its search goes on.
	site := w.ix.search
	var during sync.Once
	w.ix.search = func(q indexer.Query) []indexer.Release {
		during.Do(func() {
			files := map[string]string{}
			for _, s := range w.layout[big.Title] {
				files[big.Title+"/Serie.Finta.S01"+s+".mkv"] = big.Title + " " + s
			}
			for i := range w.qbt.Entries {
				if w.qbt.Entries[i].Hash == big.InfoHash {
					w.qbt.Entries[i].SavePath, w.qbt.Entries[i].ContentPath = w.downloads(), filepath.Join(w.downloads(), big.Title)
				}
			}
			w.complete(t, big.InfoHash, files)
		})
		return site(q)
	}
	said := tellLog{msg: "file imported", once: new(sync.Once), told: make(chan struct{})}
	quiet := w.svc.Log
	w.svc.Log = slog.New(said)
	var rep CheckReport
	var rerr error
	round := make(chan struct{})
	go func() {
		defer close(round)
		select {
		case <-said.told:
			rep, rerr = w.svc.Check(ctx, false)
		case <-time.After(30 * time.Second):
		}
	}()
	res, err := w.svc.RefreshBlocked(ctx, w.req.ID, big.ID)
	<-round
	w.svc.Log = quiet
	if err != nil || rerr != nil {
		t.Fatalf("search: %v; round: %v", err, rerr)
	}
	if !slices.ContainsFunc(rep.Checks, func(k Check) bool { return k.Grab.ID == other.ID }) {
		t.Fatalf("the round did not look at the other request (or %q was never logged): %+v; the search: %+v", said.msg, rep, res)
	}
	if got := w.grabNow(t, big.ID); got.State != store.GrabImported {
		t.Errorf("blocked one = %s %q, want imported", got.State, got.Note)
	}
	if got := w.holds(t); got != "1B 2B" {
		t.Errorf("library %q", got)
	}
	if got := w.sent(t); got != "E01-E02-B" {
		t.Errorf("sent %q", got)
	}
}
