package requests

import (
	"context"
	"testing"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// The search of a season leaves out a release with a year far from the
// years of the show (message 389, G1-3): the years come from TMDB.
func TestSeasonSearchLeavesOutAnotherYear(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.tmdb.seasons[1] = season(1, 4, "2025-01-01")
	e.tmdb.show.Seasons = []tmdb.SeasonSummary{{Number: 0, AirDate: day("2010-01-01")}, {Number: 1, AirDate: day("2025-01-01")}, {Number: 2, AirDate: day("2026-01-01")}}
	other := rel("Fake.Show.2017.S01.ITA.1080p.WEB-DL.x264-GRP", gibs(12), 50)
	e.ix.search = func(q indexer.Query) []indexer.Release {
		if q.Episode == 0 {
			return []indexer.Release{other}
		}
		return nil
	}
	req := e.showRequest(t, 1)
	if _, err := e.svc.Process(context.Background(), req.ID, false); err != nil {
		t.Fatal(err)
	}
	found, err := e.st.Found(context.Background(), req.ID, 1, 0)
	if err != nil || len(found) != 1 || found[0].Status != store.FoundFiltered || found[0].Reason != "anno 2017 nel nome, la serie è del 2025-2026" {
		t.Errorf("found = %+v, %v", found, err)
	}
}

func TestShowYears(t *testing.T) {
	sh := tmdb.Show{Details: tmdb.Details{Year: 1987}, Seasons: []tmdb.SeasonSummary{
		{Number: 0, AirDate: day("1985-01-01")}, {Number: 1, AirDate: day("1987-09-18")}, {Number: 4, AirDate: day("1990-09-10")}, {Number: 5}}}
	if first, last := showYears(sh); first != 1987 || last != 1990 {
		t.Errorf("years = %d-%d, want 1987-1990", first, last)
	}
	if first, last := showYears(tmdb.Show{}); first != 0 || last != 0 {
		t.Errorf("nothing known: %d-%d", first, last)
	}
	if first, last := showYears(tmdb.Show{Details: tmdb.Details{Year: 2025}}); first != 2025 || last != 2025 {
		t.Errorf("no seasons: %d-%d", first, last)
	}
}
