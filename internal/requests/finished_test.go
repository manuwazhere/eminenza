package requests

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/store/storetest"
)

func TestSearchConcludedAndAllImported(t *testing.T) {
	t.Parallel()
	movie := store.Request{Kind: "movie"}
	show := store.Request{Kind: "tv"}
	done := store.Request{Kind: "tv", CompletedAt: today}
	item := func(state store.State) []store.Item { return []store.Item{{State: state}} }
	for name, c := range map[string]struct {
		req   store.Request
		items []store.Item
		want  bool
	}{
		"movie requested": {movie, item(store.StateRequested), false},
		"movie not found": {movie, item(store.StateNotFound), false},
		"movie chosen":    {movie, item(store.StateChosen), false},
		"movie sent":      {movie, item(store.StateSent), true},
		"show open":       {show, nil, false},
		"show completed":  {done, nil, true},
	} {
		if got := SearchConcluded(c.req, c.items); got != c.want {
			t.Errorf("%s: SearchConcluded = %v, want %v", name, got, c.want)
		}
	}
	g := func(s store.GrabState) store.Grab { return store.Grab{State: s} }
	for name, c := range map[string]struct {
		grabs []store.Grab
		want  bool
	}{
		"none":                     {nil, false},
		"imported":                 {[]store.Grab{g(store.GrabImported)}, true},
		"imported and replaced":    {[]store.Grab{g(store.GrabReplaced), g(store.GrabImported)}, true},
		"only replaced":            {[]store.Grab{g(store.GrabReplaced)}, false},
		"one still downloading":    {[]store.Grab{g(store.GrabImported), g(store.GrabDownloading)}, false},
		"downloaded, not imported": {[]store.Grab{g(store.GrabCompleted)}, false},
		"import failed":            {[]store.Grab{g(store.GrabImportFailed)}, false},
		"gone":                     {[]store.Grab{g(store.GrabImported), g(store.GrabMissing)}, false},
	} {
		if got := AllImported(c.grabs); got != c.want {
			t.Errorf("%s: AllImported = %v, want %v", name, got, c.want)
		}
	}
}

var zeroTime time.Time

func finishedStore(t *testing.T) *store.Store {
	t.Helper()
	st := storetest.Open(t)
	t.Cleanup(func() { st.Close() })
	return st
}

