package requests

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/download/downloadtest"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/library"
	"github.com/manuwazhere/eminenza/internal/store"
)

// D40: «Usa questa» on a release whose grab was replaced.

// resumingService is a downloader that can resume a torrent, as the embedded
// engine can: it records the resumes.
type resumingService struct {
	Torrents
	mu      *sync.Mutex
	resumed *[]string
}

func (r resumingService) Resume(_ context.Context, hash string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	*r.resumed = append(*r.resumed, hash)
	return nil
}

// retiringService says, as the engine's ListAll does, that a torrent is retiring.
type retiringService struct {
	Torrents
	hash string
}

func (r retiringService) ListAll(context.Context) ([]download.Torrent, error) {
	return []download.Torrent{{Hash: r.hash, Role: download.RoleRetiring}}, nil
}

// countingIndexer counts the files it is asked for.
type countingIndexer struct {
	*fakeIndexer
	mu    sync.Mutex
	files int
}

func (c *countingIndexer) Download(ctx context.Context, r indexer.Release) (indexer.Payload, error) {
	c.mu.Lock()
	c.files++
	c.mu.Unlock()
	return c.fakeIndexer.Download(ctx, r)
}

const newerName = "Il.Nome.Della.Rosa.1986.720p.WEB-DL.x264.ITA-NEW"

// reviveEnv is a movie whose release «good» of the last search was sent, then
// replaced by hand by another one (newer): the grab r is replaced and
// discarded, with the mark of removal when its torrent is still around; the
// newer one n covers the item.
type reviveEnv struct {
	*adoptEnv
	fg      store.FoundRelease
	idx     *countingIndexer
	r, n    store.Grab
	nHash   string
	resumed []string
	mu      sync.Mutex
}

// newReviveEnv: inClient puts the torrent of r in the client (paused, at
// 40%), withN adds the newer grab (its torrent in the client, 20%).
func newReviveEnv(t *testing.T, inClient, withN bool) *reviveEnv {
	t.Helper()
	return newReviveEnvOf(t, inClient, withN, "torrent")
}

// newReviveEnvOf is newReviveEnv with the method of the grab that was replaced
// (MethodUpgrade: it was sent by the automatic replacement).
func newReviveEnvOf(t *testing.T, inClient, withN bool, method string) *reviveEnv {
	t.Helper()
	ctx := context.Background()
	e, fg, _ := chooseEnv(t)
	re := &reviveEnv{adoptEnv: e, fg: fg}
	re.idx = &countingIndexer{fakeIndexer: e.svc.Indexer.(*fakeIndexer)}
	e.svc.Indexer = re.idx
	hash := fg.InfoHash
	if inClient {
		e.ours(fg.Title, 0.4)
		e.qbt.Entries[len(e.qbt.Entries)-1].State = download.StatePaused
	} else {
		hash = strings.Repeat("a", 40) // the torrent it had, gone, other than the one the release sends now
	}
	var err error
	re.r, err = e.st.AddGrab(ctx, store.Grab{RequestID: e.movie.ID, ReleaseID: fg.ReleaseID, InfoHash: hash, Title: "vecchio titolo", Indexer: "old", Score: 7, Method: method})
	if err != nil {
		t.Fatal(err)
	}
	if withN {
		re.nHash = e.ours(newerName, 0.2)
		re.n, err = e.st.AddGrab(ctx, store.Grab{RequestID: e.movie.ID, ReleaseID: re.nHash, InfoHash: re.nHash, Title: newerName, Method: "manual"})
		if err != nil {
			t.Fatal(err)
		}
	}
	// replaced by hand, as Adopt does it
	re.r.State, re.r.Note, re.r.ProgressAt = store.GrabReplaced, "sostituito a mano", e.now.Add(-48*time.Hour)
	if err := e.st.UpdateGrab(ctx, re.r); err != nil {
		t.Fatal(err)
	}
	if inClient {
		if err := e.st.SetRemovePending(ctx, re.r.ID, true); err != nil {
			t.Fatal(err)
		}
	}
	if err := discardGrab(ctx, e.st, re.r, "test"); err != nil {
		t.Fatal(err)
	}
	e.st.SetItem(ctx, e.movie.ID, 0, 0, store.StateSent, "")
	e.svc.Torrents = resumingService{Torrents: e.svc.Torrents, mu: &re.mu, resumed: &re.resumed}
	return re
}

