package requests

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/download/downloadtest"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// handBench is the bench of the titles whose releases the person chooses
// (message 684): the movie 192 and the show 7 of newEnv, with the downloader in
// memory. The usual test:
//
//	b := newHandBench(t)
//	a := b.offer("Il.Nome.Della.Rosa.1986.ITA.1080p.BluRay.x265-GRP", 6) // GiB
//	req := b.movie(t, true)      // true: by hand
//	b.search(t, req.ID)          // «Cerca ora», or b.item for the scheduler
//	b.wantSent(t)                // nothing was sent, by any road
//	b.choose(t, req.ID, 0, 0, a) // the person takes one
//	b.wantSent(t, a)
//
// A blocked download is b.block, a round of the monitor b.round, a change of
// the choice b.set.
type handBench struct {
	*env
	client *downloadtest.Fake
	clock  time.Time // of the service; today at the start
	offers []indexer.Release
}

func newHandBench(t *testing.T) *handBench {
	t.Helper()
	b := &handBench{env: newEnv(t), client: &downloadtest.Fake{Root: t.TempDir()}, clock: today}
	b.svc.Torrents, b.svc.SavePath = b.client, b.client.Root
	b.svc.Now = func() time.Time { return b.clock }
	b.ix.payloads = map[string]indexer.Payload{}
	b.ix.search = func(indexer.Query) []indexer.Release { return slices.Clone(b.offers) }
	return b
}

// offer adds a release to what every search finds, with its .torrent of one
// file. What does not fit the item is filtered out by the search, as always.
func (b *handBench) offer(title string, gib float64) indexer.Release {
	name := title + ".mkv"
	data := []byte(fmt.Sprintf("d8:announce3:foo4:infod6:lengthi%de4:name%d:%s12:piece lengthi16384e6:pieces20:%see", gibs(gib), len(name), name, strings.Repeat("x", 20)))
	h, err := indexer.TorrentInfoHash(data)
	if err != nil {
		panic(err)
	}
	r := indexer.Release{Indexer: "fake", Title: title, GUID: title, InfoHash: h, Size: gibs(gib), Seeders: 10, DownloadURL: "http://x/" + h}
	b.ix.mu.Lock()
	defer b.ix.mu.Unlock()
	b.ix.payloads[title] = indexer.Payload{Torrent: data}
	b.offers = append(b.offers, r)
	return r
}

// movie and show make a request, by hand or automatic.
func (b *handBench) movie(t *testing.T, byHand bool) store.Request {
	t.Helper()
	return b.create(t, tmdb.KindMovie, 192, nil, byHand)
}

func (b *handBench) show(t *testing.T, byHand bool, seasons ...int) store.Request {
	t.Helper()
	return b.create(t, tmdb.KindShow, 7, seasons, byHand)
}

func (b *handBench) create(t *testing.T, kind tmdb.Kind, id int, seasons []int, byHand bool) store.Request {
	t.Helper()
	req, _, err := b.svc.Create(context.Background(), kind, id, seasons, WithChoice(byHand))
	if err != nil || req.ByHand != byHand {
		t.Fatalf("Create = %+v, %v", req, err)
	}
	return req
}

// set changes who chooses, as the select of the page does.
func (b *handBench) set(t *testing.T, id int64, byHand bool) {
	t.Helper()
	if req, err := b.svc.SetByHand(context.Background(), id, byHand); err != nil || req.ByHand != byHand {
		t.Fatalf("SetByHand(%v) = %+v, %v", byHand, req, err)
	}
}

