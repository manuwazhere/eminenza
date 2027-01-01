package view

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/store/storetest"
)

// The empty season 0 saved as the mark «specials read, none» changes neither
// the badge and the status of the request nor the table of its seasons, and
// has no row of specials.
func TestEmptySeasonZeroMarkChangesNothingOnTheRow(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	defer st.Close()
	ctx := context.Background()
	r, _, err := st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 1, Title: "Serie", Year: 2000}, []store.Item{{Season: 1}})
	if err != nil {
		t.Fatal(err)
	}
	eps := []store.Episode{{RequestID: r.ID, Season: 1, Episode: 1}, {RequestID: r.ID, Season: 1, Episode: 2}}
	if err := st.ReplaceSeason(ctx, r.ID, 1, time.Time{}, eps, time.Now()); err != nil {
		t.Fatal(err)
	}
	fetch := func(context.Context, []store.Grab) Live { return Live{} }
	table := func() ([]SeasonRow, bool) {
		row, _, err := LoadRow(ctx, st, r.ID, fetch, false, true)
		if err != nil {
			t.Fatal(err)
		}
		all, err := st.Episodes(ctx, r.ID)
		if err != nil {
			t.Fatal(err)
		}
		sp, ok := SeasonRowOf(SpecialsNumber, all, row.Items, nil, row.Grabs)
		return SeasonRows(all, row.Items, nil, row.Grabs), ok && sp.Total > 0
	}
	rowBefore, _, _ := LoadRow(ctx, st, r.ID, fetch, false, true)
	seasonsBefore, specialsBefore := table()
	if err := st.ReplaceSeason(ctx, r.ID, 0, time.Time{}, nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	rowAfter, _, _ := LoadRow(ctx, st, r.ID, fetch, false, true)
	seasonsAfter, specialsAfter := table()
	if rowAfter.Badge != rowBefore.Badge || rowAfter.Downloads != rowBefore.Downloads || len(rowAfter.Items) != len(rowBefore.Items) {
		t.Errorf("row with the mark = %+v, without %+v", rowAfter, rowBefore)
	}
	if !reflect.DeepEqual(seasonsAfter, seasonsBefore) || specialsAfter || specialsBefore {
		t.Errorf("seasons with the mark = %+v (specials %v), without %+v (specials %v)", seasonsAfter, specialsAfter, seasonsBefore, specialsBefore)
	}
}
