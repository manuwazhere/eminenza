package requests

import (
	"errors"
	"slices"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download/downloadtest"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
)

// A pack chosen by hand over two episodes of the library, and without them, vanishes, and one of them is
// chosen again: the note of the other says to cancel the choice of the pack, which was
// refused for the one that is settled (message 599, the seed 928 of the random seasons).
func TestThePackIsCancelledWithAnEpisodeSettledMeanwhile(t *testing.T) {
	t.Parallel()
	for _, both := range []bool{false, true} {
		w := newNamedWorld(t, 4, 4)
		w.watched(t)
		w.thereAs(t, 1, 1, "720p", "A1", MethodManual)
		w.thereAs(t, 2, 2, "720p", "A2", MethodManual)
		one, two := w.grabOf(t, "A1"), w.grabOf(t, "A2")
		if _, ok := w.linked(t, "Serie.Finta.S01.1080p.WEB-DL.x264.ITA-P", namedWithExt(".mkv", 3, 4)); !ok {
			t.Fatal("the pack was not linked")
		}
		pack := w.grabOf(t, "P")
		w.known(t, true) // it has neither of the two
		w.check(t)
		w.qbt.Entries = slices.DeleteFunc(w.qbt.Entries, func(x downloadtest.Entry) bool { return x.Hash == pack.InfoHash })
		w.check(t)
		w.check(t)
		again := []indexer.Release{w.put(t, "Serie.Finta.S01E02.1080p.WEB-DL.x264.ITA-B", namedWithExt(".mp4", 2), false)}
		if both {
			again = append(again, w.put(t, "Serie.Finta.S01E01.1080p.WEB-DL.x264.ITA-B", namedWithExt(".mp4", 1), false))
		}
		for i, r := range again {
			w.takeHand(t, r, 2-i)
		}
		w.arrive(t)
		w.check(t)
		if g := w.grabNow(t, two.ID); g.RemovePending || w.has(g.InfoHash) {
			t.Fatalf("the episode chosen again is not settled: %+v", g)
		}
		id := pack.ID
		plan, err := w.svc.PlanCancel(ctx, w.req.ID, id)
		if both { // nothing to bring back
			if err == nil || !IsUserError(err) {
				t.Errorf("both settled: %+v, %v", plan.Olds, err)
			}
			continue
		}
		if g := w.grabNow(t, one.ID); g.Note != replaceWaitingNote || !g.RemovePending {
			t.Fatalf("the other one does not wait: %+v", g)
		}
		if err != nil || len(plan.Olds) != 1 || plan.Olds[0].Grab.ID != one.ID || plan.Olds[0].How != CancelOldImported {
			t.Fatalf("plan = %+v, %v", plan.Olds, err)
		}
		if _, err := w.svc.CancelReplacement(ctx, w.req.ID, id, plan); err != nil {
			t.Fatal(err)
		}
		w.check(t)
		if g := w.grabNow(t, one.ID); g.State != store.GrabImported || g.RemovePending || !w.has(g.InfoHash) {
			t.Errorf("the old one is not back: %+v", g)
		}
		w.library(t, w.grabNow(t, one.ID), w.sentAs(t, again[0]))
		if _, err := w.svc.PlanCancel(ctx, w.req.ID, id); !errors.Is(err, ErrCancelNothing) {
			t.Errorf("cancelled twice: %v", err)
		}
	}
}
