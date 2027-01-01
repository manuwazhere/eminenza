package web

import (
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/download"
)

var (
	dladdFormRe = regexp.MustCompile(`<form class="torrentform" method="post" action="([^"]*)"`)
	baseHrefRe  = regexp.MustCompile(`<base href="([^"]*)">`)
)

// «Aggiungi torrent» says in words that the client did not take a torrent
// (it is there already), as «Cerca torrent» does, and keeps the generic
// words for any other failure. The form is sent as the markup says: its
// address (against the base of the page) and its field names.
func TestAddTorrentByHandSaysTheClientRefusedIt(t *testing.T) {
	c := &addClient{fakeDownloads: &fakeDownloads{}}
	e := newEnvWith(t, func(o *Options) {
		o.Config.Downloader = config.DownloaderEmbedded
		o.Downloads = c
	})
	page := e.get("/download/aggiungi")
	mustStatus(t, page, http.StatusOK)
	fm := dladdFormRe.FindStringSubmatch(body(page))
	bm := baseHrefRe.FindStringSubmatch(body(page))
	if fm == nil || bm == nil {
		t.Fatalf("no form or base in the page:\n%s", body(page))
	}
	mustContain(t, page, `name="link"`, `enctype="multipart/form-data"`)
	pageURL, _ := url.Parse("http://arr.lan:8787/download/aggiungi")
	base, err := pageURL.Parse(html.UnescapeString(bm[1]))
	if err != nil {
		t.Fatal(err)
	}
	target, err := base.Parse(html.UnescapeString(fm[1]))
	if err != nil {
		t.Fatal(err)
	}
	send := func(fail error) *httpResult {
		c.fail = fail
		w := e.postMultipart(target.RequestURI(), map[string]string{"link": "magnet:?xt=urn:btih:" + heatHash}, nil)
		return &httpResult{code: w.Code, body: html.UnescapeString(body(w))}
	}

	r := send(fmt.Errorf("add torrent %s: already there: %w", heatHash, download.ErrRejected))
	if r.code != http.StatusBadGateway {
		t.Errorf("status = %d, want 502", r.code)
	}
	mustContainText(t, r.body, "Il torrent non è stato aggiunto: il client non l'ha accettato: forse è già nei Download.")
	mustNotContainText(t, r.body, "errore del motore")

	r = send(errors.New("boom"))
	mustContainText(t, r.body, "Il torrent non è stato aggiunto: errore del motore (vedi il log).")
	mustNotContainText(t, r.body, "forse è già nei Download")
}

type httpResult struct {
	code int
	body string
}

func mustContainText(t *testing.T, got, want string) {
	t.Helper()
	if !strings.Contains(got, want) {
		t.Errorf("page lacks %q:\n%s", want, got)
	}
}

func mustNotContainText(t *testing.T, got, bad string) {
	t.Helper()
	if strings.Contains(got, bad) {
		t.Errorf("page has %q:\n%s", bad, got)
	}
}
