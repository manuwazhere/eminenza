package indexer

import (
	"context"
	"net/http"
	"testing"
)

// A page of something in front of Prowlarr, XML as it may be, is an error of
// the search and no search that found nothing, which would empty the list saved;
// nor are its capabilities kept (review of message 548, 6).
func TestAPageThatIsNotTorznabIsAnError(t *testing.T) {
	page := true
	f := &fakeProwlarr{t: t, feeds: map[string]string{"1": "search_keys.xml"}}
	p := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if page {
			w.Write([]byte("<html><body><h1>It works!</h1></body></html>"))
			return
		}
		f.ServeHTTP(w, r)
	}), 1)
	rs, sts, err := p.Search(context.Background(), Query{Text: "film"})
	if len(rs) != 0 || err == nil && (len(sts) != 1 || len(sts[0].Errors) == 0 || sts[0].Done != 0) {
		t.Fatalf("search = %+v, %+v, %v; want the indexer in error", rs, sts, err)
	}
	page = false
	rs, sts, err = p.Search(context.Background(), Query{Text: "film"})
	if err != nil || len(rs) == 0 || len(sts[0].Errors) != 0 {
		t.Errorf("when Prowlarr is back: %d releases, %+v, %v", len(rs), sts, err)
	}
	if c, err := p.indexerCaps(context.Background(), 1); err != nil || !c.search.available {
		t.Errorf("capabilities = %+v, %v; want those of Prowlarr", c, err)
	}
}
