package integrated

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
)

// A key of the user in the path of the download link of a site (message
// 488): the release that leaves the set has it nowhere (its download link
// is sealed, its GUID and its page carry no key), and Download opens the
// link and gets the magnet behind it. A link sealed with another key is an
// error, never a request.
func TestTheKeyInThePathOfTheLinkStaysInTheIndexer(t *testing.T) {
	const key = "chiave0123456789abcdef"
	var downloads int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/cerca/"):
			w.Write([]byte(listPage))
		case r.URL.Path == "/t/"+key+"/1":
			downloads++
			w.Write([]byte(detailPage))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	def := string(definition(t))
	def = strings.Replace(def, "search:\n", "settings:\n  - name: passkey\n    type: text\n    label: Passkey\n\nsearch:\n", 1)
	def = strings.Replace(def, "    download:\n      selector: a.nome\n      attribute: href\n", "    download:\n      text: \"{{ .Config.sitelink }}t/{{ .Config.passkey }}/1\"\n", 1)
	if !strings.Contains(def, ".Config.passkey") {
		t.Fatal("definition not changed")
	}
	st := openStore(t)
	add(t, st, &site{srv: srv}, "finto", []byte(def), func(ix *store.Indexer) {
		ix.BaseURL = srv.URL + "/"
		ix.Settings = map[string]string{"passkey": key}
	})
	sealer, err := indexer.LoadSealer(filepath.Join(t.TempDir(), "link.key"))
	if err != nil {
		t.Fatal(err)
	}
	set := New(Options{Store: st, Suffix: indexer.EmbeddedSuffix, Sealer: sealer})
	rels, _, err := set.Search(context.Background(), film)
	if err != nil || len(rels) != 1 {
		t.Fatalf("search: %+v %v", rels, err)
	}
	r := rels[0]
	for name, v := range map[string]string{"id": r.ID(), "guid": r.GUID, "details": r.Details, "download": r.DownloadURL, "magnet": r.MagnetURL, "string": r.String()} {
		if strings.Contains(v, key) {
			t.Errorf("%s has the key: %q", name, v)
		}
	}
	if !indexer.Sealed(r.DownloadURL) || r.Details != srv.URL+"/t/1" || r.GUID != r.Details {
		t.Errorf("release %+v: want the link sealed, the page as GUID", r)
	}
	pl, err := set.Download(context.Background(), r)
	if err != nil || !strings.HasPrefix(pl.Magnet, "magnet:?xt=urn:btih:0011") || downloads != 1 {
		t.Fatalf("download: %+v %v (%d requests to the link)", pl, err, downloads)
	}

	other, err := indexer.LoadSealer(filepath.Join(t.TempDir(), "link.key"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = New(Options{Store: st, Suffix: indexer.EmbeddedSuffix, Sealer: other}).Download(context.Background(), r)
	if !errors.Is(err, indexer.ErrSealedLink) || downloads != 1 {
		t.Errorf("download with another key: %v (%d requests)", err, downloads)
	}
}
