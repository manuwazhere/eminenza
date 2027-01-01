package app

import (
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/store/storetest"
)

// Only the service of serve removes the cookies of another solver: a search of
// a command, with no solver in its environment, leaves them.
func TestOnlyServeForgetsTheCookiesOfAnotherSolver(t *testing.T) {
	ctx := t.Context()
	st := storetest.Open(t)
	quiet := slog.New(slog.DiscardHandler)
	id, err := st.AddIndexer(ctx, store.Indexer{DefID: "finto", Origin: "catalog", DefYAML: []byte("rotta"), Name: "Finto", BaseURL: "http://127.0.0.1:1", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveIndexerCookies(ctx, id, "sito.example", store.SolverCookies{Cookies: []*http.Cookie{{Name: "cf", Value: "x"}}, SolvedAt: time.Now(), Solver: "altro"}); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{IndexerMode: "embedded", DataDir: t.TempDir()}
	command, err := NewIndexer(cfg, st, quiet)
	if err != nil {
		t.Fatal(err)
	}
	svc, _, err := NewServiceWith(cfg, st, nil, saveRootOnly{}, quiet)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		ix   indexer.Indexer
		want int
	}{{"command", command, 1}, {"serve", svc.Indexer, 0}} {
		c.ix.Search(ctx, indexer.Query{Titles: []string{"Il Film"}})
		if cs, err := st.IndexerCookies(ctx, id); err != nil || len(cs) != c.want {
			t.Errorf("%s: %d kept, want %d, %v", c.name, len(cs), c.want, err)
		}
	}
}
