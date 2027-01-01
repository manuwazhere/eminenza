package requests

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
)

var goodPack = pack("ITA.1080p.WEB-DL.x264-GRP", gibs(9))

// onlyForEpisodes answers the searches of an episode with rels and those of
// the season with nothing.
func onlyForEpisodes(rels ...indexer.Release) func(indexer.Query) []indexer.Release {
	return func(q indexer.Query) []indexer.Release {
		if q.Episode == 0 {
			return nil
		}
		return rels
	}
}

func (e *env) add(t *testing.T, g store.Grab, r indexer.Release) store.Grab {
	t.Helper()
	g.ReleaseID, g.InfoHash, g.Title, g.Size = r.ID(), r.InfoHash, r.Title, r.Size
	if g.Method == "" {
		g.Method = "torrent"
	}
	g, err := e.st.AddGrab(ctx, g)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

// The pack of a season over, found by the search of an episode, is a download
// of the season: one torrent, the other episodes sent with it (message 540, 1).
func TestAPackFoundForAnEpisodeIsTheOneOfItsSeason(t *testing.T) {
	t.Parallel()
	t.Run("round", func(t *testing.T) {
		e := newEnv(t)
		r := e.episodeRequest(t)
		e.ix.search = onlyForEpisodes(goodPack)
		res, err := e.svc.ProcessItem(ctx, r.ID, 1, 1, false)
		if err != nil || res.Status != ItemSent || res.Pick.Episode != 0 || res.Pick.For != 1 {
			t.Fatalf("%+v, %v; want the pack sent", res, err)
		}
		for _, n := range []int{1, 2, 3} {
			if _, err := e.svc.ProcessItem(ctx, r.ID, 1, n, false); !errors.Is(err, ErrAlreadySent) {
				t.Errorf("episode %d after the pack: %v, want already sent", n, err)
			}
		}
		if len(e.ix.queries) != 1 {
			t.Errorf("%d searches, want 1", len(e.ix.queries))
		}
		e.onePack(t, r.ID)
	})
	t.Run("by hand, the whole request", func(t *testing.T) {
		e := newEnv(t)
		r := e.episodeRequest(t)
		e.ix.search = onlyForEpisodes(goodPack)
		res, err := e.svc.Process(ctx, r.ID, false)
		if err != nil || len(res.Outcomes) != 1 || res.Outcomes[0].State != store.StateSent || len(res.Outcomes[0].Picks) != 1 {
			t.Fatalf("%+v, %v", res, err)
		}
		e.onePack(t, r.ID)
	})
	t.Run("retry of a send", func(t *testing.T) {
		e := refusedEpisode(t, true)
		f := store.FoundRelease{ReleaseID: goodPack.ID(), Status: store.FoundAccepted, Title: goodPack.Title, Indexer: goodPack.Indexer, GUID: goodPack.GUID,
			InfoHash: goodPack.InfoHash, DownloadURL: goodPack.DownloadURL, Size: goodPack.Size, Score: 100}
		if err := e.st.ReplaceFound(ctx, e.req.ID, 1, 1, []store.FoundRelease{f}); err != nil {
			t.Fatal(err)
		}
		e.sync(t, 1, 1) // the clock at the time of the list, however slow the machine
		e.qbt.addErr = nil
		if res, err := e.svc.ProcessItem(ctx, e.req.ID, 1, 1, false); err != nil || res.Status != ItemSent {
			t.Fatalf("%+v, %v", res, err)
		}
		e.onePack(t, e.req.ID)
	})
}

// onePack checks that the request has the pack of its season only, sent.
func (e *env) onePack(t *testing.T, id int64) {
	t.Helper()
	gs := grabsOf(t, e, id)
	if len(gs) != 1 || gs[0].Episode != 0 || gs[0].Season != 1 || len(e.qbt.added) != 1 {
		t.Errorf("grabs %+v, %d sent; want the pack of season 1 alone", gs, len(e.qbt.added))
	}
	if it := e.item(t, id, 1, 0); it.State != store.StateSent || it.Note != "pacchetto stagione" {
		t.Errorf("season = %+v", it)
	}
}

// What is not known to hold the episode is left for the search, with its
// note and no file asked for (but the pack of a season not over, a magnet
// here), and the next release is sent: the pack of a
// season not over, the same pack held (D42) or imported without it. Never
// «sent» with no download (outcome 537).
func TestAPackThatDoesNotGiveTheEpisodeIsLeft(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, note string
		setup      func(t *testing.T, e *env, id int64)
	}{
		{"season not over", seasonNotOverNote, func(t *testing.T, e *env, id int64) {
			sd := season(1, 3, "2025-05-01")
			sd.Episodes[2].AirDate = today.AddDate(0, 0, 7)
			e.tmdb.seasons[1] = sd
		}},
		{"held", givesNothingNote, func(t *testing.T, e *env, id int64) {
			e.add(t, store.Grab{RequestID: id, Season: 1, State: store.GrabHeld}, goodPack)
		}},
		{"held, found with no hash", givesNothingNote, func(t *testing.T, e *env, id int64) {
			r := goodPack
			r.GUID = "another page"
			g := store.Grab{RequestID: id, Season: 1, State: store.GrabHeld}
			g.ReleaseID, g.InfoHash, g.Title, g.Method = "guid:another", r.InfoHash, r.Title, "torrent"
			if _, err := e.st.AddGrab(ctx, g); err != nil {
				t.Fatal(err)
			}
		}},
		{"imported without it", givesNothingNote, func(t *testing.T, e *env, id int64) {
			e.add(t, store.Grab{RequestID: id, Season: 1, State: store.GrabPartial}, goodPack)
		}},
		{"another episode taken by hand", filesUnknownNote, func(t *testing.T, e *env, id int64) { takenByHand(t, e.st, id, 2) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			r := e.episodeRequest(t)
			c.setup(t, e, r.ID)
			if err := e.st.SetItem(ctx, r.ID, 1, 0, store.StateChosen, ""); err != nil {
				t.Fatal(err)
			}
			grabs := len(grabsOf(t, e, r.ID))
			e.ix.search = func(indexer.Query) []indexer.Release { return []indexer.Release{goodPack} }
			// Asked for, it would be told as not fetched; only an episode to
			// keep, or one still to come, makes its files looked at.
			e.ix.failTitle = map[string]bool{goodPack.Title: c.note != filesUnknownNote && c.note != seasonNotOverNote}
			for range 3 {
				res, err := e.svc.ProcessItem(ctx, r.ID, 1, 1, false)
				if err != nil || res.Status != ItemNotFound || res.Note != c.note {
					t.Fatalf("%+v, %v; want not found, %q", res, err, c.note)
				}
			}
			if it := e.item(t, r.ID, 1, 1); it.State != store.StateNotFound {
				t.Errorf("episode = %+v", it)
			}
			if got := len(grabsOf(t, e, r.ID)); got != grabs || len(e.qbt.added) != 0 {
				t.Errorf("%d grabs (were %d), %d sent", got, grabs, len(e.qbt.added))
			}
			e.ix.search = func(indexer.Query) []indexer.Release { return []indexer.Release{goodPack, goodEpisode(1)} }
			if res, err := e.svc.ProcessItem(ctx, r.ID, 1, 1, false); err != nil || res.Status != ItemSent || res.Pick.Episode != 1 {
				t.Errorf("with the episode alone: %+v, %v", res, err)
			}
		})
	}
}

