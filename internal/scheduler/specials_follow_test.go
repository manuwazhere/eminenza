package scheduler

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// A request of specials only followed as «Solo le nuove» (followed from the
// first season not over yet): the first round reads its metadata whether or
// not it was read before; while TMDB lists no new season nothing is planned or
// searched and it is not done; when the new season appears it is taken on
// (item, event), planned and searched, and the specials (items, season 0
// episodes) are never touched, planned or searched.
func TestSpecialsOnlyRequestFollowedAsOnlyTheNewOnes(t *testing.T) {
	t.Parallel()
	for _, metaRead := range []bool{false, true} {
		name := "metadata never read"
		if metaRead {
			name = "metadata read"
		}
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			r, _, err := e.st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 7, Title: "Serie 7", CreatedAt: t0}, nil)
			if err != nil {
				t.Fatal(err)
			}
			e.tmdb.seasons[0] = season(3, day0(-400))
			e.tmdb.seasons[1] = season(2, day0(-300))
			e.tmdb.seasons[2] = season(2, day0(-200))
			if err := e.st.ReplaceSeason(ctx, r.ID, 0, day0(-400), []store.Episode{{RequestID: r.ID, Season: 0, Episode: 2, AirDate: day0(-393)}}, t0); err != nil {
				t.Fatal(err)
			}
			if err := e.st.SetItem(ctx, r.ID, 0, 2, store.StateSent, ""); err != nil {
				t.Fatal(err)
			}
			// A special asked for and not sent yet: never searched by the rounds.
			if err := e.st.SetItem(ctx, r.ID, 0, 3, store.StateRequested, ""); err != nil {
				t.Fatal(err)
			}
			if metaRead {
				if err := e.st.SetMeta(ctx, r.ID, "Returning Series", day0(0).AddDate(-5, 0, 0), t0); err != nil {
					t.Fatal(err)
				}
				e.clock = e.clock.Add(25 * hour)
			}
			// «Segui» as it is done: the seasons TMDB lists (1 and 2) are seen.
			if err := e.st.SetFollowing(ctx, r.ID, true, 2); err != nil {
				t.Fatal(err)
			}

			e.tick(t)
			got := e.request(t, r.ID)
			if got.MetaCheckedAt.IsZero() || !got.MetaCheckedAt.Equal(e.clock) {
				t.Errorf("MetaCheckedAt = %v, want the first round to read TMDB (now %v)", got.MetaCheckedAt, e.clock)
			}
			if !got.Followed || got.SeenSeason != 2 {
				t.Errorf("request = %+v, want followed, seen 2", got)
			}
			if items := e.itemKeys(t, r.ID); !slices.Equal(items, []string{"0/2", "0/3"}) {
				t.Errorf("items = %v, want only the specials: season 3 is not listed", items)
			}
			if rows, _ := e.st.Schedules(ctx, r.ID); len(rows) != 0 {
				t.Errorf("schedule rows = %+v, want none", rows)
			}
			if len(e.proc.calls) != 0 {
				t.Errorf("searches = %+v, want none", e.proc.calls)
			}
			if done, err := requests.Done(ctx, e.st, got); err != nil || done {
				t.Errorf("Done = %v, %v, want false", done, err)
			}
			if !got.CompletedAt.IsZero() {
				t.Errorf("CompletedAt = %v, want the request open", got.CompletedAt)
			}
			if seasons, _ := e.st.Seasons(ctx, r.ID); len(seasons) != 1 || seasons[0].Season != 0 {
				t.Errorf("seasons = %+v, want only season 0", seasons)
			}

			// Season 3 appears on TMDB, already out.
			e.tmdb.seasons[3] = season(3, day0(-10))
			e.clock = e.clock.Add(25 * hour)
			e.tick(t)
			if items := e.itemKeys(t, r.ID); !slices.Equal(items, []string{"0/2", "0/3", "3/0"}) {
				t.Errorf("items = %v, want the new season 3 taken on and the specials as they were", items)
			}
			if st := e.item(t, r.ID, 3, 0).State; st != store.StateRequested && st != store.StateNotFound {
				t.Errorf("season 3 state = %q, want it asked for", st)
			}
			if st := e.item(t, r.ID, 0, 2).State; st != store.StateSent {
				t.Errorf("special (0, 2) = %q, want sent as it was", st)
			}
			if st := e.item(t, r.ID, 0, 3).State; st != store.StateRequested {
				t.Errorf("special (0, 3) = %q, want requested as it was (never searched)", st)
			}
			evs, _ := e.st.Events(ctx, r.ID)
			news := 0
			for _, ev := range evs {
				if ev.Kind == EventNewSeason {
					news++
					if !strings.Contains(ev.Message, "3") {
						t.Errorf("event = %q, want it to name season 3", ev.Message)
					}
				}
			}
			if news != 1 {
				t.Errorf("%d new-season events in %+v, want 1", news, evs)
			}
			if eps, _ := e.st.Episodes(ctx, r.ID); !slices.ContainsFunc(eps, func(x store.Episode) bool { return x.Season == 0 && x.Episode == 2 }) {
				t.Errorf("episodes = %s, want the season 0 episodes kept", e.episodes(t, r.ID))
			}
			rows, _ := e.st.Schedules(ctx, r.ID)
			if len(rows) == 0 {
				t.Fatal("the new season was not planned")
			}
			for _, row := range rows {
				if row.Season != 3 {
					t.Errorf("schedule row %+v: only season 3 is planned, never a special", row)
				}
			}
			for _, c := range e.proc.calls {
				if c.season != 3 {
					t.Errorf("searched %+v: only season 3, never a special", c)
				}
			}
			if len(e.proc.calls) == 0 {
				t.Error("the new season was not searched")
			}
			got = e.request(t, r.ID)
			if done, err := requests.Done(ctx, e.st, got); err != nil || done {
				t.Errorf("Done = %v, %v: the new season is not sent", done, err)
			}
			if !got.CompletedAt.IsZero() {
				t.Errorf("CompletedAt = %v, want the request open", got.CompletedAt)
			}
		})
	}
}

// itemKeys lists the items of a request as "season/episode".
func (e *env) itemKeys(t *testing.T, id int64) []string {
	t.Helper()
	its, err := e.st.Items(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, it := range its {
		out = append(out, fmtKey(it))
	}
	return out
}

func fmtKey(it store.Item) string {
	return fmt.Sprintf("%d/%d", it.Season, it.Episode)
}
