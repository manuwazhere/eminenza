package web

import (
	"errors"
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/view"
)

// The panel of a torrent, by tab: each tab shows its own part, with the
// counts in the names of the tabs and the current one marked; an unknown
// tab is Generale; a tab with nothing says so. The fragment (htmx, the
// panel under the list) and the page (a phone, no script) are the same
// panel; the script asks the tab by the same parameter.
func TestDetailTabs(t *testing.T) {
	f := &fakeDownloads{}
	e := dlEnv(t, f)
	f.items = someTorrents(e.now)
	f.detail = map[string]view.DownloadDetailInput{hashOf('a'): {
		Files:    []download.File{{Name: "Rosa/rosa.mkv", Size: 4e9, Progress: .5, Wanted: true}},
		Peers:    []view.PeerInput{{Addr: "192.0.2.1:6881", Source: "Tr"}, {Addr: "192.0.2.2:6881", Source: "I"}},
		Trackers: []download.Tracker{{URL: "udp://tracker.example:1337/announce", State: download.TrackerUnresolved}},
		Pieces:   []view.PieceRun{{State: view.PieceDone, Length: 1}, {State: view.PieceMissing, Length: 1}},
	}}
	tabOf := regexp.MustCompile(`data-tab="([a-z]+)" aria-current="page"`)
	for _, c := range []struct {
		scheda, tab string
		want        []string
	}{
		{"", "generale", []string{`<dl class="kv">`, "<dt>Richiesta</dt><dd>Il nome della rosa (1986)</dd>", "<dt>Ruolo</dt><dd>di una richiesta</dd>"}},
		{"generale", "generale", []string{"<dt>Stato</dt><dd>in download</dd>"}},
		{"file", "file", []string{"Rosa/rosa.mkv", "<td>3,72 GiB</td>", `<span class="prog">50,0%</span>`}},
		{"peer", "peer", []string{"<code>192.0.2.1:6881</code></th>", `<td class="c-origine">tracker</td>`, `<td class="c-origine">connessione in entrata</td>`}},
		{"tracker", "tracker", []string{"<code>udp://tracker.example:1337/announce</code>", "nome non risolto, riprovo"}},
		{"boh", "generale", []string{`<dl class="kv">`}},
	} {
		for _, header := range []map[string]string{htmx, nil} {
			w := e.do(http.MethodGet, "/download/t/"+hashOf('a')+"?scheda="+c.scheda, nil, header)
			mustStatus(t, w, http.StatusOK)
			b := body(w)
			if m := tabOf.FindStringSubmatch(b); m == nil || m[1] != c.tab {
				t.Errorf("scheda %q: current tab %v, want %s", c.scheda, m, c.tab)
			}
			mustContain(t, w, append(c.want, `data-tab="`+c.tab+`"`, `>File <span class="count">1</span>`, `>Peer <span class="count">2</span>`,
				`>Tracker <span class="count">1</span>`, `<svg class="pieces"`)...)
			if header != nil && w.Header().Get("Cache-Control") != "no-store" {
				t.Errorf("fragment of the panel cached: %q", w.Header().Get("Cache-Control"))
			}
			if header == nil && !strings.Contains(b, "<title>") {
				t.Errorf("scheda %q: the page of a phone is not a page", c.scheda)
			}
		}
	}

	// The column of the sources is titled «Origine», not «Trovato con».
	{
		w := e.do(http.MethodGet, "/download/t/"+hashOf('a')+"?scheda=peer", nil, htmx)
		mustContain(t, w, `<th scope="col" class="c-origine">Origine</th>`)
		if strings.Contains(body(w), "Trovato con") {
			t.Errorf("the old header of the sources is still there")
		}
	}

	// Nothing to show: each tab says so.
	for scheda, want := range map[string]string{"file": "Nessun file ancora: arrivano con i metadati.", "peer": "Nessun peer collegato.",
		"tracker": "Nessun tracker: i peer arrivano da DHT e PEX."} {
		mustContain(t, e.do(http.MethodGet, "/download/t/"+hashOf('b')+"?scheda="+scheda, nil, htmx), want)
	}

	// The script asks the tab open by the same parameter.
	src, err := os.ReadFile("static/downloads.js")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(src), `withTimeout("download/t/" + h + "?scheda=" + encodeURIComponent(openTab)`) {
		t.Error("downloads.js does not ask the panel with ?scheda=")
	}
}

// The panel of a retiring torrent offers «Rimuovi subito…», which opens
// the plan of that removal and removes nothing by itself; the others «Elimina…». A hash not valid, a torrent gone, an
// engine that does not answer: each its answer.
func TestDetailOfRetiringAndErrors(t *testing.T) {
	f := &fakeDownloads{}
	e := dlEnv(t, f)
	f.items = someTorrents(e.now)
	w := e.do(http.MethodGet, "/download/t/"+hashOf('c'), nil, htmx)
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, `href="download/elimina?h=`+hashOf('c')+`">Rimuovi subito…</a>`, "in semina fino al minimo")
	mustNotContain(t, w, "Elimina…", `action="download/elimina"`)
	mustContain(t, e.do(http.MethodGet, "/download/t/"+hashOf('b'), nil, htmx), "Elimina…")

	mustStatus(t, e.do(http.MethodGet, "/download/t/zzz", nil, htmx), http.StatusBadRequest)
	mustStatus(t, e.do(http.MethodGet, "/download/t/"+hashOf('e'), nil, htmx), http.StatusNotFound)
	f.detailErr = errors.New("the engine did not answer in time")
	mustStatus(t, e.do(http.MethodGet, "/download/t/"+hashOf('a'), nil, htmx), http.StatusServiceUnavailable)
}
