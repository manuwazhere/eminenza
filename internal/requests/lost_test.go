package requests

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/download/downloadtest"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
)

// replacedGrab leaves in the request the grab of rl replaced, its release
// not discarded, as a torrent in conflict leaves it.
func replacedGrab(t *testing.T, e *env, id int64, season int, rl indexer.Release) store.Grab {
	t.Helper()
	g, err := e.st.AddGrab(ctx, store.Grab{RequestID: id, Season: season, ReleaseID: rl.ID(), InfoHash: rl.InfoHash, Title: rl.Title, Method: "magnet"})
	if err != nil {
		t.Fatal(err)
	}
	g.State, g.Note = store.GrabReplaced, "sostituita da un'altra"
	if err := e.st.UpdateGrab(ctx, g); err != nil {
		t.Fatal(err)
	}
	return g
}

// A release replaced and not discarded, chosen again by a search: its grab
// is alive again, and if the downloader refuses the torrent it is replaced
// as before (review 507, 3).
func TestReplacedReleaseSentAgainHasALiveGrab(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	rl := rel("Il.nome.della.rosa.1986.ITA.1080p.BluRay.x264-GRP", 8*gib, 10)
	e.finds(rl)
	req := e.movieRequest(t)
	old := replacedGrab(t, e, req.ID, 0, rl)

	e.qbt.addErr = errors.New("down")
	if _, err := e.svc.Process(ctx, req.ID, false); err == nil {
		t.Fatal("a send refused gave no error")
	}
	if gs := grabsOf(t, e, req.ID); len(gs) != 1 || gs[0].ID != old.ID || gs[0].State != store.GrabReplaced || gs[0].Note != old.Note {
		t.Fatalf("grabs after a send refused = %+v, want the one of before", gs)
	}

	e.qbt.addErr = nil
	if _, err := e.svc.Process(ctx, req.ID, false); err != nil {
		t.Fatal(err)
	}
	gs := grabsOf(t, e, req.ID)
	if len(gs) != 1 || gs[0].ID != old.ID || gs[0].State != store.GrabDownloading {
		t.Errorf("grabs = %+v, want one, downloading", gs)
	}
	if it := e.item(t, req.ID, 0, 0); it.State != store.StateSent {
		t.Errorf("item = %+v", it)
	}
}

// The same with a pack of two seasons: one replaced, one with no grab.
func TestReplacedPackSentAgainHasLiveGrabs(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	req := e.showRequest(t, 1, 2)
	rl := rel("Fake.Show.S01-S02.ITA.1080p.WEB-DL.x265-GRP", 10*gib, 10)
	old := replacedGrab(t, e, req.ID, 1, rl)
	want := store.Grab{RequestID: req.ID, ReleaseID: rl.ID(), InfoHash: rl.InfoHash, Title: rl.Title, Method: "torrent"}
	gs, err := e.svc.reservePack(ctx, want, []int{1, 2})
	if err != nil || len(gs) != 2 || gs[0].ID != old.ID {
		t.Fatalf("reserved = %+v, %v", gs, err)
	}
	for _, g := range grabsOf(t, e, req.ID) {
		if g.State != store.GrabReserved {
			t.Errorf("season %d = %s, want reserved", g.Season, g.State)
		}
	}
	if gs, err := e.svc.reservePack(ctx, want, []int{1, 2}); !errors.Is(err, store.ErrDuplicate) {
		t.Errorf("reserved twice = %+v, %v", gs, err)
	}
}

const (
	twoEps    = "Fake.Show.S01E01E02.ITA.1080p.WEB-DL.x264-ONE"
	twoEpsAlt = "Fake.Show.S01E01E02.ITA.1080p.WEB-DL.x264-TWO"
)

// twoEpisodes is a monitor with a show whose first two episodes were sent
// with one release, blocked; the names are its alternatives.
func twoEpisodes(t *testing.T, alternatives ...string) *monitorEnv {
	t.Helper()
	e := newMonitorEnv(t)
	if err := e.st.DeleteRequest(ctx, e.req.ID); err != nil {
		t.Fatal(err)
	}
	var err error
	e.req, _, err = e.st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 7, Title: "Fake Show", Year: 2025}, []store.Item{{Season: 1}})
	if err != nil {
		t.Fatal(err)
	}
	var rows []store.FoundRelease
	for _, name := range append([]string{twoEps}, alternatives...) {
		r := rel(name, 4*gib, 10)
		rows = append(rows, store.FoundRelease{ReleaseID: r.ID(), Status: store.FoundAccepted, Title: name, Indexer: r.Indexer, GUID: r.GUID, InfoHash: r.InfoHash, DownloadURL: r.DownloadURL, Size: r.Size})
	}
	if err := e.st.ReplaceFound(ctx, e.req.ID, 1, 1, rows); err != nil {
		t.Fatal(err)
	}
	b := rel(twoEps, 4*gib, 10)
	e.grab, err = e.st.AddGrab(ctx, store.Grab{RequestID: e.req.ID, Season: 1, Episode: 1, ReleaseID: b.ID(), InfoHash: b.InfoHash, Title: b.Title, Method: "magnet"})
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{0, 1, 2} {
		if err := e.st.SetItem(ctx, e.req.ID, 1, n, store.StateSent, ""); err != nil {
			t.Fatal(err)
		}
	}
	e.qbt.Entries = []downloadtest.Entry{downloadtest.Ours(download.Torrent{Hash: b.InfoHash, Name: b.Title, State: download.StateStalled, Progress: 0.3, Availability: 0.4, ContentPath: "/downloads/" + b.Title})}
	e.svc.Torrents = conflictTorrents{e.svc.Torrents, b.InfoHash}
	return e
}

