package requests

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// The seasons an import of the pack takes, on «Risolvi…» (message 403,
// step 3): one case for each row of the table approved by the user, on the
// failed import of DuckTales S01-S04 (request for season 1, then more).
func TestResolveScopeOfThePack(t *testing.T) {
	t.Parallel()
	type want struct {
		seasons, pending, covered, missing, outside []int
		complete                                    bool
		series                                      bool // FailedSeries offered
		seriesOpen                                  bool // and available
	}
	tests := []struct {
		name  string
		setup func(t *testing.T, e *monitorEnv, ft *groupsTMDB, g store.Grab)
		want  want
	}{
		{"S1 on S01-S04", nil,
			want{seasons: []int{1}, outside: []int{2, 3, 4}, complete: true, series: true, seriesOpen: true}},
		{"S1, S2 on S01-S04", func(t *testing.T, e *monitorEnv, _ *groupsTMDB, g store.Grab) {
			linkSeason(t, e, g, 2)
		}, want{seasons: []int{1, 2}, outside: []int{3, 4}, complete: true, series: true, seriesOpen: true}},
		{"S1, S3 on S01-S04", func(t *testing.T, e *monitorEnv, _ *groupsTMDB, g store.Grab) {
			linkSeason(t, e, g, 3)
		}, want{seasons: []int{1, 3}, outside: []int{2, 4}, complete: true, series: true, seriesOpen: true}},
		{"S1, S2, S5 on S01-S04", func(t *testing.T, e *monitorEnv, ft *groupsTMDB, g store.Grab) {
			ft.show.Seasons = append(ft.show.Seasons, tmdb.SeasonSummary{Number: 5, EpisodeCount: 12})
			linkSeason(t, e, g, 2)
			askSeason(t, e, 5)
		}, want{seasons: []int{1, 2}, missing: []int{5}, outside: []int{3, 4}, series: true, seriesOpen: true}},
		{"S1 on S01-S02 of four seasons", func(t *testing.T, e *monitorEnv, _ *groupsTMDB, g store.Grab) {
			// The same torrent named as a pack of two seasons: the grab of
			// before is replaced by one with that name.
			ctx := context.Background()
			old := g
			old.State = store.GrabReplaced
			if err := e.st.UpdateGrab(ctx, old); err != nil {
				t.Fatal(err)
			}
			g.ID, g.Title, g.ReleaseID = 0, "DuckTales Avventure di paperi S01-S02 ITA", "pacchetto-s01-s02"
			if _, err := e.st.AddGrab(ctx, g); err != nil {
				t.Fatal(err)
			}
		}, want{seasons: []int{1}, outside: []int{2}, series: true, seriesOpen: true}},
		{"S1-S4 on S01-S04", func(t *testing.T, e *monitorEnv, _ *groupsTMDB, g store.Grab) {
			for n := 2; n <= 4; n++ {
				linkSeason(t, e, g, n)
			}
		}, want{seasons: []int{1, 2, 3, 4}, complete: true}},
		{"S2 with another download", func(t *testing.T, e *monitorEnv, _ *groupsTMDB, g store.Grab) {
			askSeason(t, e, 2)
			if _, err := e.st.AddGrab(context.Background(), store.Grab{RequestID: e.req.ID, Season: 2, ReleaseID: "altra", InfoHash: strings.Repeat("c", 40),
				Title: "DuckTales S02 ITA", Method: "magnet", State: store.GrabDownloading}); err != nil {
				t.Fatal(err)
			}
		}, want{seasons: []int{1}, covered: []int{2}, outside: []int{3, 4}, complete: true, series: true, seriesOpen: true}}, // replaced by the pack (G2-6c)
		{"S1-S4, S2 with another download", func(t *testing.T, e *monitorEnv, _ *groupsTMDB, g store.Grab) {
			askSeason(t, e, 2)
			if _, err := e.st.AddGrab(context.Background(), store.Grab{RequestID: e.req.ID, Season: 2, ReleaseID: "altra", InfoHash: strings.Repeat("c", 40),
				Title: "DuckTales S02 ITA", Method: "magnet", State: store.GrabDownloading}); err != nil {
				t.Fatal(err)
			}
			for n := 3; n <= 4; n++ {
				linkSeason(t, e, g, n)
			}
		}, want{seasons: []int{1, 3, 4}, covered: []int{2}, complete: true, series: true, seriesOpen: true}}, // nothing to add, one to replace
		{"S2 asked, not linked yet", func(t *testing.T, e *monitorEnv, _ *groupsTMDB, g store.Grab) {
			askSeason(t, e, 2)
		}, want{seasons: []int{1}, pending: []int{2}, outside: []int{3, 4}, complete: true, series: true, seriesOpen: true}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e, ft, _, g := duckSeriesEnv(t)
			if tc.setup != nil {
				tc.setup(t, e, ft, g)
			}
			if gs := e.grabs(t); gs[0].State == store.GrabReplaced {
				g = gs[len(gs)-1]
			}
			ch, err := e.svc.ChoicesFailed(context.Background(), e.req.ID, g.ID)
			if err != nil {
				t.Fatal(err)
			}
			sc := ch.Scope
			var covered []int
			for _, sn := range sc.Covered {
				covered = append(covered, sn.Number)
				if !sn.Busy {
					t.Errorf("covered season %d not by another download: %+v", sn.Number, sn)
				}
			}
			got := want{seasons: sc.Seasons, pending: sc.Pending, covered: covered, missing: sc.Missing, outside: sc.Outside, complete: sc.Complete}
			i := slices.IndexFunc(ch.Choices, func(c FailedChoice) bool { return c.Action == FailedSeries })
			got.series = i >= 0
			got.seriesOpen = i >= 0 && ch.Choices[i].Unavailable == ""
			for _, p := range []struct {
				name      string
				got, want []int
			}{{"seasons", got.seasons, tc.want.seasons}, {"pending", got.pending, tc.want.pending}, {"covered", got.covered, tc.want.covered},
				{"missing", got.missing, tc.want.missing}, {"outside", got.outside, tc.want.outside}} {
				if !slices.Equal(p.got, p.want) {
					t.Errorf("%s = %v, want %v", p.name, p.got, p.want)
				}
			}
			if got.complete != tc.want.complete || got.series != tc.want.series || got.seriesOpen != tc.want.seriesOpen {
				t.Errorf("complete %t, series %t open %t; want %t, %t, %t (choices %+v)", got.complete, got.series, got.seriesOpen,
					tc.want.complete, tc.want.series, tc.want.seriesOpen, ch.Choices)
			}
			// The plans the labels come from are on the page.
			if ch.Match == nil || ch.Series == nil {
				t.Fatalf("plans: match %v, series %v", ch.Match, ch.Series)
			}
			if g.Title == duckName && (ch.Match.Match == nil || ch.Match.Match.Files != 100) {
				t.Errorf("match plan = %+v", ch.Match)
			}
		})
	}
}