// «Cerca ora» with a held pack searches the episodes, not the pack: the held
// one found again is no download of the season.
func TestSearchByHandWithAHeldPackSearchesTheEpisodes(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	r := e.episodeRequest(t)
	e.add(t, store.Grab{RequestID: r.ID, Season: 1, State: store.GrabHeld}, goodPack)
	e.ix.search = showIndexer([]indexer.Release{goodPack}, map[int][]indexer.Release{1: {goodPack, goodEpisode(1)}, 2: {goodPack}})
	res, err := e.svc.Process(ctx, r.ID, false)
	if err != nil || len(res.Outcomes) != 1 || res.Outcomes[0].State != store.StatePartial || len(res.Outcomes[0].Picks) != 1 {
		t.Fatalf("%+v, %v; want one episode sent", res, err)
	}
	if len(e.ix.queries) != 3 || e.ix.queries[0].Episode != 1 {
		t.Errorf("searches = %+v, want the three episodes", e.ix.queries)
	}
}

// A pack imported without an episode: that one is searched again, the others
// are sent, and the request completed under the pack is open again. Found
// again, the pack is not taken for it.
func TestTheEpisodesAPackLacksAreSearchedAgain(t *testing.T) {
	t.Parallel()
	e := newPackEnv(t)
	withLibrary(t, e, map[string]int{"P/Serie.Finta.S01E01.mkv": 100, "P/Serie.Finta.S01E02.mkv": 100})
	ctx := context.Background()
	if err := e.st.SetCompleted(ctx, e.req.ID, e.now); err != nil {
		t.Fatal(err)
	}
	e.check(t)
	if g := e.packGrab(t); g.State != store.GrabPartial {
		t.Fatalf("pack = %s %q, want partial", g.State, g.Note)
	}
	items, err := e.st.Items(ctx, e.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	got := map[int]store.State{}
	for _, it := range items {
		got[it.Episode] = it.State
	}
	if got[0] != store.StatePartial || got[1] != store.StateSent || got[2] != store.StateSent || got[3] != store.StateRequested {
		t.Errorf("items = %+v", items)
	}
	if r, _ := e.st.Request(ctx, e.req.ID); !r.CompletedAt.IsZero() {
		t.Error("the request is still completed")
	}
	if !strings.Contains(e.events(t), EventNotGiven) {
		t.Errorf("events = %s", e.events(t))
	}
	if len(e.qbt.deletes) != 0 {
		t.Errorf("deletes = %v: the torrent of the pack stays", e.qbt.deletes)
	}
	e.check(t)
	e.check(t)
	if res, err := e.svc.ProcessItem(ctx, e.req.ID, 1, 3, false); err != nil || res.Status != ItemNotFound || res.Note != givesNothingNote {
		t.Errorf("search of the episode it lacks: %+v, %v", res, err)
	}
}

// A pack recorded as the download of one episode, before message 540, still in
// download: the round records it as the pack it is.
func TestAPackRecordedAsAnEpisodeIsCorrected(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, method string
		other        bool
		want         int
	}{
		{"alone", "torrent", false, 0},
		{"by hand", MethodManual, false, 1},
		{"with another episode taken", "torrent", true, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newPackEnv(t)
			ctx := context.Background()
			if err := e.st.DeleteGrab(ctx, e.grab.ID); err != nil {
				t.Fatal(err)
			}
			g := e.grab
			g.Episode, g.Method = 1, c.method
			g, err := e.st.AddGrab(ctx, g)
			if err != nil {
				t.Fatal(err)
			}
			if c.other {
				takenByHand(t, e.st, e.req.ID, 2)
			}
			if err := e.st.SetItem(ctx, e.req.ID, 1, 0, store.StatePartial, ""); err != nil {
				t.Fatal(err)
			}
			e.check(t)
			got, err := e.st.Grab(ctx, g.ID)
			if err != nil || got.Episode != c.want {
				t.Fatalf("grab = %+v, %v; want episode %d", got, err, c.want)
			}
			if want := map[int]store.State{0: store.StateSent, 1: store.StatePartial}[c.want]; e.seasonItem(t) != want {
				t.Errorf("season = %s, want %s", e.seasonItem(t), want)
			}
		})
	}
}

