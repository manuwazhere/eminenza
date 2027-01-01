package web

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/view"
)

var reDLRow = regexp.MustCompile(`<tr data-h="([0-9a-f]+)"`)

// «Vai al download» beside the status of a request («Download» on a phone; it was «Dettagli», message 662) leads to the Download section with
// the torrents of that request only; it is there only when the request has
// a torrent in that list (R19, 30 November).
func TestDetailsOfARequestShowItsTorrents(t *testing.T) {
	f := &fakeDownloads{}
	e := dlEnv(t, f)
	r := e.addMovie()
	details := fmt.Sprintf(`<a class="btn ghost" href="download?richiesta=%d"><span class="wide">Vai al download</span><span class="narrow">Download</span></a>`, r.ID)

	// No torrent of the request in the list: no button (an engine of its
	// own: the reading of the list is shared for a second).
	{
		g := &fakeDownloads{items: []view.DownloadItem{{T: download.Torrent{Hash: hashOf('b'), Name: "debian-13.iso", Role: download.RoleManual, AddedAt: e.now}}}}
		e2 := dlEnv(t, g)
		if strings.Contains(e2.panelOf(e2.addMovie()), "Vai al download") {
			t.Error("«Vai al download» without a torrent of the request")
		}
	}

	// Two of the request, one of another, one by hand.
	mine := func(c byte, name string) view.DownloadItem {
		return view.DownloadItem{T: download.Torrent{Hash: hashOf(c), Name: name, Size: 1e9, Progress: .5, State: download.StateActive, Role: download.RoleManaged, AddedAt: e.now.Add(-time.Duration(c) * time.Minute)},
			RequestID: r.ID, RequestTitle: "Il nome della rosa (1986)"}
	}
	f.items = []view.DownloadItem{mine('a', "Rosa.A"), mine('c', "Rosa.C"),
		{T: download.Torrent{Hash: hashOf('d'), Name: "Altro", Role: download.RoleManaged, AddedAt: e.now}, RequestID: r.ID + 1, RequestTitle: "Altro (2000)"},
		{T: download.Torrent{Hash: hashOf('b'), Name: "debian-13.iso", Role: download.RoleManual, AddedAt: e.now}}}
	panel := e.panelOf(r)
	if at, table := strings.Index(panel, details), strings.Index(panel, `id="richiesta-tabella"`); at < 0 || at > table || strings.Count(panel, "download?richiesta=") != 1 {
		t.Fatalf("«Vai al download» is not on the line of the status, once:\n%s", panel)
	}

	// The page the button leads to: the two torrents of the request, the
	// chip of the request first and active, its link the whole list.
	page := body(e.get(fmt.Sprintf("/download?richiesta=%d", r.ID)))
	if got := reDLRow.FindAllStringSubmatch(page, -1); len(got) != 2 || got[0][1] == hashOf('b') || got[1][1] == hashOf('b') {
		t.Errorf("rows of the filtered list: %v, want the two of the request", got)
	}
	chip := `<li><a class="chip reqchip" href="download" aria-current="true" title="Mostra tutti i torrent">Richiesta: Il nome della rosa (1986) <span aria-hidden="true">✕</span><span class="sr"> (togli il filtro)</span></a></li>`
	if !strings.Contains(page, `<ul class="genrechips" id="dl-filter-row">`+chip) {
		t.Errorf("the chip of the request is not the first of the filters:\n%s", page)
	}
	if n := len(reDLRow.FindAllString(body(e.get("/download")), -1)); n != 4 {
		t.Errorf("the link of the chip, /download: %d rows, want 4", n)
	}
	// The other filters within the request: their links keep it, their counts are its.
	if !strings.Contains(page, fmt.Sprintf(`href="download?filtro=tutti&amp;richiesta=%d" data-filter="tutti" aria-current="true">Tutti <span class="count" data-count="tutti">2</span>`, r.ID)) {
		t.Error("the filter «Tutti» does not keep the request or does not count its torrents")
	}
	if !strings.Contains(page, fmt.Sprintf(`<input type="hidden" name="richiesta" value="%d">`, r.ID)) || !strings.Contains(page, fmt.Sprintf(`data-request="%d"`, r.ID)) {
		t.Error("the search or the script does not know the request")
	}

	// The refresh: the script sends the request with the other parameters.
	js, err := os.ReadFile("static/downloads.js")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`\[("filtro"[^\]]*)\]\.forEach\(function \(k\) \{\s*if \(q\.get\(k\)\)`).FindStringSubmatch(string(js))
	if m == nil || !strings.Contains(m[1], `"richiesta"`) {
		t.Fatalf("downloads.js does not keep the parameter richiesta: %v", m)
	}
	_, data, _ := getJSON(t, e, fmt.Sprintf("/download/dati?richiesta=%d&filtro=tutti", r.ID))
	if len(data.Rows) != 2 {
		t.Errorf("the refresh of the filtered list: %d rows, want 2", len(data.Rows))
	}
}

