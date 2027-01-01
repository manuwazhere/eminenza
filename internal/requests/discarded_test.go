package requests

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
)

// discardedFilm is the torrent discarded for the request of these tests: its
// file is torrentOf(discardedFilm), whatever name a release gives it.
const discardedFilm = "Il.Nome.Della.Rosa.1986.ITA.1080p.BluRay.x264-SCARTO"

var discardedHash = rel(discardedFilm, 1, 1).InfoHash

// twin is a release of the discarded torrent found by Prowlarr alone with no
// hash, only its page.
func twin(e *env, guid, title string, size int64, seeders int) indexer.Release {
	r := noHash("fake", guid, title, size)
	r.Seeders = seeders
	if e.ix.payloads == nil {
		e.ix.payloads = map[string]indexer.Payload{}
	}
	e.ix.payloads[title] = indexer.Payload{Torrent: torrentOf(discardedFilm)}
	return r
}

func discardFilm(t *testing.T, st *store.Store, id int64) {
	t.Helper()
	if err := st.Discard(ctx, id, discardedHash, discardedFilm, "annullata dall'utente"); err != nil {
		t.Fatal(err)
	}
}

func (e *env) finds(rels ...indexer.Release) {
	e.ix.search = func(indexer.Query) []indexer.Release { return rels }
}

// A torrent discarded for the request, found again with no hash (its ID is
// its page), is not sent again: its file tells which torrent it is, with the
// same name and with another one (outcome 507, finding 1). Its ID is
// discarded with the reason of the torrent, and the note tells the truth.
func TestDiscardedTorrentWithoutHashIsNotSent(t *testing.T) {
	for name, title := range map[string]string{"same name": discardedFilm, "another name": movieB} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			r := twin(e, "pagina", title, gibs(8), 9)
			e.finds(r)
			req := e.movieRequest(t)
			discardFilm(t, e.st, req.ID)
			res, err := e.svc.ProcessItem(ctx, req.ID, 0, 0, false)
			if err != nil || res.Status != ItemNotFound || res.Pick != nil {
				t.Fatalf("result = %+v, %v; want nothing sent", res, err)
			}
			if e.qbt.addCalls != 0 {
				t.Errorf("%d torrents sent, want none", e.qbt.addCalls)
			}
			if gs, _ := e.st.Grabs(ctx, req.ID); len(gs) != 0 {
				t.Errorf("grabs = %+v, want none", gs)
			}
			const want = "le release trovate sono torrent già scartati"
			if it := e.item(t, req.ID, 0, 0); it.State != store.StateNotFound || it.Note != want || res.Note != want {
				t.Errorf("item = %s %q, result %q; want %q", it.State, it.Note, res.Note, want)
			}
			reasons, err := e.st.DiscardedReasons(ctx, req.ID)
			if err != nil || reasons[r.ID()] != "annullata dall'utente" {
				t.Errorf("reasons = %v, %v; want the ID of the page with the reason of the torrent", reasons, err)
			}
		})
	}
}

// Three twins of the discarded torrent at the top do not use the tries up:
// the fourth release, good, is sent (message 510, §1).
func TestGoodReleaseAfterThreeDiscardedTwins(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.finds(twin(e, "p1", movieA, gibs(8), 9), twin(e, "p2", movieB, gibs(8), 8), twin(e, "p3", movieC, gibs(8), 7), rel(movieD, gibs(8), 6))
	req := e.movieRequest(t)
	discardFilm(t, e.st, req.ID)
	res, err := e.svc.ProcessItem(ctx, req.ID, 0, 0, false)
	if err != nil || res.Status != ItemSent || res.Pick.Release.Title != movieD {
		t.Fatalf("result = %+v, %v; want %s sent", res, err, movieD)
	}
	if len(e.qbt.added) != 1 {
		t.Errorf("added = %d torrents, want one", len(e.qbt.added))
	}
}

