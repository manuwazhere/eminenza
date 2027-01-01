package requests

import (
	"context"
	"errors"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
)

// A film and a show, by hand or automatic, the choice changed at any moment:
// whatever happens, every torrent sent for a title that is by hand in that
// moment was asked for by the person. Few stories by default (the race detector makes
// them slow); BYHAND_SEEDS=300 runs that many.
func TestByHandRandomNothingSentByTheProgram(t *testing.T) {
	t.Parallel()
	program, person, seeds := 0, 0, 12
	if v := os.Getenv("BYHAND_SEEDS"); v != "" {
		var err error
		if seeds, err = strconv.Atoi(v); err != nil {
			t.Fatal(err)
		}
	}
	for seed := range uint64(seeds) {
		rnd := rand.New(rand.NewPCG(684, seed))
		b := newHandBench(t)
		b.svc.SendMaxAge = 6 * time.Hour
		b.tmdb.seasons[1] = season(1, 4, []string{dayOver, dayOnAir}[rnd.IntN(2)])
		all := []indexer.Release{b.offer(handMovieA, 6), b.offer(handMovieB, 9), b.offer(movieC, 5), b.offer(handEp1+"A", 2), b.offer(handEp1+"B", 2),
			b.offer(handEp2+"A", 2), b.offerFiles(handPack+"A", 6, 1, 4), b.offerFiles(handPack+"BIG", 90, 1, 4), b.offerFiles("Serie.Finta.S01E03-E04.ITA.1080p.WEB-DL.x264-C", 4, 3, 4)}
		film, show := b.movie(t, rnd.IntN(2) == 0), b.show(t, rnd.IntN(2) == 0, 1)
		asked := false
		b.client.During = func(op string) {
			if op != "add" {
				return
			}
			if asked {
				person++
				return
			}
			program++
			id := sending(b, film, show)
			if req, err := b.st.Request(ctx, id); err != nil || req.ByHand {
				t.Errorf("seed %d: the program sends for request %d, by hand: %v, %v", seed, id, req.ByHand, err)
			}
		}
		toggle := func() {
			req := []store.Request{film, show}[rnd.IntN(2)]
			if _, err := b.svc.SetByHand(ctx, req.ID, rnd.IntN(3) > 0); err != nil {
				t.Fatal(err)
			}
		}
		b.svc.Indexer = &hookIndexer{Indexer: b.ix, file: func(context.Context, indexer.Release) error {
			if rnd.IntN(4) == 0 {
				toggle()
			}
			return nil
		}}
		for range 30 {
			b.clock = b.clock.Add(time.Duration(rnd.IntN(30)) * time.Hour)
			b.offers = slices.DeleteFunc(slices.Clone(all), func(indexer.Release) bool { return rnd.IntN(3) == 0 })
			b.client.AddErr = nil
			if rnd.IntN(5) == 0 {
				b.client.AddErr = errors.New("down")
			}
			req, s, e := film, 0, 0
			if rnd.IntN(2) == 0 {
				req, s, e = show, 1, rnd.IntN(5)
			}
			// What a step gives is not looked at: many cannot be done now.
			switch rnd.IntN(9) {
			case 0:
				_, _ = b.svc.Process(ctx, req.ID, false)
			case 1:
				_, _ = b.svc.ProcessItem(ctx, req.ID, s, e, false)
			case 2:
				_, _ = b.svc.ResearchItem(ctx, req.ID, s, e)
			case 3:
				_, _ = b.svc.SendOverLimitPack(ctx, show.ID, 1)
			case 4, 5:
				_, _ = b.svc.Check(ctx, false)
			case 6:
				toggle()
			case 7:
				if found, _ := b.st.Found(ctx, req.ID, s, e); len(found) > 0 {
					f := found[rnd.IntN(len(found))]
					asked = true
					if plan, err := b.svc.PlanChoose(ctx, ChooseRequest{By: ByPerson, RequestID: req.ID, Season: s, Episode: e, ReleaseID: f.ReleaseID, Override: true, Replace: true}); err == nil {
						_, _ = b.svc.Adopt(ctx, plan)
					}
					asked = false
				}
			case 8:
				b.client.Lock()
				if n := len(b.client.Entries); n > 0 {
					tr := &b.client.Entries[rnd.IntN(n)].Torrent
					switch rnd.IntN(3) {
					case 0:
						tr.State, tr.Availability, tr.Progress = download.StateStalled, 0.2, 0.3
					case 1:
						tr.State, tr.Conflict = download.StateError, true
					case 2:
						tr.State, tr.Invalid = download.StateError, true
					}
				}
				b.client.Unlock()
				if gs, _ := b.st.Grabs(ctx, req.ID); len(gs) > 0 {
					_, _ = b.svc.RefreshBlocked(ctx, req.ID, gs[len(gs)-1].ID)
				}
			}
		}
	}
	t.Logf("sent: %d by the program, %d by the person", program, person)
	if program < seeds || person < seeds/3 {
		t.Errorf("sent %d by the program and %d by the person: it proves little", program, person)
	}
}

// sending is the request of the torrent that is going: its grab is reserved.
func sending(b *handBench, film, show store.Request) int64 {
	gs, _ := b.st.ReservedGrabs(ctx)
	if len(gs) > 0 && strings.HasPrefix(gs[len(gs)-1].Title, "Serie") {
		return show.ID
	}
	return film.ID
}

// After a restart what was to choose still is, nothing goes, and a person can
// choose from the same list; back to automatic, the program does.
func TestByHandAfterARestart(t *testing.T) {
	t.Parallel()
	for _, back := range []bool{false, true} {
		b := newHandBench(t)
		a := b.offer(handMovieA, 6)
		req := b.movie(t, true)
		b.search(t, req.ID)
		if err := b.st.Close(); err != nil {
			t.Fatal(err)
		}
		st, err := store.Open(b.path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { st.Close() })
		b.st, b.svc.Store = st, st
		b.svc = b.again()
		b.wantToChoose(t, req.ID, map[ItemKey]int{{}: 1})
		b.round(t)
		b.searchItem(t, req.ID, 0, 0)
		b.wantSent(t)
		if back {
			b.set(t, req.ID, false)
			b.searchItem(t, req.ID, 0, 0)
		} else {
			b.choose(t, req.ID, 0, 0, a)
		}
		b.wantSent(t, a)
	}
}

// «Prendi la serie completa» from a failed import: of the person only.
func TestByHandSeriesOfAFailedImportIsOfThePerson(t *testing.T) {
	t.Parallel()
	for _, by := range []Chooser{ByProgram, ByPerson} {
		e, _, _, g := duckSeriesEnv(t)
		plan, err := e.svc.PlanFailed(ctx, e.req.ID, g.ID, FailedSeries)
		if err != nil {
			t.Fatal(err)
		}
		plan.By = by
		setHand(t, e.st, e.req.ID)
		if _, err := e.svc.DoFailed(ctx, plan); errors.Is(err, ErrChoiceByHand) != (by == ByProgram) || by == ByPerson && err != nil {
			t.Errorf("by %d: %v", by, err)
		}
	}
}
