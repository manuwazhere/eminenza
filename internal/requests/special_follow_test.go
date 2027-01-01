package requests

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// specialsOnlyEnv is a request of specials only (made by adopting a torrent
// for the special 2) of a show in production whose seasons 1 and 2 are over;
// season 3 is listed (unaired, no episode out) when listed3 is set.
func specialsOnlyEnv(t *testing.T, listed3 bool) (*adoptEnv, store.Request) {
	t.Helper()
	e := specialTitleEnv(t)
	f := e.svc.TMDB.(*fakeTMDB)
	past := day("2021-01-01")
	f.show.Status = "Returning Series"
	f.show.Seasons = []tmdb.SeasonSummary{{Number: 0}, {Number: 1, AirDate: past}, {Number: 2, AirDate: past.AddDate(1, 0, 0)}}
	f.seasons[1] = tmdb.Season{Number: 1, AirDate: past, Episodes: []tmdb.Episode{{Number: 1, AirDate: past}}}
	f.seasons[2] = tmdb.Season{Number: 2, AirDate: past.AddDate(1, 0, 0), Episodes: []tmdb.Episode{{Number: 1, AirDate: past.AddDate(1, 0, 0)}}}
	if listed3 {
		soon := e.now.AddDate(0, 6, 0)
		f.show.Seasons = append(f.show.Seasons, tmdb.SeasonSummary{Number: 3, AirDate: soon})
		f.seasons[3] = tmdb.Season{Number: 3, AirDate: soon, Episodes: []tmdb.Episode{{Number: 1, AirDate: soon}}}
	}
	pl := indexer.Payload{Torrent: torrentOf(titleSpecial2)}
	plan, err := e.titlePlan(t, specialTitle(&pl, 2))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.AdoptForTitle(context.Background(), plan); err != nil {
		t.Fatal(err)
	}
	req, err := e.st.RequestByTMDB(context.Background(), "tv", titleShowID)
	if err != nil {
		t.Fatal(err)
	}
	if !req.MetaCheckedAt.IsZero() {
		t.Fatalf("MetaCheckedAt = %v: the adoption leaves it to the scheduler", req.MetaCheckedAt)
	}
	return e, req
}

// «Segui» on a request of specials only follows the seasons to come and
// nothing else: the specials are left alone, no season is asked for (not
// even one TMDB lists already: it is announced, so the scheduler takes it
// on when it reads the show), and nothing is
// done by it (Done stays false). The season to come is taken on by the
// scheduler when TMDB lists it.
func TestFollowOnASpecialsOnlyRequestAsksForNoSeason(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, c := range []struct {
		name     string
		listed3  bool
		metaRead bool
		seen     int
	}{
		{"season 3 not listed yet", false, false, 2},
		{"season 3 announced", true, false, 2},
		{"metadata already read", false, true, 2},
		{"metadata already read, season 3 announced", true, true, 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, req := specialsOnlyEnv(t, c.listed3)
			if c.metaRead {
				if err := e.st.SetMeta(ctx, req.ID, "Returning Series", time.Time{}, e.now); err != nil {
					t.Fatal(err)
				}
			}
			got, created, err := e.svc.Create(ctx, tmdb.KindShow, titleShowID, nil, Follow())
			if err != nil || created {
				t.Fatalf("Create = %+v, %v, %v: want the request that was there", got, created, err)
			}
			if got.ID != req.ID || !got.Followed || got.SeenSeason != c.seen {
				t.Errorf("request = %+v, want followed, seen %d", got, c.seen)
			}
			if keys := itemKeys(t, e.st, req.ID); !slices.Equal(keys, [][2]int{{0, 2}}) {
				t.Errorf("items = %v, want only the special", keys)
			}
			if st := stateOf(t, e.st, req.ID, 0, 2); st != store.StateSent {
				t.Errorf("special (0, 2) = %q, want it left alone (sent)", st)
			}
			if c.metaRead != !got.MetaCheckedAt.IsZero() {
				t.Errorf("MetaCheckedAt = %v: following must not change it", got.MetaCheckedAt)
			}
			if done, err := Done(ctx, e.st, got); err != nil || done {
				t.Errorf("Done = %v, %v: nothing is sent of a season not out", done, err)
			}
			if !got.CompletedAt.IsZero() {
				t.Errorf("CompletedAt = %v, want the request open", got.CompletedAt)
			}
		})
	}
}

// A show that is over can be followed too, in case it comes back: no
// refusal any more (there is no «Solo le nuove» to refuse).
func TestFollowAnEndedShowOnASpecialsOnlyRequest(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e, req := specialsOnlyEnv(t, false)
	e.svc.TMDB.(*fakeTMDB).show.Status = "Ended"
	got, _, err := e.svc.Create(ctx, tmdb.KindShow, titleShowID, nil, Follow())
	if err != nil || got.ID != req.ID || !got.Followed {
		t.Fatalf("Create = %+v, %v, want the request followed", got, err)
	}
	if keys := itemKeys(t, e.st, req.ID); !slices.Equal(keys, [][2]int{{0, 2}}) {
		t.Errorf("items = %v, want only the special", keys)
	}
}
