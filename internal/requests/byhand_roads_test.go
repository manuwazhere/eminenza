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
	"github.com/manuwazhere/eminenza/internal/schedule"
	"github.com/manuwazhere/eminenza/internal/store"
)

// A road is a way the program has to send a release that it chose itself
// (message 684). set prepares it and gives what makes the program take it.
type road struct {
	name string
	set  func(t *testing.T, b *handBench, byHand bool) (id int64, take func())
	// extra are the checks of a title by hand, after.
	extra func(t *testing.T, b *handBench, id int64)
}

const (
	handEp1  = "Serie.Finta.S01E01.ITA.1080p.WEB-DL.x264-"
	handEp2  = "Serie.Finta.S01E02.ITA.1080p.WEB-DL.x264-"
	handEp3  = "Serie.Finta.S01E03.ITA.1080p.WEB-DL.x264-"
	dayOver  = "2025-01-01" // the season is over
	dayOnAir = "2025-05-20" // two episodes out
)

// offerFiles is offer for a torrent with the files of the episodes.
func (b *handBench) offerFiles(title string, gib float64, first, last int) indexer.Release {
	var files []string
	for e := first; e <= last; e++ {
		files = append(files, fmt.Sprintf("Serie.Finta.S01E%02d.mkv", e))
	}
	data := torrentWith(title, files)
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

// handItem is a road that is one search of an item.
func handItem(season, episode int, offer func(b *handBench)) func(*testing.T, *handBench, bool) (int64, func()) {
	return func(t *testing.T, b *handBench, byHand bool) (int64, func()) {
		offer(b)
		if season == 0 {
			req := b.movie(t, byHand)
			return req.ID, func() { b.searchItem(t, req.ID, 0, 0) }
		}
		req := b.show(t, byHand, season)
		return req.ID, func() { b.searchItem(t, req.ID, season, episode) }
	}
}

// handAll is a road that is «Cerca ora» on the whole title.
func handAll(show bool, offer func(b *handBench)) func(*testing.T, *handBench, bool) (int64, func()) {
	return func(t *testing.T, b *handBench, byHand bool) (int64, func()) {
		offer(b)
		req := store.Request{}
		if show {
			req = b.show(t, byHand, 1)
		} else {
			req = b.movie(t, byHand)
		}
		return req.ID, func() { b.search(t, req.ID) }
	}
}

// handResearch is «Rifai la ricerca» of an item.
func handResearch(season, episode int, offer func(b *handBench)) func(*testing.T, *handBench, bool) (int64, func()) {
	return func(t *testing.T, b *handBench, byHand bool) (int64, func()) {
		id, _ := handAll(season > 0, offer)(t, b, byHand)
		offers := b.offers
		b.offers = nil
		b.search(t, id) // nothing found: the items are there
		b.offers = offers
		return id, func() {
			if _, err := b.svc.ResearchItem(context.Background(), id, season, episode); err != nil {
				t.Error(err)
			}
		}
	}
}

func over(b *handBench)  { b.tmdb.seasons[1] = season(1, 3, dayOver) }
func onAir(b *handBench) { b.tmdb.seasons[1] = season(1, 3, dayOnAir) }

// handFirst is a movie whose download the person chose, then blocked as spoil
// says, with another release that fits. In both cases the grab is the same.
func handFirst(spoil func(t *testing.T, b *handBench, first indexer.Release), take func(t *testing.T, b *handBench, g store.Grab)) func(*testing.T, *handBench, bool) (int64, func()) {
	return func(t *testing.T, b *handBench, byHand bool) (int64, func()) {
		first := b.offer(handMovieA, 6)
		b.offer(handMovieB, 9)
		req := b.movie(t, true)
		b.search(t, req.ID)
		g := b.choose(t, req.ID, 0, 0, first)
		b.set(t, req.ID, byHand)
		spoil(t, b, first)
		return req.ID, func() { take(t, b, g) }
	}
}

// handRefresh is the new search of a download that does not go on, which finds
// another release for the first time.
func handRefresh(spoil func(t *testing.T, b *handBench, first indexer.Release)) func(*testing.T, *handBench, bool) (int64, func()) {
	return func(t *testing.T, b *handBench, byHand bool) (int64, func()) {
		first := b.offer(handMovieA, 6)
		req := b.movie(t, true)
		b.search(t, req.ID)
		g := b.choose(t, req.ID, 0, 0, first)
		spoil(t, b, first)
		b.round(t)
		b.round(t)
		b.offer(handMovieB, 9)
		b.set(t, req.ID, byHand)
		return req.ID, func() {
			if _, err := b.svc.RefreshBlocked(context.Background(), req.ID, g.ID); err != nil {
				t.Error(err)
			}
		}
	}
}

// handRound is a round of the monitor for a road, twice.
func handRound(t *testing.T, b *handBench, _ store.Grab) { b.round(t); b.round(t) }

// firstStays checks that the blocked download of the person is where it was,
// blocked, with the note that says what can be done.
func firstStays(t *testing.T, b *handBench, id int64) {
	t.Helper()
	grabs, err := b.st.Grabs(context.Background(), id)
	if err != nil || len(grabs) != 1 {
		t.Fatalf("grabs = %+v, %v", grabs, err)
	}
	if g := grabs[0]; g.State != store.GrabStalled || !strings.HasSuffix(g.Note, byHandAltWhy) || g.RemovePending {
		t.Errorf("the download of the person = %+v", g)
	}
	if it := b.item(t, id, 0, 0); it.State != store.StateSent {
		t.Errorf("item = %+v", it)
	}
}

// refusedRow is the row of an item whose send was refused.
func (b *handBench) refusedRow(t *testing.T, id int64, season, episode int) {
	t.Helper()
	found, err := b.st.Found(context.Background(), id, season, episode)
	if err != nil || len(found) == 0 {
		t.Fatalf("no saved list: %v", err)
	}
	b.clock = found[0].FoundAt // the store has the clock of the system
	if err := b.st.SaveSchedule(context.Background(), store.Schedule{RequestID: id, Season: season, Episode: episode, AirAt: b.clock.AddDate(-1, 0, 0),
		AnchorAt: b.clock.AddDate(0, 0, -1), LastAt: b.clock, NextAt: b.clock, Failures: 1, State: store.ScheduleActive, LastResult: "refused"}); err != nil {
		t.Fatal(err)
	}
}

func roads() []road {
	return []road{
		{name: "movie, Cerca ora", set: handAll(false, func(b *handBench) { b.offer(handMovieA, 6) })},
		{name: "movie, scheduler", set: handItem(0, 0, func(b *handBench) { b.offer(handMovieA, 6) })},
		{name: "movie, research", set: handResearch(0, 0, func(b *handBench) { b.offer(handMovieA, 6) })},
		{name: "episode, scheduler", set: handItem(1, 1, func(b *handBench) { onAir(b); b.offer(handEp1+"A", 2) })},
		{name: "episode, research", set: handResearch(1, 1, func(b *handBench) { onAir(b); b.offer(handEp1+"A", 2) })},
		{name: "season on the air, Cerca ora", set: handAll(true, func(b *handBench) { onAir(b); b.offer(handEp1+"A", 2); b.offer(handEp2+"A", 2) })},
		{name: "season over with no pack, Cerca ora", set: handAll(true, func(b *handBench) { over(b); b.offer(handEp1+"A", 2); b.offer(handEp3+"A", 2) })},
		{name: "pack, scheduler", set: handItem(1, 0, func(b *handBench) { over(b); b.offerFiles(handPack+"A", 6, 1, 3) })},
		{name: "pack, Cerca ora", set: handAll(true, func(b *handBench) { over(b); b.offerFiles(handPack+"A", 6, 1, 3); b.offer(handEp1+"A", 2) }),
			extra: func(t *testing.T, b *handBench, id int64) {
				if n := len(b.ix.queries); n != 1 {
					t.Errorf("%d searches, want the one of the pack: there is one to choose", n)
				}
			}},
		{name: "pack, research", set: handResearch(1, 0, func(b *handBench) { over(b); b.offerFiles(handPack+"A", 6, 1, 3) })},
		{name: "last choice, a pack over the limit, Cerca ora", set: handAll(true, func(b *handBench) { over(b); b.offerFiles(handPack+"BIG", 60, 1, 3) })},
		{name: "last choice, SendOverLimitPack", set: func(t *testing.T, b *handBench, byHand bool) (int64, func()) {
			over(b)
			b.offerFiles(handPack+"BIG", 60, 1, 3)
			req := b.show(t, byHand, 1)
			b.searchItem(t, req.ID, 1, 0)
			return req.ID, func() {
				if _, err := b.svc.SendOverLimitPack(context.Background(), req.ID, 1); err != nil { // refused, it says what there is to choose
					t.Errorf("SendOverLimitPack: %v", err)
				}
			}
		}},
		{name: "episodes missing, a release over the limit", set: func(t *testing.T, b *handBench, byHand bool) (int64, func()) {
			b.tmdb.seasons[1] = season(1, 6, dayOver)
			b.svc.Bands = func(string) schedule.Policy {
				return schedule.Policy{Fast: 6 * time.Hour, FastFor: 72 * time.Hour, DailyFor: 14 * 24 * time.Hour}
			}
			b.ix.statuses = []indexer.Status{{Indexer: "fake", Planned: 1, Done: 1}}
			b.offerFiles("Serie.Finta.S01E01.ITA.720p.WEB-DL.x264-A", 1, 1, 1)
			req := b.show(t, false, 1) // the first episode is of the program
			b.search(t, req.ID)
			b.set(t, req.ID, byHand)
			b.offerFiles(handPack+"BIG", 60, 1, 6)
			return req.ID, func() { b.search(t, req.ID) }
		}},
		{name: "refused send again, a movie", set: func(t *testing.T, b *handBench, byHand bool) (int64, func()) {
			b.svc.SendMaxAge = 6 * time.Hour
			b.offer(handMovieA, 6)
			b.client.AddErr = errors.New("down")
			req := b.movie(t, false) // the program chose when it was automatic
			b.searchItem(t, req.ID, 0, 0)
			if it := b.item(t, req.ID, 0, 0); it.State != store.StateChosen {
				t.Fatalf("setup: %+v", it)
			}
			b.client.AddErr = nil
			b.refusedRow(t, req.ID, 0, 0)
			b.set(t, req.ID, byHand)
			return req.ID, func() { b.searchItem(t, req.ID, 0, 0) }
		}, extra: func(t *testing.T, b *handBench, id int64) {
			b.wantToChoose(t, id, map[ItemKey]int{{}: 1})
			if it := b.item(t, id, 0, 0); it.State == store.StateChosen || !strings.HasSuffix(it.Note, chooseOne) {
				t.Errorf("item = %+v", it)
			}
		}},
		{name: "refused send again, a pack", set: func(t *testing.T, b *handBench, byHand bool) (int64, func()) {
			b.svc.SendMaxAge = 6 * time.Hour
			over(b)
			b.offerFiles(handPack+"A", 6, 1, 3)
			b.client.AddErr = errors.New("down")
			req := b.show(t, false, 1)
			b.searchItem(t, req.ID, 1, 0)
			b.client.AddErr = nil
			b.refusedRow(t, req.ID, 1, 0)
			b.set(t, req.ID, byHand)
			return req.ID, func() { b.searchItem(t, req.ID, 1, 0) }
		}},
		{name: "blocked, the round", set: handFirst(func(t *testing.T, b *handBench, r indexer.Release) { b.block(t, r) }, handRound), extra: firstStays},
		{name: "blocked, its new search", set: handRefresh(func(t *testing.T, b *handBench, r indexer.Release) { b.block(t, r) }), extra: firstStays},
		{name: "invalid", set: handFirst(func(t *testing.T, b *handBench, r indexer.Release) {
			b.torrent(t, r, func(tr *download.Torrent) { tr.State, tr.Invalid = download.StateError, true })
		}, handRound), extra: firstStays},
		{name: "conflict", set: handFirst(func(t *testing.T, b *handBench, r indexer.Release) {
			b.torrent(t, r, func(tr *download.Torrent) { tr.State, tr.Conflict = download.StateError, true })
		}, handRound), extra: firstStays},
		{name: "the program confirms a choice", set: func(t *testing.T, b *handBench, byHand bool) (int64, func()) {
			r := b.offer(handMovieA, 6)
			req := b.movie(t, true)
			b.search(t, req.ID)
			b.set(t, req.ID, byHand)
			return req.ID, func() {
				if _, err := b.chooseBy(ByProgram, req.ID, 0, 0, r); byHand != errors.Is(err, ErrChoiceByHand) {
					t.Errorf("Adopt of the program: %v", err)
				}
			}
		}},
	}
}

// By every road the program sends its choice for an automatic title, and with
// the same setting nothing for a title by hand: nothing sent, nothing removed.
func TestByHandNoRoadOfTheProgramSends(t *testing.T) {
	t.Parallel()
	for _, r := range roads() {
		for _, byHand := range []bool{false, true} {
			t.Run(r.name+map[bool]string{false: "/automatic", true: "/by hand"}[byHand], func(t *testing.T) {
				t.Parallel()
				b := newHandBench(t)
				id, take := r.set(t, b, byHand)
				b.client.Lock()
				before, there := len(b.client.Added), slices.Clone(b.client.Entries)
				b.client.Unlock()
				if len(b.client.Deletes) > 0 {
					t.Fatalf("setup removed %v", b.client.Deletes)
				}
				b.ix.queries = nil
				take()
				b.client.Lock()
				sent, same := len(b.client.Added)-before, slices.EqualFunc(b.client.Entries, there, func(x, y downloadtest.Entry) bool { return x.Hash == y.Hash })
				b.client.Unlock()
				if !byHand {
					if sent == 0 {
						its, _ := b.st.Items(context.Background(), id)
						grabs, _ := b.st.Grabs(context.Background(), id)
						t.Errorf("automatic: nothing was sent, so the other half proves nothing: %+v, %+v", its, grabs)
					}
					return
				}
				if sent != 0 || !same || len(b.client.Deletes) != 0 {
					t.Errorf("by hand: %d sent, torrents as before %v, removed %v", sent, same, b.client.Deletes)
				}
				if reserved, err := b.st.ReservedGrabs(context.Background()); err != nil || len(reserved) != 0 {
					t.Errorf("reserved grabs left: %+v, %v", reserved, err)
				}
				if d, _ := b.st.Discarded(context.Background(), id); len(d) != 0 && r.name != "invalid" {
					t.Errorf("discarded: %v", d)
				}
				if r.extra != nil {
					r.extra(t, b, id)
				}
			})
		}
	}
}

// The choice changed while the file of the release is fetched, with no lock:
// what the program had chosen does not go any more, and what blocked stays.
func TestChoiceChangedWhileTheFileIsFetched(t *testing.T) {
	t.Parallel()
	for _, r := range roads() {
		if strings.Contains(r.name, "confirms") {
			continue // its file is had before the confirmation
		}
		t.Run(r.name, func(t *testing.T) {
			t.Parallel()
			b := newHandBench(t)
			id, take := r.set(t, b, false)
			before := len(b.client.Added)
			files := 0
			b.svc.Indexer = &hookIndexer{Indexer: b.ix, file: func(context.Context, indexer.Release) error {
				if files++; files > 1 {
					return nil
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				_, err := b.svc.SetByHand(ctx, id, true)
				if err != nil {
					t.Errorf("the choice waited for the file: %v", err)
				}
				return nil
			}}
			take()
			if files == 0 {
				t.Fatal("no file was fetched: nothing is proved")
			}
			if n := len(b.client.Added) - before; n != 0 || len(b.client.Deletes) != 0 {
				t.Errorf("%d sent, removed %v", n, b.client.Deletes)
			}
			if reserved, err := b.st.ReservedGrabs(context.Background()); err != nil || len(reserved) != 0 {
				t.Errorf("reserved grabs left: %+v, %v", reserved, err)
			}
		})
	}
}

// Back to the program while the file is fetched, which can only be a file the
// person asked for: it goes, once.
func TestChoiceBackToTheProgramWhileTheFileOfThePersonIsFetched(t *testing.T) {
	t.Parallel()
	b := newHandBench(t)
	b.offer(handMovieA, 6)
	second := b.offer(handMovieB, 9)
	req := b.movie(t, true)
	b.search(t, req.ID)
	b.svc.Indexer = &hookIndexer{Indexer: b.ix, file: func(context.Context, indexer.Release) error {
		_, err := b.svc.SetByHand(context.Background(), req.ID, false)
		return err
	}}
	b.choose(t, req.ID, 0, 0, second)
	b.round(t)
	b.wantSent(t, second)
}
