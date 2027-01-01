package requests

import (
	"context"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
)

const twoInOne = "Fake.Show.S01E01E02.ITA.2160p.WEB-DL.x264-GRP"

// takenByHand records a download of an episode of season 1.
func takenByHand(t *testing.T, st *store.Store, requestID int64, episode int) store.Grab {
	t.Helper()
	r := goodEpisode(episode)
	r.Title += "HAND"
	r.InfoHash = rel(r.Title, gib, 1).InfoHash
	g, err := st.AddGrab(ctx, store.Grab{RequestID: requestID, Season: 1, Episode: episode, ReleaseID: r.ID(), InfoHash: r.InfoHash, Title: r.Title, Method: MethodManual})
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func (e *env) eventCount(t *testing.T, requestID int64) int {
	t.Helper()
	ev, err := e.st.Events(ctx, requestID)
	if err != nil {
		t.Fatal(err)
	}
	return len(ev)
}

// The first episode is searched, and the best release holds the second too,
// which a download chosen by hand has already, and does not say how its files
// are divided: that release is left for this search, its file asked for once,
// with no event and no discard, and the next one is sent. With no
// other the episode is not found, an ordinary attempt, with its note; when
// the other download goes, the release is sent (message 531, 3).
func TestAReleaseWithAnotherEpisodeTakenIsLeftForThisSearch(t *testing.T) {
	two := rel(twoInOne, gibs(4), 10)
	for _, c := range []struct {
		name  string
		found []indexer.Release
		sent  string
	}{
		{"alone", []indexer.Release{two}, ""},
		{"with one of the episode alone", []indexer.Release{two, goodEpisode(1)}, goodEpisode(1).Title},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			r := e.episodeRequest(t)
			other := takenByHand(t, e.st, r.ID, 2)
			e.ix.search = func(indexer.Query) []indexer.Release { return c.found }
			asked := 0
			e.svc.Indexer = &hookIndexer{Indexer: e.svc.Indexer, file: func(_ context.Context, r indexer.Release) error {
				if r.Title == twoInOne {
					asked++
				}
				return nil
			}}
			events := e.eventCount(t, r.ID)
			if c.sent != "" {
				res, err := e.svc.ProcessItem(ctx, r.ID, 1, 1, false)
				if err != nil || res.Status != ItemSent || res.Pick.Release.Title != c.sent {
					t.Fatalf("%+v, %v; want %s sent", res, err, c.sent)
				}
				return
			}
			for range 3 {
				res, err := e.svc.ProcessItem(ctx, r.ID, 1, 1, false)
				if err != nil || res.Status != ItemNotFound || res.Note != filesUnknownNote {
					t.Fatalf("%+v, %v; want not found, %q", res, err, filesUnknownNote)
				}
			}
			if asked != 1 {
				t.Errorf("its file asked for %d times in three searches, want once (message 540, rule 6)", asked)
			}
			if it := e.item(t, r.ID, 1, 1); it.State != store.StateNotFound || it.Note != filesUnknownNote {
				t.Errorf("episode = %+v", it)
			}
			if d, _ := e.st.Discarded(ctx, r.ID); len(d) != 0 || e.eventCount(t, r.ID) != events {
				t.Errorf("discarded %v, %d events (were %d); want none more", d, e.eventCount(t, r.ID), events)
			}
			if err := e.st.DeleteGrab(ctx, other.ID); err != nil {
				t.Fatal(err)
			}
			if res, err := e.svc.ProcessItem(ctx, r.ID, 1, 1, false); err != nil || res.Status != ItemSent || res.Pick.Release.Title != twoInOne {
				t.Errorf("with the other download gone: %+v, %v; want %s sent", res, err, twoInOne)
			}
		})
	}
}

