package web

import (
	"encoding/json"
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/view"
)

// The bar of the Download section says the port of the peers with its
// transports and the free space of the disk of the downloads, in the page
// and in its refresh (the fields the script updates by data-t). The free
// space is in the first line, in place of the time of the reading (R6, 29
// November): "33,71 GiB liberi", and nothing when it is not known.
func TestDownloadBarSaysThePortAndTheFreeSpace(t *testing.T) {
	f := &fakeDownloads{}
	e := dlEnv(t, f)
	f.items = someTorrents(e.now)
	f.stats = &view.EngineStats{DHT: true, DHTNodes: 3, LastIncoming: e.now.Add(-time.Minute), Port: 36001, UTP: true, Free: 36_200_000_000, FreeKnown: true}
	w := e.get("/download")
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, `<span data-t="port">porta 36001 (TCP&#43;uTP)</span>`,
		`<span class="free" title="Spazio libero sul disco dei download" data-t="free">33,71 GiB liberi</span>`)
	mustNotContain(t, w, "aggiornato alle", `data-t="at"`, ">libero ")
	// The first line: ↓, ↑, the brake, the free space; the third has no free space.
	page := body(w)
	speed := page[strings.Index(page, `class="dlline dlspeed"`):strings.Index(page, `class="dlline dlload"`)]
	last := -1
	for _, part := range []string{`data-t="down"`, `data-t="up"`, `id="dl-brake"`, `data-t="free"`} {
		i := strings.Index(speed, part)
		if i <= last {
			t.Errorf("the first line of the bar has %s out of place (or not at all):\n%s", part, speed)
		}
		last = i
	}
	if n := strings.Count(page, `data-t="free"`); n != 1 {
		t.Errorf("the free space is %d times in the page", n)
	}
	code, data, _ := getJSON(t, e, "/download/dati")
	if code != http.StatusOK || data.Totals.Port != "porta 36001 (TCP+uTP)" || data.Totals.Free != "33,71 GiB liberi" {
		t.Errorf("JSON %d: %+v", code, data.Totals)
	}
	// Not known, and with qBittorrent (no statistics of an engine): nothing, the span hidden.
	f.stats.FreeKnown = false
	if _, data, _ = getJSON(t, e, "/download/dati"); data.Totals.Free != "" {
		t.Errorf("free space not known: %q", data.Totals.Free)
	}
	w = e.get("/download")
	mustContain(t, w, `data-t="free" hidden></span>`)
	mustNotContain(t, w, "spazio non disponibile")
	f.stats = nil
	mustContain(t, e.get("/download"), `data-t="free" hidden></span>`)
}

// The refresh of the bar is the one of downloads.js: it writes the free
// space from the field of the JSON the server sends into the span the
// page has, and hides the span while the field is empty, shows it again
// when it is not. The time of the reading is no longer written.
func TestDownloadBarScriptShowsAndHidesTheFreeSpace(t *testing.T) {
	src, err := os.ReadFile("static/downloads.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(src)
	m := regexp.MustCompile(`var free = app\.querySelector\('\[data-t="([a-z]+)"\]'\);\s*if \(free\) \{ setText\(free, t\.([a-zA-Z]+) \|\| ""\); free\.hidden = !t\.([a-zA-Z]+); \}`).FindStringSubmatch(js)
	if m == nil {
		t.Fatal("downloads.js does not write and hide the free space")
	}
	selector, field, hiddenBy := m[1], m[2], m[3]
	if field != hiddenBy {
		t.Errorf("the script writes t.%s and hides by t.%s", field, hiddenBy)
	}
	if strings.Contains(js, `[data-t="at"]`) || strings.Contains(js, "data.at") {
		t.Error("the script still writes the time of the reading")
	}
	// The span the script asks for is in the page, and the field it reads is the one of the JSON.
	f := &fakeDownloads{}
	e := dlEnv(t, f)
	f.items = someTorrents(e.now)
	f.stats = &view.EngineStats{Free: 36_200_000_000, FreeKnown: true}
	mustContain(t, e.get("/download"), `data-t="`+selector+`">33,71 GiB liberi</span>`)
	raw, err := json.Marshal(view.DownloadTotals{Free: "33,71 GiB liberi"})
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	if fields[field] != "33,71 GiB liberi" {
		t.Errorf("the script reads t.%s, the JSON of the totals has %s", field, raw)
	}
	// Both ways: the field empty when not known (hidden), full when known (shown).
	f.stats.FreeKnown = false
	if _, data, _ := getJSON(t, e, "/download/dati"); data.Totals.Free != "" {
		t.Errorf("not known: %q, want empty (hidden by the script)", data.Totals.Free)
	}
	f.stats.FreeKnown = true
	if _, data, _ := getJSON(t, e, "/download/dati"); data.Totals.Free != "33,71 GiB liberi" {
		t.Errorf("known again: %q", data.Totals.Free)
	}
}

// Every field of the status bar the page marks with data-t is written by the
// refresh: the keys the script iterates (or the free space it handles apart)
// cover each data-t of the footer, and each key is a field of the JSON of
// the totals. The port text once stayed the one of the first load.
func TestDownloadBarScriptRefreshesEveryField(t *testing.T) {
	src, err := os.ReadFile("static/downloads.js")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`var t = data\.totals \|\| \{\};\s*\[([^\]]*)\]\.forEach`).FindStringSubmatch(string(src))
	if m == nil {
		t.Fatal("downloads.js does not iterate the keys of the totals")
	}
	keys := map[string]bool{"free": true} // written and hidden apart
	for _, k := range regexp.MustCompile(`"([a-zA-Z]+)"`).FindAllStringSubmatch(m[1], -1) {
		keys[k[1]] = true
	}
	f := &fakeDownloads{}
	e := dlEnv(t, f)
	f.items = someTorrents(e.now)
	f.stats = &view.EngineStats{DHT: true, Port: 36001, UTP: true}
	page := body(e.get("/download"))
	foot := page[strings.Index(page, `class="dlline dlspeed"`):]
	raw, err := json.Marshal(view.DownloadTotals{})
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	found := regexp.MustCompile(`data-t="([a-zA-Z]+)"`).FindAllStringSubmatch(foot, -1)
	if len(found) == 0 {
		t.Fatal("no data-t in the status bar")
	}
	for _, f := range found {
		if !keys[f[1]] {
			t.Errorf("the status bar has data-t=%q that the refresh never writes", f[1])
		}
		if _, ok := fields[f[1]]; !ok {
			t.Errorf("data-t=%q is not a field of the JSON of the totals: %s", f[1], raw)
		}
	}
}
