package scheduler

import (
	"context"
	"testing"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// With 1080p as the most for the shows, season 2 of which the site has only a
// 2160p pack stays to search; the release is on the list, refused, and by hand it
// is taken anyway (message 593, 1). A 2160p one already in the library is still
// there after a 1080p pack comes, and one downloading is imported.
func TestAboveTheMaximumOnlyByHand(t *testing.T) {
	t.Parallel()
	files := []fileSim{{"Serie.Finta.S01E01.mkv", []int{1}, 1}, {"Serie.Finta.S01E02.mkv", []int{2}, 1}, {"Serie.Finta.S01E03.mkv", []int{3}, 1}}
	w := newWorldSim(t, 3, 3, false)
	most := 1080
	w.svc.MaxResolution = func(context.Context, bool) (int, error) { return most, nil }
	big := w.offer("Serie.Finta.S01.2160p.WEB-DL.x265.ITA-BIG", files)
	w.hours(8)
	if n := len(w.grabs()); n != 0 {
		t.Fatalf("%d downloads taken above the maximum", n)
	}
	found, err := requests.FoundWithOwn(ctx, w.st, w.req.ID, 1, 0)
	if err != nil || len(found) != 1 || found[0].Status != store.FoundRejected || found[0].ReasonCode != "over_max" {
		t.Fatalf("list %+v, %v", found, err)
	}
	cr := requests.ChooseRequest{RequestID: w.req.ID, Season: 1, ReleaseID: found[0].ReleaseID, Replace: true}
	if _, err := w.svc.PlanChoose(ctx, cr); err == nil {
		t.Error("taken with no «Accetta comunque»")
	}
	cr.Override = true
	plan, err := w.svc.PlanChoose(ctx, cr)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Adopt(ctx, plan); err != nil {
		t.Fatal(err)
	}
	w.offer("Serie.Finta.S01.1080p.WEB-DL.x265.ITA-SMALL", files)
	w.arrive()
	w.hours(30)
	inLibrary(t, w, 1)
	if gs := w.grabs(); len(gs) != 1 || gs[0].InfoHash != big.hash || gs[0].State != store.GrabImported {
		t.Errorf("downloads %+v, want the 2160p one imported alone", gs)
	}
}

// A list saved before the maximum was lowered: the alternative of a blocked
// download is not one above it, though that search had accepted it.
func TestTheAlternativeHoldsToTheMaximumOfNow(t *testing.T) {
	t.Parallel()
	files := []fileSim{{"Serie.Finta.S01E01.mkv", []int{1}, 1}, {"Serie.Finta.S01E02.mkv", []int{2}, 1}, {"Serie.Finta.S01E03.mkv", []int{3}, 1}}
	for most, want := range map[int]int{2160: 2, 1080: 1} {
		w := newWorldSim(t, 3, 3, false)
		now := 2160
		w.svc.MaxResolution = func(context.Context, bool) (int, error) { return now, nil }
		w.offer("Serie.Finta.S01.2160p.WEB-DL.x265.ITA-ONE", files).dead = true
		w.offer("Serie.Finta.S01.2160p.WEB-DL.x265.ITA-TWO", files).dead = true
		w.hours(2)
		if n := len(w.grabs()); n != 1 {
			t.Fatalf("%d downloads at the start", n)
		}
		now = most
		w.hours(72)
		if n := len(w.grabs()); n != want {
			t.Errorf("maximum %d: %d downloads after the block, want %d", most, n, want)
		}
	}
}
