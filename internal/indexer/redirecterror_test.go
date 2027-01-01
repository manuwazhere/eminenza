package indexer

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/svcerr"
)

// Prowlarr sends to the site for the file, and the site does not answer, or the
// address cannot be used: the error does not say the address, which has the
// passkey of the user, and does not say that Prowlarr is down (review of
// message 548, 6).
func TestAFailedRedirectSaysNoPasskey(t *testing.T) {
	const secret = "PASSKEYSEGRETA"
	off := httptest.NewServer(http.NotFoundHandler())
	off.Close()
	for name, to := range map[string]string{
		"the site is down":          off.URL + "/get/7?passkey=" + secret,
		"the passkey in the path":   off.URL + "/get/" + secret + "/7.torrent",
		"an address that is broken": "https://tracker.example/get/%zz?passkey=" + secret,
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", to)
			w.WriteHeader(http.StatusFound)
		}))
		defer srv.Close()
		p, err := NewProwlarr(ProwlarrOptions{URL: srv.URL, APIKey: apiKey, Prefer: PreferTorrent})
		if err != nil {
			t.Fatal(err)
		}
		_, err = p.Download(context.Background(), Release{Title: "x", DownloadURL: srv.URL + "/1/download?link=abc"})
		if err == nil || strings.Contains(err.Error(), secret) {
			t.Errorf("%s: %v", name, err)
		}
		if msg, isSvc := svcerr.Message(err); isSvc && strings.HasPrefix(to, off.URL) {
			t.Errorf("%s: blames Prowlarr: %s", name, msg)
		}
		pl, err := p.Download(context.Background(), Release{Title: "x", DownloadURL: srv.URL + "/1/download?link=abc", MagnetURL: "magnet:?xt=urn:btih:" + strings.Repeat("a", 40)})
		if err != nil || pl.TorrentErr == nil || strings.Contains(pl.TorrentErr.Error(), secret) {
			t.Errorf("%s, with a magnet: %+v, %v", name, pl, err)
		}
	}
}
