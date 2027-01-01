package requests

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/manuwazhere/eminenza/internal/catalog"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/integrated"
	"github.com/manuwazhere/eminenza/internal/store"
)

// A release saved from Prowlarr, chosen once the integrated indexers search
// alone (INDEXERS=embedded; message 603, 3): the person is told to search
// again. Nothing is asked, neither to the address of Prowlarr nor to the site
// of the integrated indexer with the same name, not even a login; the release
// is not discarded, and nothing is sent.
func TestChooseAReleaseSavedFromProwlarrWithTheIntegratedAlone(t *testing.T) {
	integrated.AllowLocalSites(t)
	var asked atomic.Int32
	count := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { asked.Add(1); http.NotFound(w, r) })
	site, prowlarr := httptest.NewServer(count), httptest.NewServer(count)
	t.Cleanup(site.Close)
	t.Cleanup(prowlarr.Close)
	b, err := os.ReadFile("../integrated/testdata/finto-login.yml")
	if err != nil {
		t.Fatal(err)
	}
	def := []byte(strings.Replace(string(b), "https://finto-login.example/", site.URL+"/", 1))
	sealer, err := indexer.LoadSealer(filepath.Join(t.TempDir(), "link.key"))
	if err != nil {
		t.Fatal(err)
	}
	link := prowlarr.URL + "/1/download?link=abc&file=x"
	for name, c := range map[string]struct{ indexer, download, magnet string }{
		"same name as an integrated one": {"Tracker finto", link, ""},
		"only on Prowlarr":               {"Un altro", link, ""},
		"with a magnet of Prowlarr too":  {"Tracker finto", link, sealer.Seal(link)},
		"a magnet of Prowlarr alone":     {"Tracker finto", "", sealer.Seal(link)},
	} {
		t.Run(name, func(t *testing.T) {
			e := newAdoptEnv(t)
			ctx := context.Background()
			if _, err := e.st.AddIndexer(ctx, store.Indexer{DefID: "finto-login", Origin: "catalog", Schema: 11, DefSHA: catalog.BlobSHA(def), DefYAML: def,
				Name: "Tracker finto", BaseURL: site.URL, Enabled: true, Settings: map[string]string{"username": "mario", "password": "segreta"}}); err != nil {
				t.Fatal(err)
			}
			r := rel("Il.Nome.Della.Rosa.1986.1080p.BluRay.x264.ITA-GRP", 4*gib, 10)
			if err := e.st.ReplaceFound(ctx, e.movie.ID, 0, 0, []store.FoundRelease{{ReleaseID: r.ID(), Status: store.FoundAccepted, Title: r.Title, Indexer: c.indexer,
				DownloadURL: c.download, MagnetURL: c.magnet, Size: r.Size, Score: 100}}); err != nil {
				t.Fatal(err)
			}
			e.svc.Indexer = integrated.New(integrated.Options{Store: e.st, Sealer: sealer})
			_, err := e.svc.PlanChoose(ctx, ChooseRequest{RequestID: e.movie.ID, ReleaseID: r.ID()})
			var fe *FetchError
			if !errors.As(err, &fe) || !errors.Is(err, indexer.ErrOtherSource) {
				t.Errorf("err = %v, want ErrOtherSource", err)
			}
			if n := asked.Load(); n != 0 {
				t.Errorf("%d requests made", n)
			}
			if d, err := e.st.Discarded(ctx, e.movie.ID); err != nil || len(d) != 0 {
				t.Errorf("discarded %v, %v", d, err)
			}
			e.untouched(t)
		})
	}
}
