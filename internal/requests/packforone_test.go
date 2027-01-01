package requests

import (
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

// A pack chosen by hand for one episode is a download of that episode only. The
// search of its season finds the same pack, which is not sent again: the season
// was marked as sent all the same, and nobody looked for the other episodes any
// more (found by the seasons at random of message 548, 3).
func TestAPackChosenForAnEpisodeIsNotTheOneOfItsSeason(t *testing.T) {
	t.Parallel()
	w := newNamedWorld(t, 4, 4)
	w.thereAs(t, 1, 1, "1080p", "A", "torrent")
	pack := w.season(t, "", "1080p", "P", 1, 4)
	if err := w.st.ReplaceFound(ctx, w.req.ID, 1, 3, []store.FoundRelease{{ReleaseID: pack.ID(), Status: store.FoundAccepted, Title: pack.Title, Indexer: pack.Indexer,
		GUID: pack.GUID, InfoHash: pack.InfoHash, DownloadURL: pack.DownloadURL, Size: pack.Size, Score: 100}}); err != nil {
		t.Fatal(err)
	}
	plan, err := w.svc.PlanChoose(ctx, ChooseRequest{RequestID: w.req.ID, Season: 1, Episode: 3, ReleaseID: pack.ID()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Adopt(ctx, plan); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		w.search(t)
		w.arrive(t)
	}
	st := w.states(t)
	if st[0] == store.StateSent || st[2] == store.StateSent || st[4] == store.StateSent || st[3] != store.StateSent {
		t.Errorf("items = %v, want the season and the episodes 2 and 4 still to be searched", st)
	}
	if got := w.groups(t); got != "P" {
		t.Errorf("sent %q, want the pack once", got)
	}
	// They are found alone.
	w.season(t, "E02", "1080p", "S", 2, 2)
	w.season(t, "E04", "1080p", "T", 4, 4)
	w.search(t)
	w.arrive(t)
	if got := w.holds(t); got != "1A 2S 3P 4T" {
		t.Errorf("library = %q", got)
	}
}
