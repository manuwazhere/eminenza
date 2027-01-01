package requests

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/store"
)

// The empty season 0 saved as the mark «specials read, none» weighs nothing:
// not on the completion of the request, not on the plans of deletion.
func TestEmptySeasonZeroMarkWeighsNothing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	mark := func(t *testing.T, st *store.Store, id int64) {
		t.Helper()
		if err := st.ReplaceSeason(ctx, id, 0, time.Time{}, nil, time.Now()); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("completion", func(t *testing.T) {
		for _, state := range []store.GrabState{store.GrabStalled, store.GrabHeld} {
			e := newEnv(t)
			r := doneShow(t, e.st)
			if _, err := e.st.AddGrab(ctx, store.Grab{RequestID: r.ID, Season: 1, ReleaseID: "pack", InfoHash: hash('a'), Title: showPack, Method: "torrent", State: state}); err != nil {
				t.Fatal(err)
			}
			before, err := Done(ctx, e.st, r)
			if err != nil {
				t.Fatal(err)
			}
			mark(t, e.st, r.ID)
			after, err := Done(ctx, e.st, r)
			if err != nil || after != before {
				t.Errorf("%s pack: Done = %v, %v with the mark, %v without", state, after, err, before)
			}
		}
	})

	t.Run("deletion plans", func(t *testing.T) {
		e := newSeasonEnv(t, specialTorrents()...)
		e.file(t, e.grab(t, 1, 0, hash('a')), 1)
		e.grab(t, 2, 0, hash('d'))
		planOf := func(season int) (DeletePlan, error) {
			if season == 0 {
				return e.d.Plan(ctx, e.show.ID, DeleteAll)
			}
			return e.d.PlanSeason(ctx, e.show.ID, season, DeleteAll)
		}
		type shape struct {
			Torrents, Library, Leftovers int
			AskFollow                    bool
		}
		of := func(p DeletePlan) shape {
			return shape{len(p.Torrents), len(p.Library), len(p.Leftovers), p.AskFollow}
		}
		before := map[int]shape{}
		for _, n := range []int{0, 1, 2} {
			p, err := planOf(n)
			if err != nil {
				t.Fatalf("plan %d: %v", n, err)
			}
			before[n] = of(p)
		}
		mark(t, e.st, e.show.ID)
		for _, n := range []int{0, 1, 2} {
			p, err := planOf(n)
			if err != nil {
				t.Fatalf("plan %d with the mark: %v", n, err)
			}
			if !reflect.DeepEqual(of(p), before[n]) {
				t.Errorf("plan %d = %+v with the mark, %+v without", n, of(p), before[n])
			}
			for _, tp := range p.Torrents {
				if strings.Contains(tp.Name+tp.Title, "S00") {
					t.Errorf("plan %d lists a special: %+v", n, tp)
				}
			}
		}
		// Season 0 is still refused as such, and only for itself.
		if _, err := e.d.PlanSeason(ctx, e.show.ID, 0, DeleteAll); !errors.Is(err, ErrSeasonZero) {
			t.Errorf("season 0 = %v, want ErrSeasonZero", err)
		}
	})
}
