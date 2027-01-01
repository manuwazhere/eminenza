package integrated

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/catalog"
)

// A search keeps, beside its duration, how many rows lacked a field; the
// next one with every row whole forgets it (message 518, 2).
func TestRowsNotWholeOfTheLastSearch(t *testing.T) {
	st, s, ctx := openStore(t), newSite(t), context.Background()
	whole := definition(t)
	noSize := bytes.Replace(whole, []byte("selector: span.dim"), []byte("selector: span.nessuna"), 1)
	id := add(t, st, s, "finto", noSize, nil)
	var log bytes.Buffer
	set := New(Options{Store: st, Timeout: time.Second, SearchTimeout: 5 * time.Second, TookFile: TookFile(t.TempDir()), Log: slog.New(slog.NewTextHandler(&log, nil))})
	a := &Admin{Set: set}
	rs, _, err := set.Search(ctx, film)
	if err != nil || len(rs) == 0 || rs[0].Size != 0 {
		t.Fatalf("%+v, %v; want the releases without a size", rs, err)
	}
	rows, err := a.Rows()
	if err != nil || rows[id].Unread["size"] == 0 || len(rows[id].Dropped) != 0 {
		t.Errorf("rows = %+v, %v", rows, err)
	}
	if !strings.Contains(log.String(), "indexer rows not whole") || !strings.Contains(log.String(), "unread size=") {
		t.Errorf("log:\n%s", &log)
	}
	if err := st.ReplaceIndexerDefinition(ctx, id, catalog.BlobSHA(noSize), catalog.BlobSHA(whole), whole, "Tracker finto", s.srv.URL); err != nil {
		t.Fatal(err)
	}
	if rs, _, err := set.Search(ctx, film); err != nil || len(rs) == 0 || rs[0].Size == 0 {
		t.Fatalf("%+v, %v; want the size", rs, err)
	}
	if rows, err := a.Rows(); err != nil || len(rows) != 0 {
		t.Errorf("rows after a whole search = %+v, %v", rows, err)
	}
}