// askSeason adds a season to the request.
func askSeason(t *testing.T, e *monitorEnv, n int) {
	t.Helper()
	err := e.st.Tx(context.Background(), func(tx *store.Store) error {
		return tx.AddItems(context.Background(), e.req.ID, []store.Item{{Season: n, State: store.StateRequested}})
	})
	if err != nil {
		t.Fatal(err)
	}
}

// linkSeason adds a season to the request with its grab on the torrent of
// g, as «Prendi la serie completa» or the round of the scheduler leave it.
func linkSeason(t *testing.T, e *monitorEnv, g store.Grab, n int) {
	t.Helper()
	askSeason(t, e, n)
	ctx := context.Background()
	if err := e.st.SetItem(ctx, e.req.ID, n, 0, store.StateSent, PackNote([]int{1, 4})); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.AddGrab(ctx, store.Grab{RequestID: e.req.ID, Season: n, ReleaseID: g.ReleaseID, InfoHash: g.InfoHash, Title: g.Title,
		Method: g.Method, State: store.GrabImportFailed, Note: g.Note}); err != nil {
		t.Fatal(err)
	}
}

// A note written before message 405 is still recognized: the grab waiting
// for its matching is matched by the round, and one to confirm is put back
// in the queue with the matching of its pack.
func TestAbsoluteNotesOfBeforeStillRecognized(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e, _, _ := newDuckMatchEnv(t, nil)
	askEverySeason(t, e)
	g := e.check(t).Checks[0].Grab
	g.Note = "import non riuscito: nessun file video con un numero di episodio riconoscibile (numerazione assoluta: abbinamento con TMDB da fare)"
	if err := e.st.UpdateGrab(ctx, g); err != nil {
		t.Fatal(err)
	}
	e.svc.MatchPending(ctx)
	if rows, how := e.duckMap(t); how != store.MapAuto || len(rows) != 100 {
		t.Fatalf("note of before not matched: how %q, %d rows", how, len(rows))
	}
	if !awaitsConfirmation("import non riuscito: numerazione assoluta: abbinamento da confermare con «Abbina con TMDB» (perché)") ||
		!awaitsConfirmation("import non riuscito: "+absoluteToConfirm) || awaitsConfirmation(g.Note) ||
		!awaitsMatching(g.Note) || awaitsMatching("import non riuscito: altro") {
		t.Error("notes not recognized")
	}
}
