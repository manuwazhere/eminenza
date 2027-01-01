package store

import (
	"context"
	"errors"
	"testing"
)

func TestAddNewRequestInATransaction(t *testing.T) {
	ctx := context.Background()
	st, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.AddNewRequest(ctx, Request{Kind: "movie", TMDBID: 1, Title: "A"}, []Item{{}}); err == nil {
		t.Fatal("AddNewRequest outside a transaction was accepted")
	}
	// Rolled back with the transaction.
	boom := errors.New("boom")
	err = st.Tx(ctx, func(tx *Store) error {
		if _, err := tx.AddNewRequest(ctx, Request{Kind: "movie", TMDBID: 1, Title: "A"}, []Item{{}}); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatal(err)
	}
	if _, err := st.RequestByTMDB(ctx, "movie", 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the request survived the rollback: %v", err)
	}
	// Committed, once; a second one for the same title is refused and leaves the first.
	err = st.Tx(ctx, func(tx *Store) error {
		r, err := tx.AddNewRequest(ctx, Request{Kind: "tv", TMDBID: 2, Title: "B"}, []Item{{Season: 1}, {Season: 3}})
		if err != nil || r.ID == 0 || r.Title != "B" {
			t.Errorf("request = %+v, %v", r, err)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	err = st.Tx(ctx, func(tx *Store) error {
		_, err := tx.AddNewRequest(ctx, Request{Kind: "tv", TMDBID: 2, Title: "Other"}, []Item{{Season: 5}})
		return err
	})
	if !errors.Is(err, ErrDuplicate) {
		t.Fatalf("err = %v, want ErrDuplicate", err)
	}
	r, _ := st.RequestByTMDB(ctx, "tv", 2)
	if items, _ := st.Items(ctx, r.ID); r.Title != "B" || len(items) != 2 {
		t.Errorf("request = %+v, items = %+v: the first was changed", r, items)
	}
}

func TestAddItemsInATransaction(t *testing.T) {
	ctx := context.Background()
	st, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	r, _, err := st.AddRequest(ctx, Request{Kind: "tv", TMDBID: 1, Title: "A"}, []Item{{Season: 1}})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.AddItems(ctx, r.ID, []Item{{Season: 2}}); err == nil {
		t.Fatal("AddItems outside a transaction was accepted")
	}
	// Rolled back with the transaction.
	boom := errors.New("boom")
	if err := st.Tx(ctx, func(tx *Store) error {
		if err := tx.AddItems(ctx, r.ID, []Item{{Season: 2}}); err != nil {
			return err
		}
		return boom
	}); !errors.Is(err, boom) {
		t.Fatal(err)
	}
	if items, _ := st.Items(ctx, r.ID); len(items) != 1 {
		t.Fatalf("items = %+v after a rollback, want season 1 only", items)
	}
	// Committed: added as requested, the ones there left alone; a request that is gone is ErrNotFound.
	if err := st.Tx(ctx, func(tx *Store) error {
		if err := tx.SetItem(ctx, r.ID, 1, 0, StateSent, "x"); err != nil {
			return err
		}
		return tx.AddItems(ctx, r.ID, []Item{{Season: 1}, {Season: 2}})
	}); err != nil {
		t.Fatal(err)
	}
	items, _ := st.Items(ctx, r.ID)
	if len(items) != 2 || items[0].State != StateSent || items[1].Season != 2 || items[1].State != StateRequested {
		t.Errorf("items = %+v", items)
	}
	if err := st.Tx(ctx, func(tx *Store) error { return tx.AddItems(ctx, r.ID+99, []Item{{Season: 2}}) }); !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
}