// states are the states of the season and of its episodes.
func (e *monitorEnv) states(t *testing.T) string {
	t.Helper()
	items, err := e.st.Items(ctx, e.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, it := range items {
		out = append(out, string(it.State))
	}
	return strings.Join(out, " ")
}

// A release of two episodes that goes leaves both to search, whatever the
// way: in conflict with no alternative, with an alternative refused, with
// one of them taken by hand meanwhile (review 507, 4).
func TestEveryEpisodeOfALostReleaseIsSearchedAgain(t *testing.T) {
	t.Parallel()
	hand := func(e *monitorEnv, episode int) {
		r := rel("Fake.Show.S01E0"+string(rune('0'+episode))+".ITA.1080p.WEB-DL.x264-HAND", gib, 1)
		if _, err := e.st.AddGrab(ctx, store.Grab{RequestID: e.req.ID, Season: 1, Episode: episode, ReleaseID: r.ID(), InfoHash: r.InfoHash, Title: r.Title, Method: MethodAdopted}); err != nil {
			t.Error(err)
		}
	}
	for _, c := range []struct {
		name string
		alts []string
		prep func(e *monitorEnv)
		want string
	}{
		{"conflict, no alternative", nil, func(*monitorEnv) {}, "partial chosen chosen"},
		{"conflict, the second held by another grab", nil, func(e *monitorEnv) { hand(e, 2) }, "partial chosen sent"},
		{"alternative refused", []string{twoEpsAlt}, func(e *monitorEnv) { e.qbt.AddErr = download.ErrRejected }, "partial chosen chosen"},
		{"first episode taken by hand", []string{twoEpsAlt}, func(e *monitorEnv) { hand(e, 1) }, "partial sent chosen"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := twoEpisodes(t, c.alts...)
			c.prep(e)
			var told []int
			e.svc.SendFailed = func(_ context.Context, _ int64, _ int, eps []int, _ string) { told = eps }
			e.check(t)
			if got := e.states(t); got != c.want {
				t.Errorf("states = %s, want %s", got, c.want)
			}
			if len(c.alts) == 0 && !slices.Equal(told, []int{1, 2}) {
				t.Errorf("SendFailed for %v, want both episodes", told)
			}
		})
	}
}

