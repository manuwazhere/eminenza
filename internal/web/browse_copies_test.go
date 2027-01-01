package web

import (
	"context"
	"html"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/manuwazhere/eminenza/internal/requests"
)

// comparingBrowser compares the copies when the test says so.
type comparingBrowser struct {
	*fakeBrowser
	step    chan func(requests.BrowseCopies) // what the queue does next; closed: over
	stopped chan struct{}                    // closed when the context of the work ends first
	once    sync.Once
}

func (b *comparingBrowser) CompareBrowsed(_ string, rows []requests.BrowseRow, to requests.BrowseCopies) (int, func(context.Context)) {
	return 1, func(ctx context.Context) {
		for {
			select {
			case f, ok := <-b.step:
				if !ok {
					return
				}
				f(to)
			case <-ctx.Done():
				b.once.Do(func() { close(b.stopped) }) // the others end with the server
				return
			}
		}
	}
}

var copiePollRe = regexp.MustCompile(`id="ctcopie" hx-get="([^"]*)" hx-trigger="every 4s"`)

func comparingPage(t *testing.T) (*env, *comparingBrowser, browserPage, string) {
	t.Helper()
	b := &comparingBrowser{fakeBrowser: newFakeBrowser(t, browseGroup{okStatus("MagnetoDue"), landmanRels()}), step: make(chan func(requests.BrowseCopies)), stopped: make(chan struct{})}
	e := newEnvWith(t, func(o *Options) { o.TorrentBrowser, o.Downloads = b, &addClient{fakeDownloads: &fakeDownloads{}} })
	pg := openPage(t, e, "/cerca-torrent?q=landman", nil)
	poll := pollOf(t, pg)
	b.openAll()
	eventually(t, "the end of the search", func() bool {
		pg.body = getRef(t, e, pg, poll, nil).page.body
		return !strings.Contains(pg.body, `id="trovati" hx-get`)
	})
	m := copiePollRe.FindStringSubmatch(pg.body)
	if m == nil || !strings.Contains(pg.body, "Confronto le copie: 0 di 1…") {
		t.Fatalf("no comparison in the last answer of the search:\n%s", pg.body)
	}
	return e, b, pg, html.UnescapeString(m[1])
}

// Message 610, 3: the page asks only how the comparison goes, the table never
// moves by itself; when two rows are one torrent it offers the new list.
func TestTheCopiesComparedAreOfferedNotShown(t *testing.T) {
	e, b, pg, poll := comparingPage(t)
	b.step <- func(to requests.BrowseCopies) {
		for i := range 3 { // the row of MagnetoDue has no hash
			if !to.Known(i) {
				to.Read(i, landmanHash)
			}
		}
		to.Tell(1, 1)
	}
	close(b.step)
	var part string
	eventually(t, "the end of the comparison", func() bool {
		part = getRef(t, e, pg, poll, map[string]string{"HX-Request": "true"}).page.body
		return !strings.Contains(part, "hx-trigger")
	})
	if strings.Contains(part, "<table") || !strings.Contains(part, "Trovate altre copie uguali.") {
		t.Fatalf("the answer is not the notice alone:\n%s", part)
	}
	m := regexp.MustCompile(`href="([^"]*)"[^>]*hx-target="#trovati"[^>]*>Aggiorna l'elenco`).FindStringSubmatch(part)
	if m == nil {
		t.Fatalf("no «Aggiorna l'elenco»:\n%s", part)
	}
	fresh := getRef(t, e, pg, m[1], nil).page.body
	if row := browseRowOf(t, fresh, landmanMD); !strings.Contains(row, ">"+landmanTPB+"<") {
		t.Errorf("the new list has them apart:\n%s", row)
	}
	if strings.Contains(fresh, "Trovate altre copie") || copiePollRe.MatchString(fresh) {
		t.Error("the new list still offers itself, or asks")
	}
}

// A new search, and «Pulisci», stop the comparison of the search before.
func TestANewSearchAndPulisciStopTheComparison(t *testing.T) {
	for name, act := range map[string]func(e *env){
		"new search": func(e *env) { e.get("/cerca-torrent?q=altro") },
		"pulisci":    func(e *env) { mustStatus(t, e.post("/cerca-torrent/pulisci", nil), http.StatusSeeOther) },
	} {
		e, b, _, _ := comparingPage(t)
		act(e)
		eventually(t, name, func() bool {
			select {
			case <-b.stopped:
				return true
			default:
				return false
			}
		})
	}
}
