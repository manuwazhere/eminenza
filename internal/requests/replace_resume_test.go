package requests

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/store"
)

// cutReplacement is what a crash leaves between the transaction of Adopt
// and the removal of the old torrent: the old grab replaced with
// remove_pending, its torrent still there, the new grab with its torrent.
func cutReplacement(t *testing.T, e *adoptEnv) (old store.Grab, oldHash string) {
	t.Helper()
	ctx := context.Background()
	oldHash = e.ours(movieName, 0.4)
	old, err := e.st.AddGrab(ctx, store.Grab{RequestID: e.movie.ID, ReleaseID: oldHash, InfoHash: oldHash, Title: movieName, Method: "torrent",
		State: store.GrabReplaced})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetRemovePending(ctx, old.ID, true); err != nil {
		t.Fatal(err)
	}
	newHash := e.ours("Il.Nome.Della.Rosa.1986.720p.BluRay.x264.ITA-ALTRO", 0.2)
	if _, err := e.st.AddGrab(ctx, store.Grab{RequestID: e.movie.ID, ReleaseID: newHash, InfoHash: newHash, Title: "nuovo", Method: MethodAdopted}); err != nil {
		t.Fatal(err)
	}
	return old, oldHash
}

func (e *adoptEnv) pending(t *testing.T) []store.Grab {
	t.Helper()
	gs, err := e.st.RemovePendingGrabs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return gs
}

