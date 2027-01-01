package web

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/view"
)

// The case of the user (message 610): one torrent under two names, and the
// site of one gives the hash only with the magnet.
const (
	landmanMD   = "Landman [2024] s02 YG"
	landmanTPB  = "Landman.2024.s02.1080p.WEB-DL.H.264.Dual.YG⭐"
	landmanHash = "ea4906e94e5319f5bda792dba9fc01683aff97b1"
)

func landmanRels() []indexer.Release {
	rel := func(ix, title string, size int64, hash string) indexer.Release {
		r := browseRel(ix, title, 10, time.Hour, time.Now(), 5000)
		r.Size, r.InfoHash = size, hash
		r.GUID = "https://" + url.PathEscape(ix) + ".example/" + url.PathEscape(title)
		return r
	}
	return []indexer.Release{
		rel("MagnetoDue", landmanMD, 31879395410, ""),
		rel("The Pirate Bay", landmanTPB, 31872569989, strings.ToUpper(landmanHash)),
		rel("The Pirate Bay", "Landman.2024.S01.1080p.WEB.H264-ALTRO", 20e9, heatHash),
	}
}

func magnetOf(hash string) func(indexer.Release) indexer.Payload {
	return func(indexer.Release) indexer.Payload {
		return indexer.Payload{Magnet: "magnet:?xt=urn:btih:" + hash}
	}
}

// browseRowOf is the row of the table that has a title, its lead or a copy.
func browseRowOf(t *testing.T, page, title string) string {
	t.Helper()
	for _, r := range rowRe2.FindAllString(page, -1) {
		if strings.Contains(r, ">"+title+"<") {
			return r
		}
	}
	t.Fatalf("no row with %q in\n%s", title, page)
	return ""
}

// The hash «Scarica» reads stays in the search: back on the page the two
// names are one row, already in the client, and the form of the page as it
// was asks nothing of the site again.
func TestTheHashScaricaReadsJoinsTheCopies(t *testing.T) {
	b := newFakeBrowser(t, browseGroup{okStatus("MagnetoDue"), landmanRels()})
	b.payload = magnetOf(landmanHash)
	fd := &fakeDownloads{}
	c := &addClient{fakeDownloads: fd}
	e := getEnv(t, b, c)
	pg := dlSearchPage(t, e, b)
	if n := len(rowRe2.FindAllString(pg.body, -1)); n != 3 {
		t.Fatalf("%d rows before, want 3", n)
	}
	f := dlFormOf(t, scaricaForms(t, pg.body), pg, landmanMD)
	mustStatus(t, sendForm(t, e, pg, f, false), http.StatusSeeOther)
	fd.mu.Lock()
	fd.items = append(fd.items, view.DownloadItem{T: download.Torrent{Hash: landmanHash, Name: landmanMD}})
	fd.mu.Unlock()

	back := openPage(t, e, "/cerca-torrent", nil)
	if n := len(rowRe2.FindAllString(back.body, -1)); n != 2 {
		t.Errorf("%d rows after, want 2", n)
	}
	row := browseRowOf(t, back.body, landmanMD)
	if !strings.Contains(row, ">"+landmanTPB+"<") || !strings.Contains(row, "2 copie") {
		t.Errorf("the two names are not one row:\n%s", row)
	}
	if strings.Contains(row, `class="scarica"`) || !strings.Contains(row, "già nei Download") {
		t.Errorf("the row still offers «Scarica»:\n%s", row)
	}

	// The page of before, still on the screen: its form.
	w := sendForm(t, e, pg, f, true)
	mustStatus(t, w, http.StatusOK)
	if got := w.Header().Get("HX-Redirect"); !strings.HasSuffix(got, "download") {
		t.Errorf("second click goes to %q", got)
	}
	if n := len(b.fetchedCopy()); n != 1 {
		t.Errorf("the site was asked %d times, want 1", n)
	}
	if n := len(c.adds()); n != 1 {
		t.Errorf("%d adds, want 1", n)
	}
}

// Also when the client does not take the torrent; and a torrent taken away
// since is downloaded again as the first time, with the release as the
// indexer gave it.
func TestTheHashStaysWhenTheAddFails(t *testing.T) {
	b := newFakeBrowser(t, browseGroup{okStatus("MagnetoDue"), landmanRels()})
	b.payload = magnetOf(landmanHash)
	c := &addClient{fakeDownloads: &fakeDownloads{}, fail: errors.New("no")}
	e := getEnv(t, b, c)
	pg := dlSearchPage(t, e, b)
	f := dlFormOf(t, scaricaForms(t, pg.body), pg, landmanMD)
	w := sendForm(t, e, pg, f, true)
	mustStatus(t, w, http.StatusBadGateway)
	if row := browseRowOf(t, body(w), landmanMD); !strings.Contains(row, ">"+landmanTPB+"<") {
		t.Errorf("not joined after an add that failed:\n%s", row)
	}
	c.amu.Lock()
	c.fail = nil
	c.amu.Unlock()
	w = sendForm(t, e, pg, f, true)
	mustStatus(t, w, http.StatusOK)
	got := b.fetchedCopy()
	if len(got) != 2 || got[1].Title != landmanMD || got[1].InfoHash != "" {
		t.Errorf("fetched %+v, want the same release twice, as its indexer gave it", got)
	}
}

// A hash read while other indexers still answer is not lost with their
// releases.
func TestTheHashReadDuringTheSearchStays(t *testing.T) {
	rels := landmanRels()
	b := newFakeBrowser(t, browseGroup{okStatus("MagnetoDue"), rels[:1]}, browseGroup{okStatus("The Pirate Bay"), rels[1:]})
	b.payload = magnetOf(landmanHash)
	e := getEnv(t, b, &addClient{fakeDownloads: &fakeDownloads{}})
	pg := openPage(t, e, "/cerca-torrent?q=landman", nil)
	b.open(0)
	poll := pollOf(t, pg)
	eventually(t, "the first indexer", func() bool {
		pg.body = getRef(t, e, pg, poll, nil).page.body
		return strings.Contains(pg.body, ">"+landmanMD+"<")
	})
	mustStatus(t, sendForm(t, e, pg, dlFormOf(t, scaricaForms(t, pg.body), pg, landmanMD), true), http.StatusOK)
	b.openAll()
	pg = settle(t, e, pg, poll)
	if row := browseRowOf(t, pg.body, landmanMD); !strings.Contains(row, ">"+landmanTPB+"<") {
		t.Errorf("not joined when the other indexer came:\n%s", row)
	}
}

// Back from the Download page may make the same search again: the hash read
// is there too.
func TestTheHashReadIsThereInTheNextSearch(t *testing.T) {
	b := newFakeBrowser(t, browseGroup{okStatus("MagnetoDue"), landmanRels()})
	b.payload = magnetOf(landmanHash)
	e := getEnv(t, b, &addClient{fakeDownloads: &fakeDownloads{}})
	pg := dlSearchPage(t, e, b)
	mustStatus(t, sendForm(t, e, pg, dlFormOf(t, scaricaForms(t, pg.body), pg, landmanMD), true), http.StatusOK)
	pg = dlSearchPage(t, e, b)
	if row := browseRowOf(t, pg.body, landmanMD); !strings.Contains(row, ">"+landmanTPB+"<") {
		t.Errorf("not joined in the search made again:\n%s", row)
	}
	if n := len(b.fetchedCopy()); n != 1 {
		t.Errorf("the site was asked %d times", n)
	}
}