// The files fetched for one search are bounded (maxFilesTried): with more
// twins than that the next search goes on from the ones left.
func TestDiscardedTwinsAreBounded(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	var rels []indexer.Release
	for i := range maxFilesTried + 1 {
		rels = append(rels, twin(e, fmt.Sprint("p", i), fmt.Sprintf("Il.Nome.Della.Rosa.1986.ITA.1080p.BluRay.x264-G%02d", i), gibs(8), 90-i))
	}
	rels = append(rels, rel(movieD, gibs(8), 1))
	e.finds(rels...)
	req := e.movieRequest(t)
	discardFilm(t, e.st, req.ID)
	res, err := e.svc.ProcessItem(ctx, req.ID, 0, 0, false)
	if err != nil || res.Pick != nil || res.Note != "le release trovate sono torrent già scartati; alla prossima ricerca si provano le successive" {
		t.Fatalf("result = %+v, %v", res, err)
	}
	if d, _ := e.st.Discarded(ctx, req.ID); len(d) != maxFilesTried+1 { // and the torrent
		t.Errorf("%d discarded, want %d", len(d), maxFilesTried+1)
	}
	if res, err = e.svc.ProcessItem(ctx, req.ID, 0, 0, false); err != nil || res.Status != ItemSent || res.Pick.Release.Title != movieD {
		t.Fatalf("second result = %+v, %v; want %s sent", res, err, movieD)
	}
}

// The retry of a send from the saved list does the same: a release whose
// row has the hash of the discarded torrent (written by the queue of the
// copies) is left out, one whose file tells it is not sent.
func TestResendLeavesDiscardedTorrentsOut(t *testing.T) {
	t.Parallel()
	e := refusedMovie(t, qbtDown, movieA, movieB, movieC)
	e.qbt.addErr = nil
	found := e.remembered(t, e.req.ID, 0, 0)
	found[0].ReleaseID, found[0].InfoHash = "guid:p1", discardedHash
	found[1].ReleaseID, found[1].GUID, found[1].InfoHash = "guid:p2", "p2", ""
	if err := e.st.ReplaceFound(ctx, e.req.ID, 0, 0, found); err != nil {
		t.Fatal(err)
	}
	e.ix.payloads = map[string]indexer.Payload{found[0].Title: {Torrent: torrentOf(discardedFilm)}, found[1].Title: {Torrent: torrentOf(discardedFilm)}}
	discardFilm(t, e.st, e.req.ID)
	e.sync(t, 0, 0)
	res, err := e.svc.ProcessItem(ctx, e.req.ID, 0, 0, false)
	if err != nil || res.Status != ItemSent || res.Pick.Release.Title != found[2].Title || e.searches() != 0 {
		t.Fatalf("result = %+v, %v, %d searches; want %s from the saved list", res, err, e.searches(), found[2].Title)
	}
	if len(e.qbt.added) != 1 {
		t.Errorf("added = %d torrents, want one", len(e.qbt.added))
	}
}