func (re *reviveEnv) grab(t *testing.T, id int64) store.Grab {
	t.Helper()
	gs, err := re.st.Grabs(context.Background(), re.movie.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range gs {
		if g.ID == id {
			return g
		}
	}
	t.Fatalf("grab %d gone: %+v", id, gs)
	return store.Grab{}
}

func (re *reviveEnv) choose(replace bool) (AdoptPlan, error) {
	return re.svc.PlanChoose(context.Background(), ChooseRequest{RequestID: re.movie.ID, ReleaseID: re.fg.ReleaseID, Replace: replace})
}

// chooseAndAdopt plans and confirms, with the replacement when asked.
func (re *reviveEnv) chooseAndAdopt(t *testing.T) AdoptResult {
	t.Helper()
	plan, err := re.choose(true)
	if err != nil {
		t.Fatal(err)
	}
	res, err := re.svc.Adopt(context.Background(), plan)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// saveReplacement saves, as an adoption does for an imported grab, that n replaces an old grab.
func (re *reviveEnv) saveReplacement(t *testing.T) {
	t.Helper()
	if err := re.st.SaveReplacement(context.Background(), re.movie.ID, re.n.ID, re.r.ID, []string{"/lib/movies/Rosa.mkv"}); err != nil {
		t.Fatal(err)
	}
}

func (re *reviveEnv) replacements(t *testing.T) int {
	t.Helper()
	m, err := re.st.Replacements(context.Background(), re.n.ID)
	if err != nil {
		t.Fatal(err)
	}
	return len(m)
}

// refused checks that choosing the release is refused with want, before the
// file of the release is fetched, and that nothing changed.
func (re *reviveEnv) refused(t *testing.T, want error) {
	t.Helper()
	before, _ := re.st.Grabs(context.Background(), re.movie.ID)
	for _, replace := range []bool{false, true} {
		if _, err := re.choose(replace); !errors.Is(err, want) {
			t.Fatalf("PlanChoose(replace=%v) = %v, want %v", replace, err, want)
		}
	}
	if re.idx.files != 0 {
		t.Errorf("the file of the release was fetched %d times, want none: refused before", re.idx.files)
	}
	re.untouched(t)
	after, _ := re.st.Grabs(context.Background(), re.movie.ID)
	if len(after) != len(before) || !slices.EqualFunc(before, after, func(a, b store.Grab) bool {
		return a.ID == b.ID && a.State == b.State && a.RemovePending == b.RemovePending
	}) {
		t.Errorf("grabs changed by a refusal: %+v -> %+v", before, after)
	}
}

// The torrent is still in the client, paused (D38) and with its mark of
// removal: it is taken up again, not downloaded again. The newer grab that
// covers the item goes through «sostituire», its saved library replacement is
// forgotten, and the release stays discarded. The indexer is never asked for
// the file (it would fail here).
func TestReviveTorrentStillInTheClient(t *testing.T) {
	t.Parallel()
	re := newReviveEnv(t, true, true)
	re.idx.failTitle = map[string]bool{re.fg.Title: true}
	re.saveReplacement(t)
	ctx := context.Background()

	if _, err := re.choose(false); !errors.Is(err, ErrAdoptCovered) {
		t.Fatalf("without replace: %v, want ErrAdoptCovered (the newer grab covers the item)", err)
	}
	plan, err := re.choose(true)
	if err != nil {
		t.Fatalf("PlanChoose: %v (the file must not be asked for)", err)
	}
	if plan.Revive == nil || plan.Revive.How != ReviveInClient || !plan.Revive.Paused || plan.Revive.Grab.ID != re.r.ID || !plan.InQBT || plan.Payload != nil {
		t.Fatalf("plan = %+v, revive %+v", plan, plan.Revive)
	}
	if len(plan.Replaces) != 1 || plan.Replaces[0].Grab.ID != re.n.ID || !plan.Replaces[0].Remove {
		t.Fatalf("replaces = %+v, want the newer grab, its torrent going", plan.Replaces)
	}
	re.untouched(t)

	res, err := re.svc.Adopt(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Revived || res.Grab.ID != re.r.ID {
		t.Errorf("res = %+v", res)
	}
	if len(re.qbt.added) != 0 || re.idx.files != 0 {
		t.Errorf("added %v, files fetched %d: want nothing sent", re.qbt.added, re.idx.files)
	}
	if !slices.Equal(re.resumed, []string{re.fg.InfoHash}) {
		t.Errorf("resumed = %v, want its torrent", re.resumed)
	}
	r := re.grab(t, re.r.ID)
	if r.State != store.GrabDownloading || r.RemovePending || r.InfoHash != re.fg.InfoHash || r.Title != "vecchio titolo" || r.Method != MethodManual {
		t.Errorf("revived grab = %+v, want downloading in place, mark off, identity kept, a choice by hand", r)
	}
	if !r.ProgressAt.After(re.now.Add(-time.Hour)) {
		t.Errorf("progress_at = %v: the clock of the stall must restart (now %v)", r.ProgressAt, re.now)
	}
	n := re.grab(t, re.n.ID)
	if n.State != store.GrabReplaced || n.RemovePending {
		t.Errorf("newer grab = %+v, want replaced, its removal done", n)
	}
	if !slices.Contains(re.qbt.deletes, re.nHash+" true") {
		t.Errorf("deletes = %v, want the torrent of the newer grab removed", re.qbt.deletes)
	}
	if re.replacements(t) != 0 {
		t.Error("the library replacement saved for the newer grab is still there: its swap would start")
	}
	if d, _ := re.st.Discarded(ctx, re.movie.ID); !d[re.fg.ReleaseID] || !d[re.nHash] {
		t.Errorf("discarded = %v: the release stays discarded, so a search does not take it again", d)
	}
	if got := re.events(t, re.movie); !strings.Contains(got, EventRevived) || !strings.Contains(got, EventReplaced) {
		t.Errorf("events = %s", got)
	}
	if it := re.item(t, re.movie, 0, 0); it.State != store.StateSent {
		t.Errorf("item = %+v", it)
	}
	if gs, _ := re.st.Grabs(ctx, re.movie.ID); len(gs) != 2 {
		t.Errorf("grabs = %+v, want no new row", gs)
	}
}

// With a downloader that cannot resume (qBittorrent), only the state changes.
func TestReviveWithoutResumeSupport(t *testing.T) {
	t.Parallel()
	re := newReviveEnv(t, true, false)
	re.svc.Torrents = re.svc.Torrents.(resumingService).Torrents
	res := re.chooseAndAdopt(t)
	if !res.Revived || re.grab(t, re.r.ID).State != store.GrabDownloading || len(re.qbt.added) != 0 {
		t.Errorf("res %+v, grab %+v", res, re.grab(t, re.r.ID))
	}
}

// A torrent that is not paused is not resumed.
func TestReviveDoesNotResumeAMovingTorrent(t *testing.T) {
	t.Parallel()
	re := newReviveEnv(t, true, false)
	re.qbt.Entries[0].State = download.StateActive
	re.chooseAndAdopt(t)
	if len(re.resumed) != 0 {
		t.Errorf("resumed = %v, want none", re.resumed)
	}
}

// Nothing covers the item (the newer grab was deleted): no replacement step.
func TestReviveWithNothingCoveringNeedsNoReplace(t *testing.T) {
	t.Parallel()
	re := newReviveEnv(t, true, false)
	plan, err := re.choose(false)
	if err != nil || len(plan.Replaces) != 0 || plan.Revive == nil {
		t.Fatalf("plan %+v, %v", plan, err)
	}
	if _, err := re.svc.Adopt(context.Background(), plan); err != nil {
		t.Fatal(err)
	}
	if g := re.grab(t, re.r.ID); g.State != store.GrabDownloading || g.RemovePending {
		t.Errorf("grab = %+v", g)
	}
}

// A torrent still in the client whose grab has imports rows goes back to imported.
func TestReviveTorrentInTheClientWithImportsIsImportedAgain(t *testing.T) {
	t.Parallel()
	re := newReviveEnv(t, true, true)
	ctx := context.Background()
	if err := re.st.AddImport(ctx, store.Import{RequestID: re.movie.ID, GrabID: re.r.ID, Source: "/downloads/x", Dest: "/lib/movies/Rosa.mkv", Method: "hardlink", Size: 1}); err != nil {
		t.Fatal(err)
	}
	re.chooseAndAdopt(t)
	if g := re.grab(t, re.r.ID); g.State != store.GrabImported || g.RemovePending || g.Method != "torrent" {
		t.Errorf("grab = %+v, want imported, sent as it was", g)
	}
}

// The torrent is gone but the grab is in the library: it is imported again,
// nothing is sent and no file is fetched, and the newer grab goes through
// «sostituire» with its saved replacement forgotten, or the swap would start
// when it completes.
func TestReviveGoneWithImportsIsImportedAgain(t *testing.T) {
	t.Parallel()
	re := newReviveEnv(t, false, true)
	re.idx.failTitle = map[string]bool{re.fg.Title: true}
	re.saveReplacement(t)
	ctx := context.Background()
	if err := re.st.AddImport(ctx, store.Import{RequestID: re.movie.ID, GrabID: re.r.ID, Source: "/downloads/x", Dest: "/lib/movies/Rosa.mkv", Method: "hardlink", Size: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := re.choose(false); !errors.Is(err, ErrAdoptCovered) {
		t.Fatalf("without replace: %v, want ErrAdoptCovered", err)
	}
	plan, err := re.choose(true)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Revive == nil || plan.Revive.How != ReviveImported || len(plan.Replaces) != 1 {
		t.Fatalf("plan = %+v", plan)
	}
	res, err := re.svc.Adopt(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Revived || len(re.qbt.added) != 0 || re.idx.files != 0 {
		t.Errorf("res %+v, added %v, files %d", res, re.qbt.added, re.idx.files)
	}
	if g := re.grab(t, re.r.ID); g.State != store.GrabImported || g.RemovePending {
		t.Errorf("grab = %+v, want imported", g)
	}
	if n := re.grab(t, re.n.ID); n.State != store.GrabReplaced {
		t.Errorf("newer grab = %+v, want replaced", n)
	}
	if re.replacements(t) != 0 {
		t.Error("the saved replacement of the newer grab is still there")
	}
	if !slices.Equal(res.LeftToMonitor, []string{re.nHash}) || len(re.qbt.deletes) != 0 {
		t.Errorf("left to the monitor %v, deletes %v: nothing removed by the adoption, the monitor does it", res.LeftToMonitor, re.qbt.deletes)
	}
	if _, err := re.svc.Check(ctx, false); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(re.qbt.deletes, re.nHash+" true") {
		t.Errorf("deletes = %v after a round, want the newer torrent removed", re.qbt.deletes)
	}
	if n := re.grab(t, re.n.ID); n.RemovePending {
		t.Errorf("newer grab = %+v, want its mark cleared", n)
	}
	if !strings.Contains(re.events(t, re.movie), EventFinished) {
		t.Errorf("events = %s, want the request finished again", re.events(t, re.movie))
	}
}

// The torrent is gone and nothing was imported: the release is sent again on
// the same row, which takes the identity of the torrent sent and is checked
// from scratch (the first check of Adopt runs).
func TestReviveGoneWithoutImportsSendsAgainOnTheSameRow(t *testing.T) {
	t.Parallel()
	re := newReviveEnv(t, false, true)
	ctx := context.Background()
	re.setNReplaced(t)
	plan, err := re.choose(false)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Revive == nil || plan.Revive.How != ReviveResend || plan.InQBT || plan.Payload == nil || len(plan.Replaces) != 0 {
		t.Fatalf("plan = %+v", plan)
	}
	res, err := re.svc.Adopt(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(re.qbt.added, []string{re.fg.InfoHash}) || re.idx.files != 1 {
		t.Errorf("added %v, files %d: want the release sent (the file fetched once, at the plan)", re.qbt.added, re.idx.files)
	}
	if res.Revived || res.Grab.ID != re.r.ID || res.Check == nil {
		t.Errorf("res = %+v, want the same row and the first check made", res)
	}
	gs, _ := re.st.Grabs(ctx, re.movie.ID)
	if len(gs) != 2 {
		t.Fatalf("grabs = %+v, want no new row", gs)
	}
	r := re.grab(t, re.r.ID)
	if r.State != store.GrabDownloading || r.RemovePending || r.InfoHash != re.fg.InfoHash || r.Title != re.fg.Title || r.Indexer != "fake" || r.Score != 100 ||
		r.Method != MethodManual || r.ReleaseID != re.fg.ReleaseID || r.Note != "" || r.CheckedAt.IsZero() {
		t.Errorf("grab = %+v, want the identity of the release sent now", r)
	}
	if d, _ := re.st.Discarded(ctx, re.movie.ID); !d[re.fg.ReleaseID] {
		t.Errorf("discarded = %v", d)
	}
	if got := re.events(t, re.movie); !strings.HasSuffix(got, EventChosen) {
		t.Errorf("events = %s", got)
	}
}

// setNReplaced makes the newer grab one that is gone too (replaced and discarded).
func (re *reviveEnv) setNReplaced(t *testing.T) {
	t.Helper()
	n := re.n
	n.State = store.GrabReplaced
	if err := re.st.UpdateGrab(context.Background(), n); err != nil {
		t.Fatal(err)
	}
}

// (a) The grab that replaced it is imported already: D54, a swap in reverse.
// The plan replaces it by a swap of its library files, as any imported grab,
// and what is confirmed saves the replacement and marks it replaced.
func TestReviveReplacerImportedIsPlannedAsASwap(t *testing.T) {
	t.Parallel()
	for _, inClient := range []bool{true, false} {
		re := newReviveEnv(t, inClient, true)
		re.importedReplacer(t)
		plan, err := re.choose(true)
		if err != nil {
			t.Fatalf("inClient=%v: %v", inClient, err)
		}
		if len(plan.Replaces) != 1 || plan.Replaces[0].Grab.ID != re.n.ID || !plan.Replaces[0].Imported ||
			!slices.Equal(plan.Replaces[0].LibraryFiles, []string{"/lib/movies/Rosa.mkv"}) {
			t.Fatalf("inClient=%v: replaces = %+v, want the imported grab with its library file", inClient, plan.Replaces)
		}
		if _, err := re.svc.Adopt(context.Background(), plan); err != nil {
			t.Fatalf("inClient=%v: %v", inClient, err)
		}
		if n := re.grab(t, re.n.ID); n.State != store.GrabReplaced || !n.RemovePending {
			t.Errorf("inClient=%v: replacer = %+v, want it replaced and waiting", inClient, n)
		}
		saved, err := re.st.Replacements(context.Background(), re.r.ID)
		if err != nil || len(saved[re.n.ID]) != 1 {
			t.Errorf("inClient=%v: saved replacements of the revived grab = %v, %v", inClient, saved, err)
		}
	}
}

// (b) The torrent is retiring (seeding to the minimum before it goes away).
func TestReviveRefusedWhenTheTorrentIsRetiring(t *testing.T) {
	t.Parallel()
	re := newReviveEnv(t, false, true)
	// In the client, but not among ours, as the engine answers for a retiring one.
	h := strings.Repeat("a", 40)
	re.qbt.Entries = append(re.qbt.Entries, otherCategoryTorrent(h))
	re.svc.Torrents = retiringService{Torrents: re.svc.Torrents, hash: h}
	re.refused(t, ErrReviveRetiring)
}

// A torrent elsewhere that is not retiring is refused with the usual words, never sent again.
func TestReviveRefusedWhenTheTorrentIsElsewhere(t *testing.T) {
	t.Parallel()
	re := newReviveEnv(t, false, false)
	re.qbt.Entries = append(re.qbt.Entries, otherCategoryTorrent(strings.Repeat("a", 40)))
	_, err := re.choose(false)
	if err == nil || errors.Is(err, ErrReviveRetiring) || !IsUserError(err) || !strings.Contains(err.Error(), "non lo tocco") {
		t.Fatalf("err = %v, want the torrent elsewhere refused", err)
	}
	if re.idx.files != 0 {
		t.Errorf("file fetched %d times", re.idx.files)
	}
}

// (c) The torrent is gone, nothing was imported, and the grab that replaced
// it is still there: it is not sent again; once that one is replaced, it is.
func TestReviveRefusedWhileTheReplacerIsActive(t *testing.T) {
	t.Parallel()
	for _, state := range []store.GrabState{store.GrabDownloading, store.GrabStalled, store.GrabMissing, store.GrabCompleted, store.GrabImportFailed} {
		t.Run(string(state), func(t *testing.T) {
			re := newReviveEnv(t, false, true)
			n := re.n
			n.State = state
			if err := re.st.UpdateGrab(context.Background(), n); err != nil {
				t.Fatal(err)
			}
			re.refused(t, ErrReviveReplacerActive)
		})
	}
	// Gone for good: sent again.
	re := newReviveEnv(t, false, true)
	re.setNReplaced(t)
	if _, err := re.choose(false); err != nil {
		t.Fatalf("with the replacer replaced: %v", err)
	}
}

// With a pack or a multi-episode grab: what covers is what the grab holds.
func TestReviveReplacerCoversByEpisodes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, c := range []struct {
		name    string
		season  int
		episode int
		title   string
		state   store.GrabState
		want    error
	}{
		{"the pack imported", 1, 0, "Serie.Finta.S01.ITA", store.GrabImported, ErrRevivePack},
		{"another episode imported", 1, 3, "Serie.Finta.S01E03.ITA", store.GrabImported, nil},
		{"two episodes with it, imported", 1, 1, "Serie.Finta.S01E01E02.ITA", store.GrabImported, ErrRevivePack},
		{"another season imported", 2, 0, "Serie.Finta.S02.ITA", store.GrabImported, nil},
		{"the pack active", 1, 0, "Serie.Finta.S01.ITA", store.GrabDownloading, ErrReviveReplacerActive},
	} {
		t.Run(c.name, func(t *testing.T) {
			e2 := newAdoptEnv(t)
			o, err := e2.st.AddGrab(ctx, store.Grab{RequestID: e2.show.ID, Season: 1, Episode: 2, ReleaseID: "b", InfoHash: hash('b'), Title: "Serie.Finta.S01E02.ITA", Method: "torrent", State: store.GrabReplaced})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := e2.st.AddGrab(ctx, store.Grab{RequestID: e2.show.ID, Season: c.season, Episode: c.episode, ReleaseID: "z", InfoHash: hash('z'), Title: c.title, Method: "torrent", State: c.state}); err != nil {
				t.Fatal(err)
			}
			_, err = e2.svc.reviveState(ctx, e2.show.ID, o.ID)
			if c.want == nil {
				// the torrent is gone and nothing was imported: it would be sent again, with nothing covering it
				if err != nil {
					t.Fatalf("err = %v, want none", err)
				}
				return
			}
			if !errors.Is(err, c.want) {
				t.Fatalf("err = %v, want %v", err, c.want)
			}
		})
	}
}

// A swap under way for the grab that would be replaced: refused, with nothing done.
func TestReviveRefusedWhileASwapIsUnderWay(t *testing.T) {
	t.Parallel()
	re := newReviveEnv(t, true, true)
	if _, err := re.st.BeginSwap(context.Background(), re.movie.ID, re.n.ID, nil, nil); err != nil {
		t.Fatal(err)
	}
	re.refused(t, ErrReviveSwap)
}

// The swap starts between the plan and the confirmation: the confirmation refuses too.
func TestReviveConfirmationRefusedWhenASwapStarts(t *testing.T) {
	t.Parallel()
	re := newReviveEnv(t, true, true)
	plan, err := re.choose(true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := re.st.BeginSwap(context.Background(), re.movie.ID, re.n.ID, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := re.svc.Adopt(context.Background(), plan); !errors.Is(err, ErrReviveSwap) {
		t.Fatalf("err = %v, want ErrReviveSwap", err)
	}
	re.untouched(t)
	if g := re.grab(t, re.r.ID); g.State != store.GrabReplaced || !g.RemovePending {
		t.Errorf("grab = %+v, want it untouched", g)
	}
}

// What was planned is what is confirmed: a torrent that went between the two
// changes the way the grab comes back, and nothing is done.
func TestReviveConfirmationChangedWhenTheTorrentGoes(t *testing.T) {
	t.Parallel()
	re := newReviveEnv(t, true, false)
	plan, err := re.choose(false)
	if err != nil {
		t.Fatal(err)
	}
	re.qbt.Entries = nil // removed by a person meanwhile
	if _, err := re.svc.Adopt(context.Background(), plan); !errors.Is(err, ErrAdoptChanged) {
		t.Fatalf("err = %v, want ErrAdoptChanged", err)
	}
	re.untouched(t)
	if g := re.grab(t, re.r.ID); g.State != store.GrabReplaced {
		t.Errorf("grab = %+v, want it untouched", g)
	}

	// And the other way round: planned to be sent again, the torrent is back.
	re2 := newReviveEnv(t, false, false)
	plan2, err := re2.choose(false)
	if err != nil || plan2.Revive.How != ReviveResend {
		t.Fatalf("plan %+v, %v", plan2.Revive, err)
	}
	re2.ours(re2.fg.Title, 0.4)
	re2.qbt.Entries[0].Hash = strings.Repeat("a", 40) // under the hash the grab has
	if _, err := re2.svc.Adopt(context.Background(), plan2); !errors.Is(err, ErrAdoptChanged) {
		t.Fatalf("err = %v, want ErrAdoptChanged", err)
	}
	if len(re2.qbt.added) != 0 {
		t.Errorf("added %v, want nothing sent", re2.qbt.added)
	}
}

// The replacement planned is the one confirmed (sameReplaces): a second newer
// grab that appears between the two changes it.
func TestReviveConfirmationChangedWhenAnotherGrabCovers(t *testing.T) {
	t.Parallel()
	re := newReviveEnv(t, true, true)
	plan, err := re.choose(true)
	if err != nil {
		t.Fatal(err)
	}
	h := re.ours("Il.Nome.Della.Rosa.1986.DVDRip.x264.ITA-MID", 0.1)
	if _, err := re.st.AddGrab(context.Background(), store.Grab{RequestID: re.movie.ID, ReleaseID: h, InfoHash: h, Title: "mid", Method: "manual"}); err != nil {
		t.Fatal(err)
	}
	if _, err := re.svc.Adopt(context.Background(), plan); !errors.Is(err, ErrAdoptChanged) {
		t.Fatalf("err = %v, want ErrAdoptChanged", err)
	}
	if g := re.grab(t, re.r.ID); g.State != store.GrabReplaced {
		t.Errorf("grab = %+v, want it untouched", g)
	}
}

// A release of an ordinary grab (not replaced) is not a revival: the page
// shows no form for it, and a choice that arrives anyway is refused as before.
func TestChoosingAReleaseWithAnActiveGrabStaysLinked(t *testing.T) {
	t.Parallel()
	re := newReviveEnv(t, true, false)
	r := re.grab(t, re.r.ID)
	r.State = store.GrabDownloading
	if err := re.st.UpdateGrab(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	if _, err := re.choose(false); !errors.Is(err, ErrAdoptLinked) {
		t.Fatalf("err = %v, want ErrAdoptLinked", err)
	}
}

// The torrent of the replaced grab waits for the new one's metadata (D38): the
// newer grab's torrent is paused (no path yet), and once the revived
// torrent has its path the monitor completes the removal with the files of
// the revived torrent kept: the older grab counts as the one that replaces it.
func TestReviveReplacementWaitsForTheRevivedTorrent(t *testing.T) {
	t.Parallel()
	re := newReviveEnv(t, true, true)
	// The revived torrent has no metadata yet.
	for i := range re.qbt.Entries {
		if re.qbt.Entries[i].Hash == re.fg.InfoHash {
			re.qbt.Entries[i].ContentPath = ""
		}
	}
	re.chooseAndAdopt(t)
	if n := re.grab(t, re.n.ID); n.State != store.GrabReplaced || !n.RemovePending {
		t.Fatalf("newer grab = %+v, want it kept, its mark on, until the revived torrent has a path", n)
	}
	if len(re.qbt.deletes) != 0 {
		t.Fatalf("deletes = %v, want none yet", re.qbt.deletes)
	}
	if _, st := re.svc.replacementPath(context.Background(), re.grab(t, re.n.ID)); st != replacementWaiting {
		t.Errorf("replacement state = %v, want waiting: the revived grab is the one that replaces it", st)
	}
	// A round while it has no path changes nothing; once it has one, the
	// newer torrent goes, with its files (they are not the revived one's).
	if _, err := re.svc.Check(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if len(re.qbt.deletes) != 0 {
		t.Fatalf("deletes = %v while the revived torrent has no path", re.qbt.deletes)
	}
	re.qbt.Lock()
	for i := range re.qbt.Entries {
		if re.qbt.Entries[i].Hash == re.fg.InfoHash {
			re.qbt.Entries[i].ContentPath = savePath + "/Altro"
		}
	}
	re.qbt.Unlock()
	if _, err := re.svc.Check(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(re.qbt.deletes, re.nHash+" true") {
		t.Errorf("deletes = %v, want the newer torrent removed with its files", re.qbt.deletes)
	}
	if n := re.grab(t, re.n.ID); n.RemovePending {
		t.Errorf("newer grab = %+v, want its mark cleared", n)
	}
}

// otherCategoryTorrent is a torrent of qBittorrent that is not in our category.
func otherCategoryTorrent(h string) downloadtest.Entry {
	return downloadtest.Theirs(download.Torrent{Hash: h, Name: "Altrove", State: download.StateActive, Progress: 1, SavePath: savePath, ContentPath: savePath + "/Altrove"})
}

// The automatic follow-up does not pick it again: the revived grab stalls
// again, and the monitor, looking for an alternative in the saved search,
// finds no other release (the revived one is taken and discarded, so it is
// not an alternative to itself): nothing is sent, nothing removed.
func TestRevivedReleaseIsNotItsOwnAlternative(t *testing.T) {
	t.Parallel()
	re := newReviveEnv(t, true, false)
	re.chooseAndAdopt(t)
	re.qbt.Lock()
	tor := &re.qbt.Entries[0]
	tor.State, tor.Progress, tor.Availability = download.StateStalled, 0.1, 0.2
	re.qbt.Unlock()
	for range 2 { // the first round sees the progress, the second finds it stalled
		re.now = re.now.Add(7 * time.Hour)
		if _, err := re.svc.Check(context.Background(), false); err != nil {
			t.Fatal(err)
		}
	}
	if len(re.qbt.added) != 0 || len(re.qbt.deletes) != 0 {
		t.Errorf("added %v, deletes %v: want the revived release kept, none sent in its place", re.qbt.added, re.qbt.deletes)
	}
	if g := re.grab(t, re.r.ID); g.State != store.GrabStalled || !strings.Contains(g.Note, "nessuna alternativa") {
		t.Errorf("grab = %+v, want it blocked with no alternative", g)
	}
	if d, _ := re.st.Discarded(context.Background(), re.movie.ID); !d[re.fg.ReleaseID] {
		t.Errorf("discarded = %v", d)
	}
}

// Where the files of the torrent that replaced a grab are: the grabs that came
// after it first; the older ones not replaced only when none came after (a
// replaced grab brought back by hand, D40).
func TestReplacementPathPrefersTheGrabsThatCameAfter(t *testing.T) {
	t.Parallel()
	e := newAdoptEnv(t)
	ctx := context.Background()
	add := func(name string, state store.GrabState) store.Grab {
		h := e.ours(name, 0.5)
		g, err := e.st.AddGrab(ctx, store.Grab{RequestID: e.movie.ID, ReleaseID: h, InfoHash: h, Title: name, Method: "manual", State: state})
		if err != nil {
			t.Fatal(err)
		}
		return g
	}
	older := add("Il.Nome.Della.Rosa.1986.A", store.GrabDownloading)
	g := add("Il.Nome.Della.Rosa.1986.G", store.GrabReplaced)
	later := add("Il.Nome.Della.Rosa.1986.B", store.GrabDownloading)
	path, st := e.svc.replacementPath(ctx, g)
	if st != replacementKnown || path != savePath+"/"+later.Title {
		t.Errorf("path %q, %v: want the one that came after (%s)", path, st, later.Title)
	}
	later.State = store.GrabReplaced
	if err := e.st.UpdateGrab(ctx, later); err != nil {
		t.Fatal(err)
	}
	path, st = e.svc.replacementPath(ctx, g)
	if st != replacementKnown || path != savePath+"/"+older.Title {
		t.Errorf("path %q, %v: want the older one when none came after (%s)", path, st, older.Title)
	}
}

// importedReplacer makes the newer grab one that is imported: its torrent is
// out of the way and a file of it is in the library (a row of imports).
func (re *reviveEnv) importedReplacer(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	n := re.n
	n.State = store.GrabImported
	if err := re.st.UpdateGrab(ctx, n); err != nil {
		t.Fatal(err)
	}
	re.svc.Library = &library.Importer{MoviesDir: "/lib/movies"} // an imported grab is replaced only with a library set
	if err := re.st.AddImport(ctx, store.Import{RequestID: re.movie.ID, GrabID: n.ID, Source: "/downloads/x", Dest: "/lib/movies/Rosa.mkv", Method: "hardlink", Size: 1}); err != nil {
		t.Fatal(err)
	}
}

// «Usa questa» on the replaced release while the newer grab (the one that
// replaced it) has lost its torrent (missing): with the old torrent still in
// the client it is taken up again and the missing one is replaced; no
// ErrReviveReplacerActive (that one is for a re-send, see
// TestReviveRefusedWhileTheReplacerIsActive).
func TestReviveInClientOverAMissingReplacer(t *testing.T) {
	t.Parallel()
	re := newReviveEnv(t, true, true)
	n := re.n
	n.State = store.GrabMissing
	if err := re.st.UpdateGrab(context.Background(), n); err != nil {
		t.Fatal(err)
	}
	re.chooseAndAdopt(t)
	if r := re.grab(t, re.r.ID); r.State != store.GrabDownloading || r.RemovePending {
		t.Errorf("revived grab = %+v", r)
	}
	if n := re.grab(t, re.n.ID); n.State != store.GrabReplaced {
		t.Errorf("newer grab = %+v, want it replaced", n)
	}
}

// D48: an automatic replacement brought back by hand and downloading again
// is a replacement under way: the library row of the grab it replaces, when
// that one is in the library, starts from now, with its note, as after the
// send. A grab that is not in the library has no row, and none is made; one
// brought back that was not sent by the replacement leaves the rows alone.
func TestReviveOfAnUpgradePostponesTheLibraryRowOfWhatItReplaces(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, c := range []struct {
		name     string
		method   string
		imported bool // the grab that is replaced is in the library
		row      bool
	}{
		{"upgrade, replaced one in the library", MethodUpgrade, true, true},
		{"upgrade, replaced one not in the library", MethodUpgrade, false, false},
		{"not an upgrade", "torrent", true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			re := newReviveEnvOf(t, true, true, c.method)
			re.idx.failTitle = map[string]bool{re.fg.Title: true}
			if c.imported {
				re.importedReplacer(t)
			}
			if res := re.chooseAndAdopt(t); !res.Revived {
				t.Fatalf("res = %+v, want revived", res)
			}
			row, err := re.st.Schedule(ctx, re.movie.ID, 0, 0)
			if !c.row {
				if !errors.Is(err, store.ErrNotFound) {
					t.Errorf("row = %+v, %v, want none", row, err)
				}
				return
			}
			if err != nil || row.Kind != store.ScheduleLibrary || row.LastResult != ResultLibraryReplacing || !strings.HasPrefix(row.LastNote, "sostituzione avviata il ") {
				t.Errorf("row = %+v, %v, want the library row started again with its note", row, err)
			}
		})
	}
}