// The other episode taken while the file is fetched: seen by the transaction
// that records the grab, and the next release is tried.
func TestAnotherEpisodeTakenWhileTheFileIsFetched(t *testing.T) {
	e := newEnv(t)
	r := e.episodeRequest(t)
	e.ix.search = func(indexer.Query) []indexer.Release {
		return []indexer.Release{rel(twoInOne, gibs(4), 10), goodEpisode(1)}
	}
	done := false
	e.svc.Indexer = &hookIndexer{Indexer: e.svc.Indexer, file: func(context.Context, indexer.Release) error {
		if !done {
			done = true
			takenByHand(t, e.st, r.ID, 2)
		}
		return nil
	}}
	res, err := e.svc.ProcessItem(ctx, r.ID, 1, 1, false)
	if err != nil || res.Status != ItemSent || res.Pick.Release.Title != goodEpisode(1).Title {
		t.Errorf("%+v, %v; want %s sent", res, err, goodEpisode(1).Title)
	}
}

// The retry of a refused send, from the saved list: the same rule.
func TestResendLeavesAReleaseWithAnotherEpisodeTaken(t *testing.T) {
	e := refusedEpisode(t, true)
	saved, err := e.st.Found(ctx, e.req.ID, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	two := rel(twoInOne, gibs(4), 10)
	first := store.FoundRelease{ReleaseID: two.ID(), Status: store.FoundAccepted, Title: two.Title, Indexer: two.Indexer, GUID: two.GUID, InfoHash: two.InfoHash,
		DownloadURL: two.DownloadURL, Size: two.Size, Score: 100}
	if err := e.st.ReplaceFound(ctx, e.req.ID, 1, 1, append([]store.FoundRelease{first}, saved...)); err != nil {
		t.Fatal(err)
	}
	e.sync(t, 1, 1)
	takenByHand(t, e.st, e.req.ID, 2)
	e.svc.Indexer = &hookIndexer{Indexer: e.svc.Indexer, file: func(_ context.Context, r indexer.Release) error {
		if r.Title == twoInOne {
			t.Error("the file of a release that cannot be sent was asked for")
		}
		return nil
	}}
	e.qbt.addErr = nil
	res, err := e.svc.ProcessItem(ctx, e.req.ID, 1, 1, false)
	if err != nil || res.Status != ItemSent || res.Pick.Release.Title != goodEpisode(1).Title || e.searches() != 0 {
		t.Errorf("%+v, %v, %d searches; want %s sent from the saved list", res, err, e.searches(), goodEpisode(1).Title)
	}
}

// The alternative of a blocked download: one with another episode taken
// never makes the blocked torrent go; the one of the episode alone does.
func TestAnAlternativeWithAnotherEpisodeTakenIsLeft(t *testing.T) {
	alone := goodEpisode(1).Title
	for _, c := range []struct {
		name string
		alts []string
		want store.GrabState
	}{
		{"no other", []string{twoInOne}, store.GrabStalled},
		{"another", []string{twoInOne, alone}, store.GrabReplaced},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := twoEpisodes(t, c.alts...)
			// The blocked one is of the first episode only.
			if err := e.st.DeleteGrab(ctx, e.grab.ID); err != nil {
				t.Fatal(err)
			}
			b := rel("Fake.Show.S01E01.ITA.720p.WEB-DL.x264-OLD", gib, 1)
			g, err := e.st.AddGrab(ctx, store.Grab{RequestID: e.req.ID, Season: 1, Episode: 1, ReleaseID: b.ID(), InfoHash: b.InfoHash, Title: b.Title, Method: "magnet"})
			if err != nil {
				t.Fatal(err)
			}
			e.qbt.Entries[0].Hash, e.qbt.Entries[0].Name = b.InfoHash, b.Title
			takenByHand(t, e.st, e.req.ID, 2)
			e.check(t)
			e.now = e.now.Add(7 * time.Hour)
			e.check(t)
			got, err := e.st.Grab(ctx, g.ID)
			if err != nil || got.State != c.want {
				t.Fatalf("blocked grab = %s %q, %v; want %s", got.State, got.Note, err, c.want)
			}
			if c.want == store.GrabStalled {
				e.untouched(t)
			} else if len(e.qbt.added) != 1 {
				t.Errorf("%d sent, want %s", len(e.qbt.added), alone)
			}
		})
	}
}