// guidAlternative makes the alternatives of a monitor env rows with no hash,
// whose file is the one of torrent.
func (e *monitorEnv) guidAlternative(t *testing.T, title, torrent string) {
	t.Helper()
	rows, err := e.st.Found(ctx, e.req.ID, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	for i := range rows {
		if rows[i].Title == title {
			rows[i].ReleaseID, rows[i].GUID, rows[i].InfoHash = "guid:"+title, title, ""
		}
	}
	if err := e.st.ReplaceFound(ctx, e.req.ID, 0, 0, rows); err != nil {
		t.Fatal(err)
	}
	ix := e.svc.Indexer.(*fakeIndexer)
	if ix.payloads == nil {
		ix.payloads = map[string]indexer.Payload{}
	}
	ix.payloads[title] = indexer.Payload{Torrent: torrentOf(torrent)}
}

// The alternative of a blocked download that turns out, with its file in
// hand, to be the blocked torrent itself or one discarded is skipped before
// anything is removed (outcome 507, finding 2): the blocked torrent keeps its
// partial files, nothing is sent, and the ID is discarded.
func TestAlternativeThatIsTheBlockedTorrentIsSkipped(t *testing.T) {
	for name, torrent := range map[string]string{"itself": blockedName, "discarded": discardedFilm} {
		t.Run(name, func(t *testing.T) {
			e := newMonitorEnv(t, alt720)
			e.guidAlternative(t, alt720, torrent)
			if torrent == discardedFilm {
				discardFilm(t, e.st, e.req.ID)
			}
			e.now = e.now.Add(7 * time.Hour)
			rep := e.check(t)
			e.untouched(t)
			if c := rep.Checks[0]; c.Grab.State != store.GrabStalled || c.Replacement != nil {
				t.Errorf("check = %+v, want it blocked and kept", c)
			}
			d, err := e.st.Discarded(ctx, e.req.ID)
			if err != nil || !d["guid:"+alt720] || d[e.found[0].ID()] {
				t.Errorf("discarded = %v, %v; want the ID of the alternative and not the blocked release", d, err)
			}
		})
	}
}

// The next alternative, a real one, takes the place of the blocked download.
func TestRealAlternativeAfterTheBlockedTorrentItself(t *testing.T) {
	t.Parallel()
	e := newMonitorEnv(t, alt720, movieD)
	e.guidAlternative(t, alt720, blockedName)
	e.now = e.now.Add(7 * time.Hour)
	e.check(t)
	if want := e.found[2].InfoHash; len(e.qbt.deletes) != 1 || len(e.qbt.added) != 1 || e.qbt.added[0] != want {
		t.Errorf("deletes %v, added %v; want the blocked one replaced with %s", e.qbt.deletes, e.qbt.added, movieD)
	}
}

// A discarded torrent chosen by hand («Accetta comunque») is sent: the
// refusal is for the automatic sends only.
func TestDiscardedTorrentChosenByHandIsSent(t *testing.T) {
	t.Parallel()
	e, acc, _ := chooseEnv(t)
	if err := e.st.Discard(ctx, e.movie.ID, acc.InfoHash, acc.Title, "annullata dall'utente"); err != nil {
		t.Fatal(err)
	}
	plan, err := e.svc.PlanChoose(ctx, ChooseRequest{RequestID: e.movie.ID, ReleaseID: acc.ReleaseID, Override: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Adopt(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if len(e.qbt.added) != 1 {
		t.Errorf("added = %v, want the release chosen", e.qbt.added)
	}
}

// guidUpgrade is a 1080p release with no hash whose file is the torrent
// called name.
func (uw *upgradeWorld) guidUpgrade(title, name string) indexer.Release {
	if uw.ix.payloads == nil {
		uw.ix.payloads = map[string]indexer.Payload{}
	}
	uw.ix.payloads[title] = indexer.Payload{Torrent: torrentOf(name)}
	r := noHash("fake", "pagina-"+title, title, 4*gib)
	r.Seeders = 50
	return r
}

// linkedFilm is the torrent of an older grab of the request, replaced.
const linkedFilm = "Il.Nome.Della.Rosa.1986.ITA.1080p.BluRay.x264-GIA"

func (uw *upgradeWorld) linkFilm(t *testing.T) {
	t.Helper()
	h := rel(linkedFilm, 1, 1).InfoHash
	if _, err := uw.st.AddGrab(ctx, store.Grab{RequestID: uw.req.ID, ReleaseID: h, InfoHash: h, Title: linkedFilm, Method: "torrent", State: store.GrabReplaced}); err != nil {
		t.Fatal(err)
	}
}

// The automatic replacement of the library (D48) passes over a release whose
// file is a torrent discarded for the request, or the one of a grab of it,
// known only with the file in hand (messages 510 §1 and 512 §1, outcome 507
// finding 6): its ID is discarded and the next release is sent.
func TestUpgradeItemPassesOverAKnownTorrent(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, torrent, reason string }{
		{"discarded", discardedFilm, "annullata dall'utente"},
		{"already of the request", linkedFilm, sameTorrentReason},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			uw := newUpgradeWorld(t)
			discardFilm(t, uw.st, uw.req.ID)
			uw.linkFilm(t)
			first := uw.guidUpgrade(upNew1080, tc.torrent)
			uw.offer(first, rel(upNew1080b, 4*gib, 10))
			res := uw.upgrade(t)
			if res.Status != UpgradeSent || res.Release != upNew1080b {
				t.Fatalf("result = %+v, want the second release sent", res)
			}
			gs := uw.grabsOf(t)
			if len(gs) != 3 || gs[2].Title != upNew1080b {
				t.Errorf("grabs = %+v, want the second release alone", gs)
			}
			reasons, err := uw.st.DiscardedReasons(ctx, uw.req.ID)
			if err != nil || reasons[first.ID()] != tc.reason {
				t.Errorf("discarded = %v (%v), want %s with %q", reasons, err, first.ID(), tc.reason)
			}
		})
	}
}

// With nothing after it the library stays as it is, the note says why, and
// the files fetched are bounded.
func TestUpgradeItemWithKnownTorrentsOnly(t *testing.T) {
	t.Parallel()
	for _, n := range []int{1, maxFilesTried + 2} {
		uw := newUpgradeWorld(t)
		discardFilm(t, uw.st, uw.req.ID)
		var rels []indexer.Release
		for i := range n {
			rels = append(rels, uw.guidUpgrade(fmt.Sprintf("%s%d", upNew1080, i), discardedFilm))
		}
		uw.offer(rels...)
		res := uw.upgrade(t)
		if res.Status != UpgradeNone || res.Note != upgradeAllKnown || res.Release != "" {
			t.Errorf("%d twins: result = %+v, want none with the note", n, res)
		}
		if gs := uw.grabsOf(t); len(gs) != 1 || gs[0].State != store.GrabImported {
			t.Errorf("%d twins: grabs = %+v, want the library as it was", n, gs)
		}
		if d, _ := uw.st.Discarded(ctx, uw.req.ID); len(d) != min(n, maxFilesTried)+1 {
			t.Errorf("%d twins: %d discarded, want %d and the torrent", n, len(d), min(n, maxFilesTried))
		}
	}
}

// The person may replace the library with a discarded torrent, and is told
// when the release is a torrent of the request: nothing is discarded.
func TestKnownTorrentsByHandInTheLibrary(t *testing.T) {
	t.Parallel()
	uw := newUpgradeWorld(t)
	discardFilm(t, uw.st, uw.req.ID)
	uw.linkFilm(t)
	var saved []store.FoundRelease
	ids := map[string]string{}
	for title, torrent := range map[string]string{upNew1080: discardedFilm, upNew1080b: linkedFilm} {
		r := uw.guidUpgrade(title, torrent)
		ids[title] = r.ID()
		saved = append(saved, store.FoundRelease{ReleaseID: r.ID(), GUID: r.GUID, Title: title, Indexer: r.Indexer, Size: r.Size, Status: store.FoundAccepted, DownloadURL: r.DownloadURL})
	}
	if err := uw.st.ReplaceFound(ctx, uw.req.ID, 0, 0, saved); err != nil {
		t.Fatal(err)
	}
	before, _ := uw.st.Discarded(ctx, uw.req.ID)
	for _, title := range []string{upNew1080, upNew1080b} {
		_, err := uw.svc.PlanChoose(ctx, ChooseRequest{RequestID: uw.req.ID, ReleaseID: ids[title], Replace: true})
		if title == upNew1080 && err != nil {
			t.Errorf("discarded torrent by hand: %v, want a plan", err)
		}
		if title == upNew1080b && !errors.Is(err, ErrAdoptLinked) {
			t.Errorf("torrent of the request by hand: %v, want %v", err, ErrAdoptLinked)
		}
	}
	if after, _ := uw.st.Discarded(ctx, uw.req.ID); len(after) != len(before) {
		t.Errorf("discarded %v -> %v, want no change by hand", before, after)
	}
}

// A pack over the limit found with no hash, whose row got it later from the
// queue of the copies, and whose torrent was discarded: no file is asked for,
// however many times the scheduler tries (message 531, 5).
func TestOverLimitPackDiscardedByItsHashIsNotFetched(t *testing.T) {
	e := newEnv(t)
	r := e.episodeRequest(t)
	hash := strings.Repeat("ab", 20)
	row := store.FoundRelease{ReleaseID: "guid:pack", GUID: "pack", Status: store.FoundAccepted, OverLimit: true, Title: "Fake.Show.S01.ITA.1080p.WEB-DL.x264-GRP",
		InfoHash: strings.ToUpper(hash), DownloadURL: "http://indexer.invalid/pack", Size: gibs(400)}
	if err := e.st.ReplaceFound(ctx, r.ID, 1, 0, []store.FoundRelease{row}); err != nil {
		t.Fatal(err)
	}
	if err := e.st.Discard(ctx, r.ID, hash, row.Title, "bloccato"); err != nil {
		t.Fatal(err)
	}
	asked := 0
	e.svc.Indexer = &hookIndexer{Indexer: e.svc.Indexer, file: func(context.Context, indexer.Release) error { asked++; return nil }}
	for range 3 {
		if _, err := e.svc.SendOverLimitPack(ctx, r.ID, 1); !errors.Is(err, ErrNoSuchItem) {
			t.Errorf("err = %v, want ErrNoSuchItem", err)
		}
	}
	if asked != 0 {
		t.Errorf("%d files asked for, want none", asked)
	}
}
