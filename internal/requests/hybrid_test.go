package requests

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/download/downloadtest"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
)

// A hybrid torrent (v1 and v2). qBittorrent lists it
// under the v2 hash cut to 40 digits and exposes both hashes.
const (
	hybV1    = "9d6d2ac0dd454a2adc6be664fb262d96f2105150"
	hybV2    = "39055dfbdc40fbf1eb0e3868321410b97f4c92c7dd80e5443b113eee7aeabf61"
	hybShort = "39055dfbdc40fbf1eb0e3868321410b97f4c92c7"
	hybName  = "Il.Nome.Della.Rosa.1986.1080p.BluRay.x264.ITA-IBRIDO"
)

// hybrid puts the hybrid torrent in the fake qBittorrent as qBittorrent lists it.
func (e *adoptEnv) hybrid(progress float64) *downloadtest.Entry {
	e.qbt.Entries = append(e.qbt.Entries, downloadtest.Ours(download.Torrent{Hash: hybShort, InfoHashV1: hybV1, InfoHashV2: hybV2, Name: hybName, State: download.StateActive, Progress: progress, Size: 4 << 30, SavePath: savePath, ContentPath: savePath + "/" + hybName}))
	return &e.qbt.Entries[len(e.qbt.Entries)-1]
}

func (e *adoptEnv) check(t *testing.T) CheckReport {
	t.Helper()
	rep, err := e.svc.Check(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

func TestAdoptHybridByEveryHash(t *testing.T) {
	t.Parallel()
	magnetV1 := indexer.Payload{Magnet: "magnet:?xt=urn:btih:" + hybV1 + "&dn=" + hybName}
	magnetBoth := indexer.Payload{Magnet: "magnet:?xt=urn:btih:" + hybV1 + "&xt=urn:btmh:1220" + hybV2}
	magnetV2 := indexer.Payload{Magnet: "magnet:?xt=urn:btmh:1220" + hybV2}
	for _, c := range []struct {
		name string
		ar   AdoptRequest
	}{
		{"magnet with the v1 hash", AdoptRequest{Payload: &magnetV1}},
		{"magnet with both", AdoptRequest{Payload: &magnetBoth}},
		{"magnet with the v2 hash only", AdoptRequest{Payload: &magnetV2}},
		{"hash v1", AdoptRequest{Hash: hybV1}},
		{"hash v2", AdoptRequest{Hash: hybV2}},
		{"hash as qBittorrent lists it", AdoptRequest{Hash: hybShort}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newAdoptEnv(t)
			e.hybrid(0.3)
			ar := c.ar
			ar.RequestID = e.movie.ID
			res := e.mustAdopt(t, ar)

			// It is the torrent in qBittorrent: nothing is sent again.
			e.untouched(t)
			g := res.Grab
			for _, id := range []string{hybV1, hybV2, hybShort} {
				if !slices.Contains(g.IDs(), id) && !(c.name == "magnet with the v1 hash" || c.name == "hash v1") {
					t.Errorf("grab ids %v lack %s", g.IDs(), id)
				}
			}
			if c.name != "magnet with the v2 hash only" && g.InfoHash != hybV1 {
				t.Errorf("primary hash = %s, want the v1", g.InfoHash)
			}

			// The monitor finds it, whatever the grab was recorded with.
			rep := e.check(t)
			if len(rep.Checks) != 1 || rep.Checks[0].Torrent == nil || rep.Checks[0].Grab.State != store.GrabDownloading {
				t.Fatalf("checks = %+v, want the torrent found", rep.Checks)
			}
			if strings.Contains(rep.Checks[0].Action, "non è più") || len(rep.Orphans) != 0 {
				t.Errorf("action %q, orphans %v", rep.Checks[0].Action, rep.Orphans)
			}
			// ... and it learned every hash qBittorrent tells.
			gs, _ := e.st.Grabs(context.Background(), e.movie.ID)
			if len(gs) != 1 || !slices.Contains(gs[0].IDs(), hybV1) || !slices.Contains(gs[0].IDs(), hybV2) || !slices.Contains(gs[0].IDs(), hybShort) {
				t.Errorf("stored hashes = %v", gs[0].IDs())
			}
			// It is not an orphan.
			orphans, err := e.svc.Orphans(context.Background(), &fakeSearcher{})
			if err != nil || len(orphans) != 0 {
				t.Errorf("orphans = %+v, %v", orphans, err)
			}
			// Adopting it again, by another of its hashes, is refused.
			for _, h := range []string{hybV1, hybV2, hybShort} {
				other, _, _ := e.st.AddRequest(context.Background(), store.Request{Kind: "movie", TMDBID: 900, Title: "Altro"}, []store.Item{{}})
				if _, err := e.adopt(t, AdoptRequest{RequestID: other.ID, Hash: h}); !errors.Is(err, ErrAdoptShared) {
					t.Errorf("adopt again by %s: err = %v, want ErrAdoptShared", h[:8], err)
				}
				e.st.DeleteRequest(context.Background(), other.ID)
				if _, err := e.adopt(t, AdoptRequest{RequestID: e.movie.ID, Hash: h}); !errors.Is(err, ErrAdoptLinked) {
					t.Errorf("same request again by %s: err = %v, want ErrAdoptLinked", h[:8], err)
				}
			}
		})
	}
}

// A grab recorded with the v1 hash only (as before this fix) is still found.
func TestHybridGrabRecordedWithV1Only(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newAdoptEnv(t)
	e.hybrid(0.3)
	other := e.ours("Altro.Film.2000.1080p.ITA", 0.2)
	g, err := e.st.AddGrab(ctx, store.Grab{RequestID: e.movie.ID, ReleaseID: hybV1, InfoHash: hybV1, Title: hybName, Method: "magnet"})
	if err != nil {
		t.Fatal(err)
	}
	e.st.SetItem(ctx, e.movie.ID, 0, 0, store.StateSent, "")

	rep := e.check(t)
	if len(rep.Checks) != 1 || rep.Checks[0].Torrent == nil || rep.Checks[0].Grab.State != store.GrabDownloading || strings.Contains(rep.Checks[0].Action, "non è più") {
		t.Fatalf("checks = %+v, want the hybrid found, not missing", rep.Checks)
	}
	if got := e.events(t, e.movie); strings.Contains(got, "missing") {
		t.Errorf("events = %s", got)
	}
	// Only the other torrent is an orphan.
	if len(rep.Orphans) != 1 || rep.Orphans[0].Hash != other {
		t.Errorf("orphans = %+v", rep.Orphans)
	}
	orphans, _ := e.svc.Orphans(ctx, &fakeSearcher{})
	if len(orphans) != 1 || orphans[0].Torrent.Hash != other {
		t.Errorf("Orphans = %+v", orphans)
	}
	if gs, _ := e.st.Grabs(ctx, e.movie.ID); !slices.Contains(gs[0].IDs(), hybShort) || gs[0].ID != g.ID {
		t.Errorf("hashes after the first check = %v", gs[0].IDs())
	}
}

// -replace takes the old torrent out of qBittorrent even when the grab knows
// it only by its v1 hash and qBittorrent lists it under another.
func TestReplaceHybridTorrent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newAdoptEnv(t)
	e.hybrid(0.3)
	if _, err := e.st.AddGrab(ctx, store.Grab{RequestID: e.movie.ID, ReleaseID: hybV1, InfoHash: hybV1, Title: hybName, Method: "magnet"}); err != nil {
		t.Fatal(err)
	}
	e.st.SetItem(ctx, e.movie.ID, 0, 0, store.StateSent, "")
	newer := e.ours("Il.Nome.Della.Rosa.1986.720p.BluRay.x264.ITA-NUOVO", 0.1)

	plan, err := e.svc.PlanAdopt(ctx, AdoptRequest{RequestID: e.movie.ID, Hash: newer, Replace: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Replaces) != 1 || !plan.Replaces[0].Remove {
		t.Fatalf("replaces = %+v, want the old torrent removed (it is in qBittorrent)", plan.Replaces)
	}
	if _, err := e.svc.Adopt(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if want := hybShort + " true"; len(e.qbt.deletes) != 1 || e.qbt.deletes[0] != want {
		t.Errorf("deletes = %v, want %s", e.qbt.deletes, want)
	}
	for _, tr := range e.qbt.Entries {
		if tr.Hash == hybShort {
			t.Error("the old torrent is still in qBittorrent")
		}
	}
	if gs, _ := e.st.Grabs(ctx, e.movie.ID); gs[0].State != store.GrabReplaced {
		t.Errorf("old grab = %+v", gs[0])
	}
}

func TestDeleteHybridTorrent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newAdoptEnv(t)
	e.hybrid(0.3)
	if _, err := e.st.AddGrab(ctx, store.Grab{RequestID: e.movie.ID, ReleaseID: hybV1, InfoHash: hybV1, Title: hybName, Method: "magnet"}); err != nil {
		t.Fatal(err)
	}
	d := &Deleter{Store: e.st, Torrents: e.svc.Torrents, SavePath: savePath, Log: e.svc.Log}
	plan, err := d.Plan(ctx, e.movie.ID, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Torrents) != 1 || !plan.Torrents[0].Remove || plan.Torrents[0].Name != hybName || !plan.Torrents[0].DeleteFiles {
		t.Fatalf("plan = %+v", plan.Torrents)
	}
	if _, err := d.Execute(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if want := hybShort + " true"; len(e.qbt.deletes) != 1 || e.qbt.deletes[0] != want {
		t.Errorf("deletes = %v, want %s", e.qbt.deletes, want)
	}
}

// A hybrid release sent by the search is recognised as the torrent already in
// qBittorrent, and recorded with all its hashes.
func TestSearchSendsHybridOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRaceEnv(t)
	m := r.movieRequest(t)
	rl := rel(goodMovie, gibs(8), 9)
	rl.InfoHash = hybV1
	r.ix.payloads = map[string]indexer.Payload{goodMovie: {Magnet: "magnet:?xt=urn:btih:" + hybV1 + "&xt=urn:btmh:1220" + hybV2}}
	r.ix.search = func(indexer.Query) []indexer.Release { return []indexer.Release{rl} }
	r.q.Entries = append(r.q.Entries, downloadtest.Ours(download.Torrent{Hash: hybShort, InfoHashV1: hybV1, InfoHashV2: hybV2, Name: goodMovie, State: download.StateActive, Progress: 0.2}))

	res, err := r.svc.ProcessItem(ctx, m.ID, 0, 0, false)
	if err != nil || res.Status != ItemSent {
		t.Fatalf("result = %+v, %v", res, err)
	}
	if len(r.added()) != 0 {
		t.Errorf("added = %v, the torrent is already in qBittorrent", r.added())
	}
	gs, _ := r.st.Grabs(ctx, m.ID)
	if len(gs) != 1 || gs[0].Method != "existing" || gs[0].InfoHash != hybV1 || !slices.Contains(gs[0].IDs(), hybV2) || !slices.Contains(gs[0].IDs(), hybShort) {
		t.Errorf("grabs = %+v", gs)
	}
	r.svc.Now = func() time.Time { return time.Now() }
	rep, err := r.svc.Check(ctx, false)
	if err != nil || len(rep.Checks) != 1 || rep.Checks[0].Torrent == nil || len(rep.Orphans) != 0 {
		t.Errorf("check = %+v, %v", rep, err)
	}
}

// A grab whose torrent is in none of the lists, under no identifier, is the
// only one called missing.
func TestMissingOnlyWhenNoIdentifierMatches(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newAdoptEnv(t)
	e.hybrid(0.3)
	if _, err := e.st.AddGrab(ctx, store.Grab{RequestID: e.movie.ID, ReleaseID: "x", InfoHash: strings.Repeat("c", 40), Title: "Sparito", Method: "magnet"}); err != nil {
		t.Fatal(err)
	}
	rep := e.check(t)
	if len(rep.Checks) != 1 || rep.Checks[0].Torrent != nil || rep.Checks[0].Grab.State != store.GrabMissing {
		t.Errorf("checks = %+v, want missing", rep.Checks)
	}
}

// Stopped (qBittorrent 5) and paused (4.x) torrents are waiting, not blocked
// and not gone; the stall clock starts again when they run.
func TestPausedTorrentsAreNotBlockedNorMissing(t *testing.T) {
	t.Parallel()
	for _, state := range []string{"stoppedDL", "pausedDL"} {
		t.Run(state, func(t *testing.T) {
			e := newAdoptEnv(t)
			tr := e.hybrid(0.3)
			tell(tr, state)
			tr.Availability = 0.4
			e.mustAdopt(t, AdoptRequest{RequestID: e.movie.ID, Hash: hybV1})
			now := time.Now()
			e.svc.Now = func() time.Time { return now }
			e.check(t)

			now = now.Add(48 * time.Hour)
			rep := e.check(t)
			c := rep.Checks[0]
			if c.Grab.State != store.GrabDownloading || c.Action != "in pausa" || c.Grab.Note != "in pausa" {
				t.Fatalf("paused for two days: %+v, action %q", c.Grab, c.Action)
			}
			if got := e.events(t, e.movie); strings.Contains(got, "stalled") || strings.Contains(got, "missing") {
				t.Errorf("events = %s", got)
			}

			// It runs again but gets no data: the clock restarts now, not two days ago.
			tell(&e.qbt.Entries[0], "stalledDL")
			now = now.Add(time.Minute)
			if c := e.check(t).Checks[0]; c.Grab.State != store.GrabDownloading || c.Grab.Note != "" {
				t.Errorf("just resumed: %+v", c.Grab)
			}
			now = now.Add(7 * time.Hour)
			if c := e.check(t).Checks[0]; c.Grab.State != store.GrabStalled {
				t.Errorf("stalled for 7 hours after resuming: %+v", c.Grab)
			}
		})
	}
}
