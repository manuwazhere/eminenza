package store

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestIndexersTable(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "eminenza.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	def := []byte("id: finto\nname: Finto\n")
	id, err := st.AddIndexer(ctx, Indexer{DefID: "finto", Origin: "catalog", Schema: 11, DefSHA: "abc", DefYAML: def, Name: "Finto", Enabled: true,
		Settings: map[string]string{"sort": "seeders"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddIndexer(ctx, Indexer{DefID: "finto", Origin: "catalog", Schema: 11, DefSHA: "abc", DefYAML: def, Name: "Finto"}); !errors.Is(err, ErrIndexerExists) {
		t.Errorf("second add: %v", err)
	}
	ix, err := st.FindIndexer(ctx, "finto")
	if err != nil {
		t.Fatal(err)
	}
	if ix.ID != id || string(ix.DefYAML) != string(def) || ix.Solver != SolverAuto || ix.Timeout != 0 || !ix.Enabled || ix.Settings["sort"] != "seeders" || !ix.LastAt.IsZero() {
		t.Errorf("indexer read back: %+v", ix)
	}
	if err := st.SetIndexerTimeout(ctx, id, 90*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := st.SetIndexerEnabled(ctx, id, false); err != nil {
		t.Fatal(err)
	}
	if err := st.SetIndexerSolver(ctx, id, "sempre"); err == nil {
		t.Error("solver mode not checked")
	}
	if err := st.SetIndexerSolver(ctx, id, SolverNever); err != nil {
		t.Fatal(err)
	}
	at := time.Unix(1_800_000_000, 0)
	if err := st.RecordIndexerSearch(ctx, id, at, false, 3, "timeout"); err != nil {
		t.Fatal(err)
	}
	ix, _ = st.FindIndexer(ctx, "1")
	if ix.Timeout != 90*time.Second || ix.Enabled || ix.Solver != SolverNever || !ix.LastAt.Equal(at) || ix.LastOK || ix.LastCount != 3 || ix.LastError != "timeout" {
		t.Errorf("indexer after the changes: %+v", ix)
	}
	if err := st.SetIndexerTimeout(ctx, id, 0); err != nil {
		t.Fatal(err)
	}
	if ix, _ = st.FindIndexer(ctx, "finto"); ix.Timeout != 0 {
		t.Errorf("timeout back to the default: %s", ix.Timeout)
	}
	if err := st.SetIndexerEnabled(ctx, 99, true); !errors.Is(err, ErrNoIndexer) {
		t.Errorf("unknown indexer: %v", err)
	}
	if _, err := st.FindIndexer(ctx, "altro"); !errors.Is(err, ErrNoIndexer) {
		t.Errorf("unknown definition: %v", err)
	}

	c := SolverCookies{Cookies: []*http.Cookie{{Name: "cf_clearance", Value: "v1"}}, UserAgent: "UA", SolvedAt: at}
	if err := st.SaveIndexerCookies(ctx, id, "finto.example", c); err != nil {
		t.Fatal(err)
	}
	c.Cookies[0].Value = "v2"
	if err := st.SaveIndexerCookies(ctx, id, "finto.example", c); err != nil {
		t.Fatal(err)
	}
	got, err := st.IndexerCookies(ctx, id)
	if err != nil || len(got) != 1 || got["finto.example"].Cookies[0].Value != "v2" || got["finto.example"].UserAgent != "UA" {
		t.Errorf("cookies: %+v %v", got, err)
	}
	if err := st.DeleteIndexerCookies(ctx, id, "finto.example"); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.IndexerCookies(ctx, id); len(got) != 0 {
		t.Errorf("cookies after delete: %+v", got)
	}
}

// Two processes open a database at version 27 at once: 028 is applied
// once, no «table already exists», and the tables are there. Ten times.
func TestMigration28FromTwoProcessesAtOnce(t *testing.T) {
	for range 10 {
		path := filepath.Join(t.TempDir(), "eminenza.db")
		atVersion(t, path, 27)
		var wg sync.WaitGroup
		errs := make([]error, 2)
		for i := range errs {
			wg.Go(func() {
				st, err := Open(path)
				if err == nil {
					_, err = st.Indexers(context.Background())
					st.Close()
				}
				errs[i] = err
			})
		}
		wg.Wait()
		for _, err := range errs {
			if err != nil {
				t.Fatalf("open at once: %v", err)
			}
		}
		if v := userVersion(t, path); v != 39 {
			t.Fatalf("version = %d, want 36", v)
		}
	}
}

// Deleting an indexer takes the cookies of its solver with it, and those of
// the others stay.
func TestDeleteIndexerTakesItsCookies(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "eminenza.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var ids []int64
	for _, d := range []string{"uno", "due"} {
		id, err := st.AddIndexer(ctx, Indexer{DefID: d, Origin: "catalog", Schema: 11, DefSHA: "abc", DefYAML: []byte("id: " + d + "\n"), Name: d, Enabled: true})
		if err != nil {
			t.Fatal(err)
		}
		if err := st.SaveIndexerCookies(ctx, id, "sito.example", SolverCookies{Cookies: []*http.Cookie{{Name: "cf", Value: d}}, UserAgent: "UA", SolvedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if err := st.DeleteIndexer(ctx, ids[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := st.FindIndexer(ctx, "uno"); !errors.Is(err, ErrNoIndexer) {
		t.Errorf("deleted indexer still found: %v", err)
	}
	var n int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM indexer_cookies WHERE indexer_id = ?`, ids[0]).Scan(&n); err != nil || n != 0 {
		t.Errorf("%d cookies of the deleted indexer left (%v)", n, err)
	}
	if c, err := st.IndexerCookies(ctx, ids[1]); err != nil || len(c) != 1 {
		t.Errorf("cookies of the other: %v, %v", c, err)
	}
	if err := st.DeleteIndexer(ctx, ids[0]); !errors.Is(err, ErrNoIndexer) {
		t.Errorf("second delete: %v", err)
	}
}

// A definition is replaced only while the saved one is the one of the plan.
func TestReplaceIndexerDefinition(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "eminenza.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	id, err := st.AddIndexer(ctx, Indexer{DefID: "finto", Origin: "catalog", Schema: 11, DefSHA: "a", DefYAML: []byte("uno"), Name: "Finto", BaseURL: "https://x.example/", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.ReplaceIndexerDefinition(ctx, id, "zzz", "b", []byte("due"), "Finto 2", ""); !errors.Is(err, ErrDefinitionChanged) {
		t.Fatalf("stale plan: %v, want ErrDefinitionChanged", err)
	}
	if err := st.ReplaceIndexerDefinition(ctx, id, "a", "b", []byte("due"), "Finto 2", ""); err != nil {
		t.Fatal(err)
	}
	ix, _ := st.FindIndexer(ctx, "finto")
	if ix.DefSHA != "b" || string(ix.DefYAML) != "due" || ix.Name != "Finto 2" || ix.BaseURL != "" {
		t.Errorf("after: %+v", ix)
	}
	if err := st.ReplaceIndexerDefinition(ctx, 99, "a", "b", nil, "", ""); !errors.Is(err, ErrNoIndexer) {
		t.Errorf("missing: %v", err)
	}
}
