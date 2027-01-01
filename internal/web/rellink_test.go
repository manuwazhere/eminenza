package web

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
)

// relLinkRe is the link of a row to the page of the release on its
// indexer, right after the name.
func relLinkOf(page, title string) (href string, n int) {
	re := regexp.MustCompile(`<span class="reltitle">` + regexp.QuoteMeta(title) + ` <a class="rellink" href="([^"]*)" target="_blank" rel="noopener noreferrer" title="[^"]*" aria-label="Pagina della release sull'indexer \(scheda nuova\)">↗</a></span>`)
	m := re.FindAllStringSubmatch(page, -1)
	if len(m) == 0 {
		return "", 0
	}
	return m[0][1], len(m)
}

// «Release trovate»: the name of a row saved with the page of its release
// has the link, in a tab of its own with no opener and no referrer; a row
// without one (saved before schema 27, or with no page) and a value that is
// not an http or https address have none.
func TestReleasesLinkToThePageOfTheIndexer(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	rows := []store.FoundRelease{
		{ReleaseID: "hash:" + hash40("a"), Status: store.FoundAccepted, Title: "Film.2001.iTA.1080p-A", Size: 1 << 30, Seeders: 5, Score: 100, FoundAt: e.now, Details: "https://alfa.example/torrent/1/Film-A/?x=1&y=2"},
		{ReleaseID: "hash:" + hash40("b"), Status: store.FoundRejected, Reason: "punteggio -9900 sotto il minimo 1", ReasonCode: "score_non_ita", Title: "Film.2001.ENG-B", FoundAt: e.now, Details: "http://lime.example/b.html"},
		{ReleaseID: "hash:" + hash40("c"), Status: store.FoundAccepted, Title: "Film.2001.iTA.720p-C", Size: 1 << 30, Seeders: 5, Score: 100, FoundAt: e.now},
		{ReleaseID: "hash:" + hash40("d"), Status: store.FoundAccepted, Title: "Film.2001.iTA.720p-D", Size: 1 << 30, Seeders: 5, Score: 100, FoundAt: e.now, Details: "javascript:alert(1)"},
	}
	if err := e.st.ReplaceFound(context.Background(), r.ID, 0, 0, rows); err != nil {
		t.Fatal(err)
	}
	w := e.get(fmt.Sprintf("/richieste/%d/release", r.ID))
	mustStatus(t, w, http.StatusOK)
	page := body(w)
	for _, c := range []struct{ title, href string }{
		{"Film.2001.iTA.1080p-A", "https://alfa.example/torrent/1/Film-A/?x=1&amp;y=2"},
		{"Film.2001.ENG-B", "http://lime.example/b.html"},
	} {
		if href, n := relLinkOf(page, c.title); href != c.href || n != 1 {
			t.Errorf("%s: link %q (%d), want %q once", c.title, href, n, c.href)
		}
	}
	for _, title := range []string{"Film.2001.iTA.720p-C", "Film.2001.iTA.720p-D"} {
		if !strings.Contains(page, `<span class="reltitle">`+title+`</span>`) {
			t.Errorf("%s: the name is not alone", title)
		}
	}
	if strings.Contains(page, "javascript:") || strings.Contains(page, "ZgotmplZ") {
		t.Error("the value that is not an address reached the page")
	}
	if n := strings.Count(page, `class="rellink"`); n != 2 {
		t.Errorf("%d links, want 2", n)
	}
}

// «Cerca torrent»: the same link from the release the indexer gave, none
// for one with no page or with a value not allowed.
func TestBrowseLinksToThePageOfTheIndexer(t *testing.T) {
	e0 := time.Now()
	good := browseRel("alpha", "Heat.1995.1080p.ITA-A", 5, time.Hour, e0)
	good.Details = "https://tracker.example/details/1"
	none := browseRel("alpha", "Heat.1995.720p.ITA-B", 5, time.Hour, e0)
	bad := browseRel("alpha", "Heat.1995.2160p.ITA-C", 5, time.Hour, e0)
	bad.Details = "data:text/html,x"
	b := newFakeBrowser(t, browseGroup{okStatus("alpha"), []indexer.Release{good, none, bad}})
	e := browseEnv(t, b)
	e.now = e0
	pg := openPage(t, e, "/cerca-torrent?q=heat", nil)
	poll := pollOf(t, pg)
	b.openAll()
	done := settle(t, e, pg, poll)
	if href, n := relLinkOf(done.body, good.Title); href != good.Details || n != 1 {
		t.Errorf("%s: link %q (%d), want %q once", good.Title, href, n, good.Details)
	}
	for _, title := range []string{none.Title, bad.Title} {
		if !strings.Contains(done.body, `<span class="reltitle">`+title+`</span>`) {
			t.Errorf("%s: the name is not alone", title)
		}
	}
	if n := strings.Count(done.body, `class="rellink"`); n != 1 {
		t.Errorf("%d links, want 1", n)
	}
}