// The monitor completes a replacement cut halfway: the old torrent goes,
// with its files (not those of the new one), the mark is cleared, and the
// note and an event say so.
func TestMonitorCompletesAReplacementCutHalfway(t *testing.T) {
	t.Parallel()
	e := newAdoptEnv(t)
	old, oldHash := cutReplacement(t, e)
	if _, err := e.svc.Check(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if want := oldHash + " true"; !slices.Equal(e.qbt.deletes, []string{want}) {
		t.Errorf("deletes = %v, want [%s]", e.qbt.deletes, want)
	}
	if p := e.pending(t); len(p) != 0 {
		t.Errorf("pending = %+v, want none", p)
	}
	gs, _ := e.st.Grabs(context.Background(), e.movie.ID)
	if gs[0].ID != old.ID || !strings.Contains(gs[0].Note, "ripreso dopo un'interruzione") || gs[0].State != store.GrabReplaced {
		t.Errorf("old grab = %+v", gs[0])
	}
	if !strings.Contains(e.events(t, e.movie), EventReplaceResumed) {
		t.Errorf("events = %s", e.events(t, e.movie))
	}
	// Done once: the next round does nothing more.
	e.svc.Check(context.Background(), false)
	if len(e.qbt.deletes) != 1 {
		t.Errorf("deletes = %v after a second round", e.qbt.deletes)
	}
}

// With the engine (a downloader that seeds to a minimum), a complete old
// torrent below the minimum is left to seed to it: the default, whatever
// the plan said before the crash.
func TestMonitorCompletesAReplacementWithTheDefault(t *testing.T) {
	t.Parallel()
	e := newAdoptEnv(t)
	_, oldHash := cutReplacement(t, e)
	e.qbt.Entries[0].Progress, e.qbt.Entries[0].State = 1, download.StateActive
	e.svc.Torrents = seedingService{e.svc.Torrents}
	if _, err := e.svc.Check(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if len(e.qbt.deletes) != 0 {
		t.Errorf("deletes = %v, want it left to seed", e.qbt.deletes)
	}
	if p := e.pending(t); len(p) != 0 {
		t.Errorf("pending = %+v, want none", p)
	}
	gs, _ := e.st.Grabs(context.Background(), e.movie.ID)
	if !strings.Contains(gs[0].Note, "resta a seminare fino al minimo") {
		t.Errorf("note = %q (%s)", gs[0].Note, oldHash)
	}
}

// The old torrent gone already: the mark is cleared, nothing else. Not
// ours any more: the mark is cleared, the torrent left, the note says to
// remove it by hand.
func TestMonitorClearsAReplacementWithNothingToDo(t *testing.T) {
	t.Parallel()
	t.Run("gone", func(t *testing.T) {
		e := newAdoptEnv(t)
		cutReplacement(t, e)
		e.qbt.Entries = e.qbt.Entries[1:]
		if _, err := e.svc.Check(context.Background(), false); err != nil {
			t.Fatal(err)
		}
		if p := e.pending(t); len(p) != 0 || len(e.qbt.deletes) != 0 {
			t.Errorf("pending = %+v, deletes %v", p, e.qbt.deletes)
		}
	})
	t.Run("not ours", func(t *testing.T) {
		e := newAdoptEnv(t)
		cutReplacement(t, e)
		e.qbt.Entries[0].Ours = false
		if _, err := e.svc.Check(context.Background(), false); err != nil {
			t.Fatal(err)
		}
		gs, _ := e.st.Grabs(context.Background(), e.movie.ID)
		if p := e.pending(t); len(p) != 0 || len(e.qbt.deletes) != 0 || !strings.Contains(gs[0].Note, "toglilo a mano") {
			t.Errorf("pending = %+v, deletes %v, note %q", p, e.qbt.deletes, gs[0].Note)
		}
	})
}

// A replacement by hand stopped right after its transaction (a crash): the
// old grab is replaced with the mark, its torrent still there; the next
// round of the monitor removes it.
func TestReplacementCutAfterItsTransaction(t *testing.T) {
	e := newAdoptEnv(t)
	ctx := context.Background()
	oldHash := e.ours(movieName, 0.4)
	if _, err := e.st.AddGrab(ctx, store.Grab{RequestID: e.movie.ID, ReleaseID: oldHash, InfoHash: oldHash, Title: movieName, Method: "torrent"}); err != nil {
		t.Fatal(err)
	}
	e.st.SetItem(ctx, e.movie.ID, 0, 0, store.StateSent, "")
	newer := e.ours("Il.Nome.Della.Rosa.1986.720p.BluRay.x264.ITA-ALTRO", 0.2)
	old := testCrashAfterReplaceRecorded
	testCrashAfterReplaceRecorded = func() bool { return true }
	t.Cleanup(func() { testCrashAfterReplaceRecorded = old })
	e.mustAdopt(t, AdoptRequest{RequestID: e.movie.ID, Hash: newer, Replace: true})
	if len(e.qbt.deletes) != 0 || len(e.pending(t)) != 1 {
		t.Fatalf("deletes %v, pending %+v: want the old torrent there, marked", e.qbt.deletes, e.pending(t))
	}
	testCrashAfterReplaceRecorded = old
	if _, err := e.svc.Check(ctx, false); err != nil {
		t.Fatal(err)
	}
	if want := oldHash + " true"; !slices.Equal(e.qbt.deletes, []string{want}) || len(e.pending(t)) != 0 {
		t.Errorf("deletes %v, pending %+v; want [%s] and none", e.qbt.deletes, e.pending(t), want)
	}
}

// A replacement that runs to its end leaves no mark.
func TestReplacementLeavesNoMark(t *testing.T) {
	t.Parallel()
	e := newAdoptEnv(t)
	ctx := context.Background()
	oldHash := e.ours(movieName, 0.4)
	e.st.AddGrab(ctx, store.Grab{RequestID: e.movie.ID, ReleaseID: oldHash, InfoHash: oldHash, Title: movieName, Method: "torrent"})
	e.st.SetItem(ctx, e.movie.ID, 0, 0, store.StateSent, "")
	newer := e.ours("Il.Nome.Della.Rosa.1986.720p.BluRay.x264.ITA-ALTRO", 0.2)
	e.mustAdopt(t, AdoptRequest{RequestID: e.movie.ID, Hash: newer, Replace: true})
	if p := e.pending(t); len(p) != 0 || len(e.qbt.deletes) != 1 {
		t.Errorf("pending %+v, deletes %v", p, e.qbt.deletes)
	}
}
