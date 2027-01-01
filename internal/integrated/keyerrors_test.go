package integrated

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
)

// A site down, its key in the query and in the path of the search and a
// token of its own in the path of the download link (as some sites give it):
// no error has the key, the token or an address with a path, in the status of
// the search, in last_error, in the test of the row and in Download (outcome
// 508, finding 1).
func TestErrorsOfASiteDownSayNoKey(t *testing.T) {
	const key, token = "chiave0123456789abcdef", "Gettone99887766"
	srv := httptest.NewServer(http.NotFoundHandler())
	def := string(definition(t))
	def = strings.Replace(def, "search:\n", "settings:\n  - name: passkey\n    type: text\n    label: Passkey\n\nsearch:\n", 1)
	def = strings.Replace(def, "- path: ", "- path: \"{{ .Config.passkey }}/x?passkey={{ .Config.passkey }}\" #", 1)
	if !strings.Contains(def, "/x?passkey=") {
		t.Fatal("definition not changed")
	}
	st, ctx := openStore(t), context.Background()
	id := add(t, st, &site{srv: srv}, "finto", []byte(def), func(ix *store.Indexer) {
		ix.Settings = map[string]string{"passkey": key}
	})
	host := strings.TrimPrefix(srv.URL, "http://")
	srv.Close()
	set := New(Options{Store: st, Suffix: indexer.EmbeddedSuffix})
	said := map[string]string{}
	_, sts, err := set.Search(ctx, film)
	if err != nil || len(sts) != 1 || len(sts[0].Errors) == 0 {
		t.Fatalf("search: %+v, %v; want an error of the site", sts, err)
	}
	said["Status.Errors"] = sts[0].Errors[0].Error()
	for _, q := range sts[0].Queries {
		said["Status.Queries"] = q.Err.Error()
	}
	last := func() string {
		rows, err := st.Indexers(ctx)
		if err != nil || len(rows) != 1 {
			t.Fatalf("rows: %+v %v", rows, err)
		}
		return rows[0].LastError
	}
	said["last_error"] = last()
	if _, err := (&Admin{Set: set}).Test(ctx, id); err != nil {
		said["Test"] = err.Error()
	}
	said["last_error of the test"] = last()
	_, err = set.Download(ctx, indexer.Release{Title: "Il Film", Indexer: "Tracker finto" + indexer.EmbeddedSuffix, DownloadURL: srv.URL + "/torrent/download/12." + token})
	if err == nil {
		t.Fatal("Download of a site down gave no error")
	}
	said["Download"] = err.Error()
	for where, text := range said {
		if strings.Contains(text, key) || strings.Contains(text, token) || strings.Contains(text, host+"/") {
			t.Errorf("%s says the address or the key: %q", where, text)
		}
		if !strings.Contains(text, host) {
			t.Errorf("%s = %q, want the host", where, text)
		}
	}
}
