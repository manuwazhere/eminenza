package requests

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

// With qBittorrent: an orphan removed with its files (inside the folder of
// the downloads); «rendi manuale» is not there; a plan that changed, or a
// torrent linked meanwhile, does nothing.
func TestOrphanActionsWithQBittorrent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	t.Run("removed with its files", func(t *testing.T) {
		e := newAdoptEnv(t)
		h := e.ours(movieName, 0.4)
		plan, err := e.svc.PlanOrphanRemove(ctx, h, true, RetireInBackground)
		if err != nil || !plan.Files {
			t.Fatalf("plan = %+v, %v", plan, err)
		}
		out, err := e.svc.RemoveOrphan(ctx, plan)
		if err != nil || !out.Removed || !out.FilesDeleted {
			t.Fatalf("outcome = %+v, %v", out, err)
		}
		if !slices.Equal(e.qbt.deletes, []string{h + " true"}) {
			t.Errorf("deletes = %v", e.qbt.deletes)
		}
	})
	t.Run("the plan changed", func(t *testing.T) {
		e := newAdoptEnv(t)
		h := e.ours(movieName, 0.4)
		plan, _ := e.svc.PlanOrphanRemove(ctx, h, true, RetireInBackground)
		e.qbt.Lock()
		e.qbt.Entries[0].ContentPath = "/altrove/" + movieName
		e.qbt.Unlock()
		if _, err := e.svc.RemoveOrphan(ctx, plan); !errors.Is(err, ErrOrphanChanged) {
			t.Errorf("RemoveOrphan = %v, want ErrOrphanChanged", err)
		}
		e.untouched(t)
	})
	t.Run("linked meanwhile", func(t *testing.T) {
		e := newAdoptEnv(t)
		h := e.ours(movieName, 0.4)
		plan, _ := e.svc.PlanOrphanRemove(ctx, h, true, RetireInBackground)
		e.st.AddGrab(ctx, store.Grab{RequestID: e.movie.ID, ReleaseID: h, InfoHash: h, Title: movieName, Method: "torrent"})
		if _, err := e.svc.RemoveOrphan(ctx, plan); !errors.Is(err, ErrNotOrphan) {
			t.Errorf("RemoveOrphan = %v, want ErrNotOrphan", err)
		}
		e.untouched(t)
	})
}
