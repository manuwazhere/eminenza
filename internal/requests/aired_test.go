package requests

import (
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/store"
)

func TestAiredCutoffAndEpisodeAired(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 6, 10, 12, 0, 0, 0, time.UTC)
	created := now.Add(-48 * time.Hour)
	cases := []struct {
		name     string
		req      store.Request
		wantCut  time.Time
		air      time.Time
		wantAire bool
	}{
		{"not followed, created before now", store.Request{CreatedAt: created}, created, created, true},
		{"not followed, aired after creation", store.Request{CreatedAt: created}, created, created.Add(time.Second), false},
		{"followed goes on from now", store.Request{Followed: true, CreatedAt: created}, now, now.Add(-time.Hour), true},
		{"followed, future episode", store.Request{Followed: true, CreatedAt: created}, now, now.Add(time.Hour), false},
		{"not followed, created after now", store.Request{CreatedAt: now.Add(time.Hour)}, now, now, true},
		{"zero air date", store.Request{Followed: true, CreatedAt: created}, now, time.Time{}, false},
	}
	for _, c := range cases {
		cut := AiredCutoff(c.req, now)
		if !cut.Equal(c.wantCut) {
			t.Errorf("%s: cutoff = %v, want %v", c.name, cut, c.wantCut)
		}
		if got := EpisodeAired(store.Episode{AirDate: c.air}, cut); got != c.wantAire {
			t.Errorf("%s: aired = %v, want %v", c.name, got, c.wantAire)
		}
	}
}
