package requests_test

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/scheduler"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// withFilm is the TMDB of the world, with the film too.
type withFilm struct{ requests.Metadata }

func (withFilm) Movie(context.Context, int) (tmdb.Movie, error) {
	return tmdb.Movie{Details: tmdb.Details{ID: 192, Title: "Il nome della rosa", OriginalTitle: "Il nome della rosa", OriginalLanguage: "it", Year: 1986}, Runtime: 130}, nil
}

// The rows of a season with a download on its way stay due, the oldest first, and
// ask nobody anything: they take no place of the round, and the film after them is
// searched also when they are as many as the places.
func TestRowsThatWaitDoNotKeepTheOthersFromTheirSearch(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, places := range []int{3, 2} {
		r := requests.NewRetryWorld(t)
		r.Svc().TMDB = withFilm{r.Svc().TMDB}
		r.Silent(true)
		for e := 1; e <= 3; e++ {
			r.Finds(t, e, "1080p", "A", 2, false)
		}
		tick(t, r)
		r.Holds(t, 3, true) // a slow one
		r.Lands(t)
		is(t, r, "setup", "1A 2A")
		r.Forward(time.Minute)
		film, _, err := r.Store().AddRequest(ctx, store.Request{Kind: "movie", TMDBID: 192, Title: "Il nome della rosa", OriginalTitle: "Il nome della rosa",
			OriginalLanguage: "it", Year: 1986, Runtime: 130, Quality: 2160}, []store.Item{{State: store.StateSent}})
		if err != nil {
			t.Fatal(err)
		}
		if err := r.Store().SetQuality(ctx, film.ID, 2160); err != nil { // the world has this film already
			t.Fatal(err)
		}
		if err := r.Store().SetItem(ctx, film.ID, 0, 0, store.StateSent, ""); err != nil {
			t.Fatal(err)
		}
		g, err := r.Store().AddGrab(ctx, store.Grab{RequestID: film.ID, ReleaseID: "film", InfoHash: "00000000000000000000000000000000000000ff",
			Title: "Il.nome.della.rosa.1986.ITA.1080p.BluRay.x264-A", Size: 8 << 30, Method: "torrent", State: store.GrabDownloading,
			Silent: []string{"MagnetoDue"}, SilentSince: r.Now()})
		if err != nil {
			t.Fatal(err)
		}
		if err := r.Store().SetGrabState(ctx, g.ID, store.GrabImported); err != nil {
			t.Fatal(err)
		}
		searches, idle := 0, 0
		for range 13 * 24 {
			r.Forward(time.Hour)
			s := &scheduler.Scheduler{Store: r.Store(), TMDB: r.Svc().TMDB, Items: r.Svc(), Episode: requests.WaitBands, Movie: requests.WaitBands,
				MetadataTTL: 1000 * time.Hour, MaxPerTick: places, Now: r.Now, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
			rep, err := s.Tick(ctx, false)
			if err != nil {
				t.Fatal(err)
			}
			if rep.Searches > places {
				t.Fatalf("%d searches in a round of %d places", rep.Searches, places)
			}
			for _, e := range rep.Library {
				if e.Request.ID == film.ID && e.Searched {
					searches++
				}
				if e.Request.ID != film.ID && e.Result != nil && !e.Searched {
					idle++
				}
			}
		}
		if idle > 0 {
			t.Errorf("%d places a round: the rows that wait were tried %d times for nothing", places, idle)
		}
		if searches == 0 {
			t.Errorf("%d places a round, two rows that wait: the film was never searched again in 13 days", places)
		}
	}
}