// An item sent that nothing covers is searched again at the second round,
// with a warning; never at the first, nor one written between the two, nor
// one covered by a release of more episodes, imported, or of a request
// completed or with its lock taken.
func TestItemSentWithoutADownloadIsSearchedAgain(t *testing.T) {
	t.Parallel()
	setup := func(t *testing.T) (*monitorEnv, *bytes.Buffer) {
		e := twoEpisodes(t)
		e.svc.Torrents = e.svc.Torrents.(conflictTorrents).Torrents
		var log bytes.Buffer
		e.svc.Log = slog.New(slog.NewTextHandler(&log, nil))
		return e, &log
	}
	lose := func(t *testing.T, e *monitorEnv) {
		e.qbt.Entries = nil
		if err := e.st.DeleteGrab(ctx, e.grab.ID); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("covered", func(t *testing.T) {
		e, log := setup(t)
		for range 3 {
			e.check(t)
		}
		if got := e.states(t); got != "sent sent sent" || strings.Contains(log.String(), "without a download") {
			t.Errorf("states = %s\n%s", got, log)
		}
	})
	t.Run("lost", func(t *testing.T) {
		e, log := setup(t)
		lose(t, e)
		e.check(t)
		if got := e.states(t); got != "sent sent sent" {
			t.Fatalf("states after a round = %s", got)
		}
		e.check(t)
		if got := e.states(t); got != "requested requested requested" {
			t.Errorf("states = %s", got)
		}
		if n := strings.Count(log.String(), "level=WARN msg=\"item sent without a download"); n != 3 {
			t.Errorf("%d warnings, want 3:\n%s", n, log)
		}
	})
	t.Run("one episode lost", func(t *testing.T) {
		e, _ := setup(t)
		lose(t, e)
		r := rel("Fake.Show.S01E01.ITA.1080p.WEB-DL.x264-GRP", gib, 1)
		if _, err := e.st.AddGrab(ctx, store.Grab{RequestID: e.req.ID, Season: 1, Episode: 1, ReleaseID: r.ID(), InfoHash: r.InfoHash, Title: r.Title, Method: "torrent"}); err != nil {
			t.Fatal(err)
		}
		e.check(t)
		e.check(t)
		if got := e.states(t); got != "partial sent requested" {
			t.Errorf("states = %s", got)
		}
	})
	t.Run("busy", func(t *testing.T) {
		e, _ := setup(t)
		lose(t, e)
		e.check(t)
		unlock, _ := e.st.RequestLocks().TryLock(e.req.ID)
		e.check(t)
		unlock()
		if got := e.states(t); got != "sent sent sent" {
			t.Errorf("states = %s", got)
		}
		e.check(t)
		if got := e.states(t); got != "requested requested requested" {
			t.Errorf("states once free = %s", got)
		}
	})
	t.Run("completed", func(t *testing.T) {
		e, _ := setup(t)
		lose(t, e)
		if err := e.st.SetCompleted(ctx, e.req.ID, e.now); err != nil {
			t.Fatal(err)
		}
		e.check(t)
		e.check(t)
		if got := e.states(t); got != "sent sent sent" {
			t.Errorf("states = %s", got)
		}
	})
	t.Run("imported", func(t *testing.T) {
		e, _ := setup(t)
		for n := 1; n <= 2; n++ {
			if err := e.st.AddImport(ctx, store.Import{RequestID: e.req.ID, GrabID: e.grab.ID, Season: 1, Episode: n, Dest: "/x/Fake Show - S01E0" + string(rune('0'+n)) + ".mkv"}); err != nil {
				t.Fatal(err)
			}
		}
		g := e.grab
		g.State = store.GrabReplaced
		if err := e.st.UpdateGrab(ctx, g); err != nil {
			t.Fatal(err)
		}
		e.check(t)
		e.check(t)
		if got := e.states(t); got != "sent sent sent" {
			t.Errorf("states = %s", got)
		}
	})
}

// The next release to try is never the torrent of one sent or discarded,
// under another ID (review 507, 7).
func TestNextAcceptedByHash(t *testing.T) {
	found := []store.FoundRelease{
		{ReleaseID: "a", Status: store.FoundAccepted},
		{ReleaseID: "guid:b", InfoHash: "BB", Status: store.FoundAccepted},
		{ReleaseID: "guid:c", InfoHash: "cc", Status: store.FoundAccepted},
		{ReleaseID: "guid:d", InfoHash: "dd", Status: store.FoundAccepted},
	}
	if got := NextAccepted(found, "a", map[string]bool{"bb": true}, map[string]bool{"cc": true}); got != "guid:d" {
		t.Errorf("next = %q, want guid:d", got)
	}
}

// With a pack within the limit that cannot be fetched and one over it, the
// episodes come first, for «Cerca ora» and for the scheduler; the pack over
// the limit goes only when there are none.
func TestPackOverLimitAfterTheEpisodes(t *testing.T) {
	t.Parallel()
	small, big := pack("ITA.1080p.WEB-DL.x264-OK", gibs(12)), pack("ITA.1080p.WEB-DL.x264-BIG", gibs(30))
	setup := func(t *testing.T, eps map[int][]indexer.Release) (*env, store.Request) {
		e := newEnv(t)
		e.tmdb.seasons[1] = season(1, 3, "2025-01-01")
		e.ix.search = showIndexer([]indexer.Release{small, big}, eps)
		e.ix.failTitle = map[string]bool{small.Title: true}
		return e, e.showRequest(t, 1)
	}
	eps := map[int][]indexer.Release{}
	for n := 1; n <= 3; n++ {
		eps[n] = []indexer.Release{ep(n, "ITA.1080p.WEB-DL.x264-GRP", gibs(3))}
	}
	e, req := setup(t, eps)
	res, err := e.svc.Process(ctx, req.ID, false)
	if err != nil || len(res.Outcomes[0].Picks) != 3 {
		t.Errorf("with the episodes: %+v, %v", res.Outcomes, err)
	}
	e, req = setup(t, nil)
	res, err = e.svc.Process(ctx, req.ID, false)
	if o := res.Outcomes[0]; err != nil || len(o.Picks) != 1 || o.Picks[0].Release.Title != big.Title || !strings.Contains(o.Note, "sopra il limite") {
		t.Errorf("without episodes: %+v, %v", res.Outcomes, err)
	}
	e, req = setup(t, eps)
	if res, _ := e.svc.ProcessItem(ctx, req.ID, 1, 0, false); res.Pick != nil && res.Pick.Release.Title == big.Title || len(e.qbt.added) != 0 {
		t.Errorf("scheduler: %+v, %d sent", res, len(e.qbt.added))
	}
}