// With one torrent the page opens its detail as a click on it does: the
// script, told the request by the page, opens the only row (R19).
func TestDetailsOfARequestWithOneTorrentOpenIt(t *testing.T) {
	js, err := os.ReadFile("static/downloads.js")
	if err != nil {
		t.Fatal(err)
	}
	src := string(js)
	for _, part := range []string{
		`if (app.dataset.request) { openOnly(); }`,
		`var trs = rows.querySelectorAll("tr[data-h]");`,
		`if (trs.length !== 1) { return; }`,
		`if (!wide()) { location.replace("download/t/" + h); return; }`,
		`openDetail(h);`,
		`trs[0].scrollIntoView({ block: "nearest" });`,
	} {
		if !strings.Contains(src, part) {
			t.Errorf("downloads.js has no %q", part)
		}
	}
	f := &fakeDownloads{}
	e := dlEnv(t, f)
	r := e.addMovie()
	f.items = []view.DownloadItem{{T: download.Torrent{Hash: hashOf('a'), Name: "Rosa", Role: download.RoleManaged, AddedAt: e.now}, RequestID: r.ID, RequestTitle: "Il nome della rosa (1986)"}}
	page := body(e.get(fmt.Sprintf("/download?richiesta=%d", r.ID)))
	if n := len(reDLRow.FindAllString(page, -1)); n != 1 || !strings.Contains(page, fmt.Sprintf(`data-request="%d"`, r.ID)) {
		t.Errorf("the page of one torrent: %d rows, data-request %v", n, strings.Contains(page, "data-request"))
	}
}

// A request with no torrent (the address written by hand): the page says so,
// with the chip to go back to the whole list (R19).
func TestDetailsOfARequestWithNoTorrent(t *testing.T) {
	f := &fakeDownloads{}
	e := dlEnv(t, f)
	r := e.addMovie()
	f.items = []view.DownloadItem{{T: download.Torrent{Hash: hashOf('b'), Name: "debian-13.iso", Role: download.RoleManual, AddedAt: e.now}}}
	page := body(e.get(fmt.Sprintf("/download?richiesta=%d", r.ID)))
	if n := len(reDLRow.FindAllString(page, -1)); n != 0 {
		t.Errorf("%d rows, want none", n)
	}
	for _, part := range []string{`<p class="empty" id="dl-empty">Nessun torrent per questa richiesta.</p>`, `class="chip reqchip" href="download" aria-current="true"`, "Richiesta: Il nome della rosa (1986)"} {
		if !strings.Contains(page, part) {
			t.Errorf("the page has no %q", part)
		}
	}
	_, data, _ := getJSON(t, e, fmt.Sprintf("/download/dati?richiesta=%d", r.ID))
	if data.Empty != "Nessun torrent per questa richiesta." {
		t.Errorf("the refresh says %q", data.Empty)
	}
}