// search is «Cerca ora» (and `request search`).
func (b *handBench) search(t *testing.T, id int64) Result {
	t.Helper()
	res, err := b.svc.Process(context.Background(), id, false)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// searchItem is the search of one item by the scheduler.
func (b *handBench) searchItem(t *testing.T, id int64, season, episode int) ItemResult {
	t.Helper()
	res, err := b.svc.ProcessItem(context.Background(), id, season, episode, false)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// choose is «Usa questa» of the person on a release of the list of an item.
func (b *handBench) choose(t *testing.T, id int64, season, episode int, r indexer.Release) store.Grab {
	t.Helper()
	g, err := b.chooseBy(ByPerson, id, season, episode, r)
	if err != nil {
		t.Fatalf("choose %s: %v", r.Title, err)
	}
	return g
}

func (b *handBench) chooseBy(by Chooser, id int64, season, episode int, r indexer.Release) (store.Grab, error) {
	ctx := context.Background()
	plan, err := b.svc.PlanChoose(ctx, ChooseRequest{By: by, RequestID: id, Season: season, Episode: episode, ReleaseID: r.ID(), Replace: true})
	if err != nil {
		return store.Grab{}, err
	}
	res, err := b.svc.Adopt(ctx, plan)
	return res.Grab, err
}

// block makes the torrent of a release blocked for the next rounds: stalled,
// with nobody who has the missing pieces, and no progress for StallAfter.
func (b *handBench) block(t *testing.T, r indexer.Release) {
	t.Helper()
	b.torrent(t, r, func(tr *download.Torrent) { tr.State, tr.Availability, tr.Progress = download.StateStalled, 0.2, 0.3 })
	b.round(t) // it sees the progress there is
	b.clock = b.clock.Add(b.svc.stallAfter() + time.Hour)
	b.svc.seenMu.Lock()
	for id := range b.svc.looked { // the service was on all that time
		b.svc.looked[id] = true
	}
	b.svc.seenMu.Unlock()
}

// torrent changes the torrent of a release in the downloader.
func (b *handBench) torrent(t *testing.T, r indexer.Release, change func(*download.Torrent)) {
	t.Helper()
	b.client.Lock()
	defer b.client.Unlock()
	for i := range b.client.Entries {
		if b.client.Entries[i].Has(r.InfoHash) {
			change(&b.client.Entries[i].Torrent)
			return
		}
	}
	t.Fatalf("%s is not in the downloader", r.Title)
}

// round is a round of the monitor.
func (b *handBench) round(t *testing.T) CheckReport {
	t.Helper()
	rep, err := b.svc.Check(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

// grab is the download of a release as it is saved.
func (b *handBench) grab(t *testing.T, id int64, r indexer.Release) store.Grab {
	t.Helper()
	grabs, err := b.st.Grabs(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range grabs {
		if g.ReleaseID == r.ID() {
			return g
		}
	}
	t.Fatalf("no grab of %s in %+v", r.Title, grabs)
	return store.Grab{}
}

// wantSent checks what the downloader has: these torrents, no other, and none
// was ever removed.
func (b *handBench) wantSent(t *testing.T, want ...indexer.Release) {
	t.Helper()
	b.client.Lock()
	defer b.client.Unlock()
	if len(b.client.Entries) != len(want) || len(b.client.Added) != len(want) || len(b.client.Deletes) != 0 {
		t.Fatalf("the downloader has %d torrents (%d sent, removed %v), want %d", len(b.client.Entries), len(b.client.Added), b.client.Deletes, len(want))
	}
	for _, r := range want {
		if !slices.ContainsFunc(b.client.Entries, func(e downloadtest.Entry) bool { return e.Has(r.InfoHash) }) {
			t.Errorf("%s is not in the downloader", r.Title)
		}
	}
}

// wantToChoose checks the items to choose, with how many releases fit.
func (b *handBench) wantToChoose(t *testing.T, id int64, want map[ItemKey]int) {
	t.Helper()
	ctx := context.Background()
	req, err := b.st.Request(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	m, err := b.svc.ToChoose(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	got := map[ItemKey]int{}
	for k, c := range m {
		got[k] = c.Fit
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("to choose = %v, want %v", got, want)
	}
}

const (
	handMovieA = "Il.Nome.Della.Rosa.1986.ITA.1080p.BluRay.x265-AAA"
	handMovieB = "Il.Nome.Della.Rosa.1986.ITA.1080p.BluRay.x264-BBB"
)

// A movie by hand is searched and nothing is sent; the person chooses, and that
// one goes. The program is refused with the same release.
func TestByHandMovieIsSearchedAndThePersonChooses(t *testing.T) {
	t.Parallel()
	b := newHandBench(t)
	b.offer(handMovieA, 6)
	second := b.offer(handMovieB, 9)
	req := b.movie(t, true)

	res := b.search(t, req.ID)
	if len(res.Outcomes) != 1 || res.Outcomes[0].ToChoose != 2 || len(res.Outcomes[0].Picks) != 0 || !res.Searched {
		t.Errorf("result = %+v", res)
	}
	if it := b.item(t, req.ID, 0, 0); it.State != store.StateNotFound || it.Note != "2 release trovate, 2 adatte: scegline una" {
		t.Errorf("item = %+v", it)
	}
	if r := b.searchItem(t, req.ID, 0, 0); r.Status != ItemNotFound || r.ToChoose != 2 {
		t.Errorf("by the scheduler = %+v", r)
	}
	b.wantToChoose(t, req.ID, map[ItemKey]int{{}: 2})
	b.wantSent(t)

	if _, err := b.chooseBy(ByProgram, req.ID, 0, 0, second); !errors.Is(err, ErrChoiceByHand) {
		t.Errorf("the program was not refused: %v", err)
	}
	b.wantSent(t)
	if g := b.choose(t, req.ID, 0, 0, second); g.Method != MethodManual {
		t.Errorf("grab = %+v", g)
	}
	b.wantSent(t, second)
	b.wantToChoose(t, req.ID, map[ItemKey]int{})
}

// The same movie, automatic: the best one goes by itself.
func TestAutomaticMovieIsSentAsAlways(t *testing.T) {
	t.Parallel()
	b := newHandBench(t)
	best := b.offer(handMovieA, 6)
	b.offer(handMovieB, 9)
	req := b.movie(t, false)
	b.search(t, req.ID)
	b.wantSent(t, best)
	b.wantToChoose(t, req.ID, map[ItemKey]int{})
}

// A blocked download of a title by hand stays, however many searches find
// another, and its note says that another can be chosen; back to the program,
// the next round replaces it.
func TestByHandBlockedStaysUntilThePersonChooses(t *testing.T) {
	t.Parallel()
	b := newHandBench(t)
	first := b.offer(handMovieA, 6)
	second := b.offer(handMovieB, 9)
	req := b.movie(t, true)
	b.search(t, req.ID)
	b.choose(t, req.ID, 0, 0, first)
	b.block(t, first)

	b.round(t)
	g := b.grab(t, req.ID, first)
	if g.State != store.GrabStalled || !strings.HasPrefix(g.Note, "bloccato: ") || !strings.HasSuffix(g.Note, byHandAltWhy) {
		t.Fatalf("grab = %+v", g)
	}
	res, err := b.svc.RefreshBlocked(context.Background(), req.ID, g.ID)
	if err != nil || !res.ByHand || res.ToChoose != 1 || res.Check != nil || res.Note != byHandAltWhy {
		t.Errorf("refresh = %+v, %v", res, err)
	}
	b.round(t)
	b.wantSent(t, first)

	b.set(t, req.ID, false)
	b.round(t)
	if g := b.grab(t, req.ID, second); g.State != store.GrabDownloading {
		t.Errorf("not replaced by the program: %+v", g)
	}
}

const handPack = "Serie.Finta.S01.ITA.1080p.WEB-DL.x264-"

// A blocked pack of a title by hand is neither counted nor held, and one whose
// torrent is gone is not discarded, however many searches are made (D42 is for
// the packs of the program).
func TestByHandBlockedPackIsNeverCounted(t *testing.T) {
	t.Parallel()
	for name, gone := range map[string]bool{"blocked": false, "gone": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b := newHandBench(t)
			b.tmdb.seasons[1] = season(1, 3, "2025-01-01")
			pack := b.offer(handPack+"AAA", 6)
			req := b.show(t, true, 1)
			b.search(t, req.ID)
			b.wantToChoose(t, req.ID, map[ItemKey]int{{Season: 1}: 1})
			b.choose(t, req.ID, 1, 0, pack)
			b.block(t, pack)
			if gone {
				b.client.Lock()
				b.client.Entries = nil
				b.client.Unlock()
			}
			b.round(t)
			want := b.grab(t, req.ID, pack)
			for range NoAltSearchesLimit + 1 {
				res, err := b.svc.RefreshBlocked(context.Background(), req.ID, want.ID)
				if err != nil || !res.ByHand || res.Held || res.Discarded || res.NoAltSearches != 0 {
					t.Fatalf("refresh = %+v, %v", res, err)
				}
			}
			g := b.grab(t, req.ID, pack)
			if g.State != want.State || g.NoAltSearches != 0 || b.item(t, req.ID, 1, 0).State != store.StateSent {
				t.Errorf("grab %+v, was %+v; season %+v", g, want, b.item(t, req.ID, 1, 0))
			}
			if out, _ := b.st.Discarded(context.Background(), req.ID); len(out) != 0 {
				t.Errorf("discarded %v", out)
			}
		})
	}
}

// The files of a blocked download of a title by hand on another torrent's
// (conflict): the torrent stays, where the program takes away its own.
func TestByHandConflictStays(t *testing.T) {
	t.Parallel()
	b := newHandBench(t)
	first := b.offer(handMovieA, 6)
	req := b.movie(t, true)
	b.search(t, req.ID)
	b.choose(t, req.ID, 0, 0, first)
	b.torrent(t, first, func(tr *download.Torrent) { tr.Conflict = true })
	b.round(t)
	b.wantSent(t, first)
	if g := b.grab(t, req.ID, first); g.State != store.GrabStalled || !strings.Contains(g.Note, conflictNote) || !strings.HasSuffix(g.Note, byHandAltWhy) {
		t.Errorf("grab = %+v", g)
	}
}

// A season whose episodes are to choose says so, not that nothing was found; back
// to automatic, no note asks to choose any more, and what waited is due at once.
func TestByHandBackToAutomaticForgetsWhatToChoose(t *testing.T) {
	t.Parallel()
	b := newHandBench(t)
	b.tmdb.seasons[1] = season(1, 3, "2025-05-20") // two out of three: no pack is searched
	e1 := b.offer("Serie.Finta.S01E01.ITA.1080p.WEB-DL.x264-AAA", 2)
	req := b.show(t, true, 1)
	ctx := context.Background()
	b.search(t, req.ID)
	b.wantSent(t)
	b.wantToChoose(t, req.ID, map[ItemKey]int{{1, 1}: 1})
	if it := b.item(t, req.ID, 1, 0); it.Note != "1 puntata da scegliere, 0 di 3 inviate" || it.State != store.StateNotFound {
		t.Errorf("season = %+v", it)
	}
	if it := b.item(t, req.ID, 1, 1); !strings.HasSuffix(it.Note, "scegline una") {
		t.Errorf("episode = %+v", it)
	}
	empty := b.item(t, req.ID, 1, 2)

	later := b.clock.Add(20 * time.Hour)
	if err := b.st.SaveSchedule(ctx, store.Schedule{RequestID: req.ID, Season: 1, Episode: 1, NextAt: later, State: store.ScheduleActive, LastResult: ResultToChoose}); err != nil {
		t.Fatal(err)
	}
	b.set(t, req.ID, false)
	b.wantToChoose(t, req.ID, map[ItemKey]int{})
	for _, ep := range []int{0, 1} {
		if it := b.item(t, req.ID, 1, ep); it.Note != backToProgramNote {
			t.Errorf("note of %d = %q", ep, it.Note)
		}
	}
	if it := b.item(t, req.ID, 1, 2); it.Note != empty.Note {
		t.Errorf("the note of an episode with nothing to choose changed: %q", it.Note)
	}
	if row, err := b.st.Schedule(ctx, req.ID, 1, 1); err != nil || !row.NextAt.Equal(b.clock) || row.LastResult != "" {
		t.Errorf("row = %+v, %v", row, err)
	}
	b.searchItem(t, req.ID, 1, 1)
	b.wantSent(t, e1)
}

// The choice changed while the indexers answer counts at once, both ways: the
// lock is let go meanwhile, so the page does not wait for the search.
func TestChoiceChangedDuringTheSearch(t *testing.T) {
	t.Parallel()
	for name, byHand := range map[string]bool{"to the person": true, "to the program": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b := newHandBench(t)
			a := b.offer(handMovieA, 6)
			req := b.movie(t, !byHand)
			b.ix.search = func(indexer.Query) []indexer.Release {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if _, err := b.svc.SetByHand(ctx, req.ID, byHand); err != nil {
					t.Errorf("the choice waited for the search: %v", err)
				}
				return []indexer.Release{a}
			}
			b.search(t, req.ID)
			if byHand {
				b.wantSent(t)
				b.wantToChoose(t, req.ID, map[ItemKey]int{{}: 1})
				return
			}
			b.wantSent(t, a)
		})
	}
}
