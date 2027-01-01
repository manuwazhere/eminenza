package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

// ReplaceSeason inside the transaction of Tx writes with it: committed with
// the request that is made there, rolled back with it.
func TestReplaceSeasonInATransaction(t *testing.T) {
	ctx := context.Background()
	st, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	eps := func(id int64) []Episode {
		return []Episode{{RequestID: id, Season: 0, Episode: 1}, {RequestID: id, Season: 0, Episode: 2}}
	}
	boom := errors.New("boom")
	err = st.Tx(ctx, func(tx *Store) error {
		r, err := tx.AddNewRequest(ctx, Request{Kind: "tv", TMDBID: 5, Title: "A"}, nil)
		if err != nil {
			return err
		}
		if err := tx.ReplaceSeason(ctx, r.ID, 0, time.Time{}, eps(r.ID), time.Now()); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatal(err)
	}
	if _, err := st.RequestByTMDB(ctx, "tv", 5); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the request survived the rollback: %v", err)
	}
	var id int64
	err = st.Tx(ctx, func(tx *Store) error {
		r, err := tx.AddNewRequest(ctx, Request{Kind: "tv", TMDBID: 5, Title: "A"}, nil)
		if err != nil {
			return err
		}
		id = r.ID
		return tx.ReplaceSeason(ctx, r.ID, 0, time.Time{}, eps(r.ID), time.Now())
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := st.Episodes(ctx, id); len(got) != 2 {
		t.Errorf("episodes = %+v, want the two of season 0", got)
	}
	if got, _ := st.Seasons(ctx, id); len(got) != 1 || got[0].Season != 0 {
		t.Errorf("seasons = %+v", got)
	}
}

// Outside a transaction ReplaceSeason still opens its own: the season is
// replaced whole or not at all. A failure in the middle (here a trigger that
// refuses the second episode) leaves the season as it was, not half written.
func TestReplaceSeasonOutsideATransactionIsAtomic(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "eminenza.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	r, _, err := st.AddRequest(ctx, Request{Kind: "tv", TMDBID: 6, Title: "B"}, []Item{{Season: 1}})
	if err != nil {
		t.Fatal(err)
	}
	old := []Episode{{RequestID: r.ID, Season: 1, Episode: 1}, {RequestID: r.ID, Season: 1, Episode: 3}}
	if err := st.ReplaceSeason(ctx, r.ID, 1, time.Time{}, old, time.Now()); err != nil {
		t.Fatalf("outside a transaction: %v", err)
	}
	if got, _ := st.Episodes(ctx, r.ID); len(got) != 2 {
		t.Fatalf("episodes = %+v, want the two saved", got)
	}

	db, err := sql.Open("sqlite", "file:"+st.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TRIGGER no_ep2 BEFORE INSERT ON episodes WHEN NEW.episode = 2 BEGIN SELECT RAISE(ABORT, 'refused by the test'); END`); err != nil {
		t.Fatal(err)
	}
	next := []Episode{{RequestID: r.ID, Season: 1, Episode: 1}, {RequestID: r.ID, Season: 1, Episode: 2}, {RequestID: r.ID, Season: 1, Episode: 4}}
	if err := st.ReplaceSeason(ctx, r.ID, 1, time.Time{}, next, time.Now()); err == nil {
		t.Fatal("the season was replaced although an episode was refused")
	}
	got, _ := st.Episodes(ctx, r.ID)
	if len(got) != 2 || got[0].Episode != 1 || got[1].Episode != 3 {
		t.Errorf("episodes = %+v, want the old season untouched (1 and 3)", got)
	}
}
