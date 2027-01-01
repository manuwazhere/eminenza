package indexer

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

// A magnet of Prowlarr can have the passkey of the user in a tracker: it
// leaves the indexer sealed, and Download gives it back.
func TestProwlarrMagnetsAreSealed(t *testing.T) {
	const magnet = "magnet:?xt=urn:btih:00112233445566778899aabbccddeeff00112233&tr=https%3A%2F%2Ft.example%2Fp4sskey%2Fannounce"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `<rss xmlns:torznab="http://torznab.com/schemas/2015/feed"><channel><item><title>Il Film 2024</title><guid>g</guid>
<torznab:attr name="magneturl" value="%s"/></item></channel></rss>`, strings.ReplaceAll(magnet, "&", "&amp;"))
	}))
	defer srv.Close()
	sealer, err := LoadSealer(filepath.Join(t.TempDir(), "link.key"))
	if err != nil {
		t.Fatal(err)
	}
	p, err := NewProwlarr(ProwlarrOptions{URL: srv.URL, APIKey: "k", Sealer: sealer})
	if err != nil {
		t.Fatal(err)
	}
	rs, _, _, _, err := p.torznab(context.Background(), IndexerInfo{ID: 1, Name: "x"}, nil)
	if err != nil || len(rs) != 1 || !Sealed(rs[0].MagnetURL) || strings.Contains(fmt.Sprintf("%+v", rs[0]), "p4sskey") {
		t.Fatalf("%v, %+v", err, rs)
	}
	if pl, err := p.Download(context.Background(), rs[0]); err != nil || pl.Magnet != magnet {
		t.Errorf("download %+v, %v", pl, err)
	}
}
