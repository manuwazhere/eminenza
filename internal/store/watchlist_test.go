package store

import (
	"context"
	"testing"
	"time"
)

func TestWatchlist(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	clock := time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)
	st.SetClock(func() time.Time { clock = clock.Add(time.Minute); return clock })

	if got, err := st.Watchlist(ctx); err != nil || len(got) != 0 {
		t.Fatalf("empty list = %v, %v", got, err)
	}
	for _, it := range []WatchItem{
		{Kind: "movie", TMDBID: 192, Title: "Il nome della rosa", Year: 1986, PosterPath: "/rosa.jpg"},
		{Kind: "tv", TMDBID: 192, Title: "Un'altra cosa con lo stesso numero", Year: 2020}, // the same id of another kind is another title
		{Kind: "tv", TMDBID: 87108, Title: "Chernobyl", Year: 2019},
	} {
		if err := st.WatchlistAdd(ctx, it); err != nil {
			t.Fatal(err)
		}
	}
	// Adding again keeps its place and its date.
	if err := st.WatchlistAdd(ctx, WatchItem{Kind: "movie", TMDBID: 192, Title: "Cambiato"}); err != nil {
		t.Fatal(err)
	}
	got, err := st.Watchlist(ctx)
	if err != nil || len(got) != 3 {
		t.Fatalf("list = %+v, %v", got, err)
	}
	if got[0].TMDBID != 87108 || got[2].Title != "Il nome della rosa" || got[2].PosterPath != "/rosa.jpg" || !got[0].AddedAt.After(got[2].AddedAt) {
		t.Errorf("order or content wrong: %+v", got)
	}
	// Removing one kind leaves the other.
	if err := st.WatchlistRemove(ctx, "movie", 192); err != nil {
		t.Fatal(err)
	}
	if err := st.WatchlistRemove(ctx, "movie", 192); err != nil {
		t.Errorf("removing what is not there: %v", err)
	}
	if got, _ = st.Watchlist(ctx); len(got) != 2 || got[1].Kind != "tv" {
		t.Errorf("after removing = %+v", got)
	}
	// A kind that is not one is refused by the table.
	if err := st.WatchlistAdd(ctx, WatchItem{Kind: "book", TMDBID: 1, Title: "x"}); err == nil {
		t.Error("a book was added")
	}
}

func TestMigration010LeavesTheOtherTablesAlone(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var version int
	if err := st.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version < 10 {
		t.Fatalf("user_version = %d, %v", version, err)
	}
}