// A blocked episode is not removed for a pack that cannot be sent: another
// episode is taken, or the season is not over.
func TestAPackIsNoAlternativeWithAnotherEpisodeTaken(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name        string
		taken, over bool
		want        store.GrabState
	}{
		{"another taken", true, true, store.GrabStalled},
		{"season not over", false, false, store.GrabStalled},
		{"free", false, true, store.GrabReplaced},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := twoEpisodes(t, goodPack.Title)
			e.svc.Torrents = e.svc.Torrents.(conflictTorrents).Torrents // blocked, not in conflict
			ctx := context.Background()
			last := e.now.AddDate(0, 0, -1)
			if !c.over {
				last = e.now.AddDate(0, 0, 30)
			}
			eps := []store.Episode{{Season: 1, Episode: 1, AirDate: e.now.AddDate(0, 0, -20)}, {Season: 1, Episode: 2, AirDate: e.now.AddDate(0, 0, -10)}, {Season: 1, Episode: 3, AirDate: last}}
			if err := e.st.ReplaceSeason(ctx, e.req.ID, 1, eps[0].AirDate, eps, e.now); err != nil {
				t.Fatal(err)
			}
			if c.taken {
				takenByHand(t, e.st, e.req.ID, 3)
			}
			e.check(t)
			e.now = e.now.Add(7 * time.Hour)
			e.check(t)
			g, err := e.st.Grab(ctx, e.grab.ID)
			if err != nil || g.State != c.want {
				t.Fatalf("blocked grab = %s %q, %v; want %s", g.State, g.Note, err, c.want)
			}
			if c.want == store.GrabStalled {
				e.untouched(t)
				return
			}
			if !slices.ContainsFunc(e.grabs(t), func(o store.Grab) bool { return o.Title == goodPack.Title && o.Episode == 0 }) {
				t.Errorf("grabs = %+v, want the pack recorded as the season", e.grabs(t))
			}
		})
	}
}
