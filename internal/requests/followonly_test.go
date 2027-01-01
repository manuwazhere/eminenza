package requests

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/store"
)

// The second touch of «Segui le future stagioni»: a request that only follows
// (no season, no grab) is removed whole; one with a season or a grab only
// stops following; a movie is refused; a request that is not there is not
// found.
func TestStopFollowing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("only the following: removed", func(t *testing.T) {
		e := newEnv(t)
		r, created, err := e.svc.Create(ctx, "tv", 7, nil, Follow())
		if err != nil || !created || !r.Followed {
			t.Fatalf("create = %+v, %v, %v", r, created, err)
		}
		got, removed, err := e.svc.StopFollowing(ctx, r.ID)
		if err != nil || !removed || got.ID != r.ID {
			t.Fatalf("StopFollowing = %+v, %v, %v, want removed", got, removed, err)
		}
		if _, err := e.st.Request(ctx, r.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("the request is still there: %v", err)
		}
		// A reading of the specials that was under way when the request went
		// (the page starts it on the first touch) cannot write for it: the foreign
		// key refuses and no row of the request is left behind; ids are not reused.
		if err := e.st.ReplaceSeason(ctx, r.ID, 0, time.Time{}, nil, today); err == nil {
			t.Error("a season was saved for a request that is gone")
		}
		if sn, err := e.st.Seasons(ctx, r.ID); err != nil || len(sn) != 0 {
			t.Errorf("seasons of the removed request = %+v, %v, want none", sn, err)
		}
		again, _, err := e.svc.Create(ctx, "tv", 7, nil, Follow())
		if err != nil || again.ID == r.ID {
			t.Errorf("the next request = %+v, %v, want another id than the removed %d", again, err, r.ID)
		}
	})

	t.Run("a season asked for: only unfollowed", func(t *testing.T) {
		e := newEnv(t)
		r, _, err := e.svc.Create(ctx, "tv", 7, []int{1}, Follow())
		if err != nil {
			t.Fatal(err)
		}
		got, removed, err := e.svc.StopFollowing(ctx, r.ID)
		if err != nil || removed || got.Followed {
			t.Fatalf("StopFollowing = %+v, %v, %v, want kept and not followed", got, removed, err)
		}
		if _, err := e.st.Request(ctx, r.ID); err != nil {
			t.Errorf("the request is gone: %v", err)
		}
	})

	t.Run("a grab and no season: only unfollowed", func(t *testing.T) {
		e := newEnv(t)
		r, _, err := e.svc.Create(ctx, "tv", 7, nil, Follow())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.st.AddGrab(ctx, store.Grab{RequestID: r.ID, Season: 1, ReleaseID: "x", InfoHash: hash('b'), Title: showPack, Method: "torrent", State: store.GrabHeld}); err != nil {
			t.Fatal(err)
		}
		_, removed, err := e.svc.StopFollowing(ctx, r.ID)
		if err != nil || removed {
			t.Fatalf("StopFollowing = %v, %v, want kept", removed, err)
		}
		if got, err := e.st.Request(ctx, r.ID); err != nil || got.Followed {
			t.Errorf("request = %+v, %v, want there and not followed", got, err)
		}
	})

	t.Run("a movie and a request that is not there", func(t *testing.T) {
		e := newEnv(t)
		m, _, err := e.svc.Create(ctx, "movie", 192, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := e.svc.StopFollowing(ctx, m.ID); !errors.Is(err, ErrNotShow) {
			t.Errorf("a movie: %v, want ErrNotShow", err)
		}
		if _, err := e.st.Request(ctx, m.ID); err != nil {
			t.Errorf("the movie was touched: %v", err)
		}
		if _, _, err := e.svc.StopFollowing(ctx, 999); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("no request: %v, want ErrNotFound", err)
		}
	})
}