func kinds(t *testing.T, st *store.Store, id int64) string {
	t.Helper()
	evs, err := st.Events(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range evs {
		out = append(out, e.Kind)
	}
	return strings.Join(out, ",")
}

// A movie with a release sent and every download imported is "completata":
// the event is written once, and not before.
func TestMarkFinishedMovie(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := finishedStore(t)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	r, _, _ := st.AddRequest(ctx, store.Request{Kind: "movie", TMDBID: 192, Title: "Il nome della rosa"}, []store.Item{{}})
	mark := func() bool {
		t.Helper()
		ok, err := MarkFinished(ctx, st, log, r.ID)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	grab := func(release string, state store.GrabState) store.Grab {
		g, err := st.AddGrab(ctx, store.Grab{RequestID: r.ID, ReleaseID: release, InfoHash: strings.Repeat(release[:1], 40), Title: release, Method: "magnet"})
		if err != nil {
			t.Fatal(err)
		}
		g.State = state
		st.UpdateGrab(ctx, g)
		return g
	}

	// Not sent yet, or sent and not imported: not finished.
	if mark() {
		t.Fatal("finished with nothing sent")
	}
	st.SetItem(ctx, r.ID, 0, 0, store.StateSent, "")
	g := grab("a-release", store.GrabDownloading)
	if mark() {
		t.Fatal("finished while downloading")
	}
	// A blocked torrent replaced by an alternative that is imported: finished.
	g.State = store.GrabReplaced
	st.UpdateGrab(ctx, g)
	grab("b-release", store.GrabImported)
	if !mark() {
		t.Fatal("not finished with the alternative imported")
	}
	if mark() {
		t.Error("said twice")
	}
	if got := kinds(t, st, r.ID); got != EventFinished {
		t.Errorf("events = %s", got)
	}
	evs, _ := st.Events(ctx, r.ID)
	if evs[0].Message != "richiesta completata: ricerca conclusa e tutti i download importati" {
		t.Errorf("message = %q", evs[0].Message)
	}
}

// A show says it when its search is over and everything is imported; if it
// is reopened and finishes again it says it again.
func TestMarkFinishedShowReopened(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := finishedStore(t)
	r, _, _ := st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 7, Title: "Serie"}, []store.Item{{Season: 1}})
	g, _ := st.AddGrab(ctx, store.Grab{RequestID: r.ID, Season: 1, ReleaseID: "pack", InfoHash: strings.Repeat("c", 40), Title: "Serie.S01", Method: "magnet"})
	g.State = store.GrabImported
	st.UpdateGrab(ctx, g)
	mark := func() bool {
		ok, err := MarkFinished(ctx, st, nil, r.ID)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if mark() {
		t.Fatal("finished with the search still open")
	}
	st.SetCompleted(ctx, r.ID, today)
	if !mark() || mark() {
		t.Fatal("want exactly one event once the search is over")
	}
	// Reopened, a new season downloaded and imported: finished again.
	st.SetCompleted(ctx, r.ID, zeroTime) // reopened by a new season
	st.AddEvent(ctx, store.Event{RequestID: r.ID, Kind: EventReopened, Message: "ricerca riaperta"})
	if mark() {
		t.Fatal("said while the search is open again")
	}
	g2, _ := st.AddGrab(ctx, store.Grab{RequestID: r.ID, Season: 2, ReleaseID: "pack2", InfoHash: strings.Repeat("d", 40), Title: "Serie.S02", Method: "magnet"})
	st.SetCompleted(ctx, r.ID, today) // the new season is sent: the search is over again
	if mark() {
		t.Fatal("finished with a download running")
	}
	g2.State = store.GrabImported
	st.UpdateGrab(ctx, g2)
	if !mark() {
		t.Fatal("not said after finishing again")
	}
	if got := kinds(t, st, r.ID); got != "finished,request_reopened,finished" {
		t.Errorf("events = %s", got)
	}
}

// The monitor says it when the last import happens, and a dry run says nothing.
func TestCheckSaysFinishedOnlyForRealRounds(t *testing.T) {
	t.Parallel()
	e := newMonitorEnv(t)
	withLibrary(t, e, map[string]int{"Rosa/rosa.1986.mkv": 100})
	if _, err := e.svc.Check(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if got := e.events(t); strings.Contains(got, EventFinished) {
		t.Fatalf("a dry run wrote events: %s", got)
	}
	e.check(t)
	if got := e.events(t); !strings.HasSuffix(got, ",imported,"+EventFinished) {
		t.Errorf("events = %s", got)
	}
}

// NothingToSearch is what tells «Cerca ora» of the interface that a request
// has everything sent (message 518).
func TestNothingToSearch(t *testing.T) {
	t.Parallel()
	movie, show := store.Request{Kind: "movie"}, store.Request{Kind: "tv"}
	for _, c := range []struct {
		name  string
		req   store.Request
		items []store.Item
		want  bool
	}{
		{"movie sent", movie, []store.Item{{State: store.StateSent}}, true},
		{"movie chosen", movie, []store.Item{{State: store.StateChosen}}, false},
		{"all seasons sent", show, []store.Item{{Season: 1, State: store.StateSent}, {Season: 1, Episode: 2, State: store.StateNotFound}, {Season: 2, State: store.StateSent}}, true},
		{"a season left", show, []store.Item{{Season: 1, State: store.StateSent}, {Season: 2, State: store.StateNotFound}}, false},
		{"a season in part", show, []store.Item{{Season: 1, State: store.StatePartial}}, false},
		{"only followed", show, nil, false},
		{"only a special", show, []store.Item{{Season: 0, Episode: 3, State: store.StateSent}}, false},
	} {
		if got := NothingToSearch(c.req, c.items); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
