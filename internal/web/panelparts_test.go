package web

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// The panel of a request in two parts (message 367): the status, which asks
// for itself every second while a torrent downloads, and the table of the
// seasons with the actions, which asks every 2 s and is not swapped when it
// would be the same. Every address and fingerprint here is the one the page
// gives, sent as htmx and app.js send it.

var (
	reStatePart = regexp.MustCompile(`<div id="richiesta-stato"[^>]*>`)
	reTablePart = regexp.MustCompile(`<div id="richiesta-tabella"[^>]*>`)
	reCercaForm = regexp.MustCompile(`<form method="post" action="[^"]+" hx-post="([^"]+)" hx-target="([^"]+)" hx-swap="([^"]+)">`)
)

// partTag is the opening tag of a part of the panel in a page or an answer.
func partTag(t *testing.T, re *regexp.Regexp, page string) string {
	t.Helper()
	tag := re.FindString(page)
	if tag == "" {
		t.Fatalf("no %s in:\n%s", re, page)
	}
	return tag
}

// pollPart asks for a part as htmx does from its tag: its hx-get, with the
// fingerprint app.js adds (configRequest, d.parameters["fp"]) when the tag
// has data-nochange. A GET with a query in its address gets the parameters
// after an «&».
func pollPart(e *env, tag string) *httptest.ResponseRecorder {
	e.t.Helper()
	target := "/" + html.UnescapeString(attrOf(tag, "hx-get"))
	if strings.Contains(tag, "data-nochange") {
		if fp := attrOf(tag, "data-fp"); fp != "" {
			target += "&" + url.Values{"fp": {fp}}.Encode()
		}
	}
	return e.do(http.MethodGet, target, nil, htmx)
}

// showDownloading is a show with season 1 asked for, its five episodes saved
// and a pack of the season downloading in the client: its panel has a row
// that opens. Its specials were read (none), so no reading of TMDB changes
// the table meanwhile.
func showDownloading(t *testing.T, e *env) (store.Request, store.Grab) {
	t.Helper()
	r := e.addShow()
	ctx := context.Background()
	var eps []store.Episode
	for n := 1; n <= 5; n++ {
		eps = append(eps, store.Episode{RequestID: r.ID, Season: 1, Episode: n})
	}
	if err := e.st.ReplaceSeason(ctx, r.ID, 1, time.Time{}, eps, e.now); err != nil {
		t.Fatal(err)
	}
	if err := e.st.ReplaceSeason(ctx, r.ID, 0, time.Time{}, nil, e.now); err != nil {
		t.Fatal(err)
	}
	// partly sent: something is left to search, so the panel has «Cerca ora» (message 518)
	if err := e.st.SetItem(ctx, r.ID, 1, 0, store.StatePartial, ""); err != nil {
		t.Fatal(err)
	}
	g, err := e.st.AddGrab(ctx, store.Grab{RequestID: r.ID, Season: 1, ReleaseID: "uno", InfoHash: hash40("a"), Title: "Chernobyl.S01.ITA.1080p", Method: "magnet"})
	if err != nil {
		t.Fatal(err)
	}
	g.State, g.Progress = store.GrabDownloading, .3
	if err := e.st.UpdateGrab(ctx, g); err != nil {
		t.Fatal(err)
	}
	e.lister.torrents = []download.Torrent{{Hash: g.InfoHash, State: download.StateActive, Progress: .3, DLSpeed: 4_200_000, ETA: 720}}
	return r, g
}

func TestPanelPartsRefreshOnTheirOwn(t *testing.T) {
	e := newEnv(t)
	r, _ := showDownloading(t, e)
	page := body(e.get(titlePath(r)))
	state, table := partTag(t, reStatePart, page), partTag(t, reTablePart, page)
	if got := attrOf(state, "hx-trigger"); got != "every 1s" {
		t.Errorf("status: hx-trigger %q, want every 1s while a torrent downloads", got)
	}
	if got := attrOf(table, "hx-trigger"); got != "every 2s" {
		t.Errorf("table: hx-trigger %q, want every 2s", got)
	}
	for tag, want := range map[string]string{state: "stato", table: "tabella"} {
		if got := attrOf(tag, "hx-swap"); got != "outerHTML" {
			t.Errorf("%s: hx-swap %q", tag, got)
		}
		if got, wantGet := html.UnescapeString(attrOf(tag, "hx-get")), fmt.Sprintf("richieste/%d/stato?parte=%s", r.ID, want); got != wantGet {
			t.Errorf("hx-get %q, want %q", got, wantGet)
		}
	}
	if strings.Contains(state, "data-nochange") || !strings.Contains(table, "data-nochange") || attrOf(table, "data-fp") == "" {
		t.Errorf("only the table has a fingerprint:\n%s\n%s", state, table)
	}

	// The status: its words and its bar, never the table, the lists that
	// are kept (hx-preserve) or the buttons.
	w := pollPart(e, state)
	mustStatus(t, w, http.StatusOK)
	got := body(w)
	if !strings.HasPrefix(got, `<div id="richiesta-stato"`) || !strings.Contains(got, `class="pstate pframe`) || !strings.Contains(got, `role="progressbar"`) {
		t.Errorf("the status part:\n%s", got)
	}
	for _, bad := range []string{"<details", "<table", "Cerca ora", `id="richiesta-tabella"`, "<section"} {
		if strings.Contains(got, bad) {
			t.Errorf("the status part has %q:\n%s", bad, got)
		}
	}
	// The table: the seasons, the row that opens and the buttons, not the status.
	w = e.do(http.MethodGet, "/"+html.UnescapeString(attrOf(table, "hx-get")), nil, htmx)
	mustStatus(t, w, http.StatusOK)
	got = body(w)
	if !strings.HasPrefix(got, `<div id="richiesta-tabella"`) || !strings.Contains(got, `<details class="seasonfold"`) || !strings.Contains(got, ">Cerca ora</button>") || strings.Contains(got, "pstate") {
		t.Errorf("the table part:\n%s", got)
	}

	// Without a download (and with nothing read in the background) the status
	// asks every 5 s; the table every 2 s still.
	e2 := newEnv(t)
	r2 := e2.addMovie()
	page = body(e2.get(titlePath(r2)))
	if got := attrOf(partTag(t, reStatePart, page), "hx-trigger"); got != "every 5s" {
		t.Errorf("status without a download: hx-trigger %q, want every 5s", got)
	}
	// While a search runs, every 2 s.
	m := reCercaForm.FindStringSubmatch(page)
	if m == nil {
		t.Fatalf("no form of «Cerca ora»:\n%s", page)
	}
	w = e2.do(http.MethodPost, "/"+html.UnescapeString(m[1]), url.Values{}, htmx)
	mustStatus(t, w, http.StatusOK)
	if got := attrOf(partTag(t, reStatePart, body(w)), "hx-trigger"); got != "every 2s" {
		t.Errorf("status while searching: hx-trigger %q, want every 2s", got)
	}
	close(e2.searcher.release)
	waitFor(t, func() bool { return !e2.srv.jobs.running(r2.ID) })
}

func TestPanelTableIsNotSwappedWhenNothingChanged(t *testing.T) {
	e := newEnv(t)
	r, g := showDownloading(t, e)
	page := body(e.get(titlePath(r)))
	table := partTag(t, reTablePart, page)

	// What the page shows: nothing to swap, poll after poll.
	for i := 0; i < 2; i++ {
		if w := pollPart(e, table); w.Code != http.StatusNoContent || body(w) != "" {
			t.Fatalf("poll %d with the fingerprint of the page: %d %q, want 204 and no body", i, w.Code, body(w))
		}
	}
	// The same answer whatever the status says: the status is not in the table.
	e.lister.mu.Lock()
	e.lister.torrents[0].Progress, e.lister.torrents[0].DLSpeed, e.lister.torrents[0].ETA = .6, 1_100_000, 300
	e.lister.mu.Unlock()
	if w := pollPart(e, partTag(t, reStatePart, page)); !strings.Contains(body(w), "60%") {
		t.Errorf("the status did not move to 60%%:\n%s", body(w))
	}
	if w := pollPart(e, table); w.Code != http.StatusNoContent {
		t.Errorf("the download moved and the table got %d, want 204", w.Code)
	}

	// The table changes (an episode is in the library): the old fingerprint
	// gets the table, with a new one, which is then enough again.
	if err := e.st.AddImport(context.Background(), store.Import{RequestID: r.ID, GrabID: g.ID, Season: 1, Episode: 1, Source: "/downloads/a/e01.mkv", Dest: "/series/Chernobyl (2019)/Season 01/Chernobyl (2019) - S01E01.mkv", Method: "hardlink"}); err != nil {
		t.Fatal(err)
	}
	w := pollPart(e, table)
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "1 di 5 in libreria")
	changed := partTag(t, reTablePart, body(w))
	if attrOf(changed, "data-fp") == attrOf(table, "data-fp") {
		t.Errorf("the table changed and kept its fingerprint %s", attrOf(table, "data-fp"))
	}
	if w := pollPart(e, changed); w.Code != http.StatusNoContent {
		t.Errorf("poll with the new fingerprint: %d, want 204", w.Code)
	}

	// «Cerca ora», from the form of the page: the whole panel, in its place,
	// with both parts; while the search runs the button is off, so the table
	// of before is not the same any more, and again when it ends.
	m := reCercaForm.FindStringSubmatch(page)
	if m == nil {
		t.Fatalf("no form of «Cerca ora»:\n%s", page)
	}
	if m[2] != "#richiesta" || m[3] != "outerHTML" {
		t.Errorf("«Cerca ora» targets %s with %s, want #richiesta with outerHTML", m[2], m[3])
	}
	w = e.do(http.MethodPost, "/"+html.UnescapeString(m[1]), url.Values{}, htmx)
	mustStatus(t, w, http.StatusOK)
	got := body(w)
	if !strings.HasPrefix(got, `<section id="richiesta"`) || !reStatePart.MatchString(got) || !reTablePart.MatchString(got) {
		t.Fatalf("«Cerca ora» did not answer the whole panel:\n%s", got)
	}
	searching := partTag(t, reTablePart, got)
	if !strings.Contains(got, `<button class="btn" type="submit" disabled>Cerca ora`) {
		t.Errorf("«Cerca ora» is not off while the search runs:\n%s", got)
	}
	if w := pollPart(e, changed); w.Code != http.StatusOK || !strings.Contains(body(w), "disabled>Cerca ora") {
		t.Errorf("the table of before the search got %d, want the table with the button off", w.Code)
	}
	if w := pollPart(e, searching); w.Code != http.StatusNoContent {
		t.Errorf("poll while the search runs, with its fingerprint: %d, want 204", w.Code)
	}
	close(e.searcher.release)
	waitFor(t, func() bool { return !e.srv.jobs.running(r.ID) })
	w = pollPart(e, searching)
	if w.Code != http.StatusOK || strings.Contains(body(w), "disabled>Cerca ora") {
		t.Errorf("the search ended and the table got %d:\n%s", w.Code, body(w))
	}
}

// A part asked for without htmx, as a plain link, goes to the page of the
// title as the panel did; a part that does not exist is refused.
func TestPanelPartsOutsideHTMX(t *testing.T) {
	e := newEnv(t)
	r := e.addShow()
	for _, part := range []string{"", "?parte=stato", "?parte=tabella"} {
		w := e.get(fmt.Sprintf("/richieste/%d/stato%s", r.ID, part))
		mustStatus(t, w, http.StatusSeeOther)
		if got := w.Header().Get("Location"); !strings.HasSuffix(got, titlePath(r)) {
			t.Errorf("%q: Location %q, want the page of the title", part, got)
		}
	}
	w := e.do(http.MethodGet, fmt.Sprintf("/richieste/%d/stato?parte=altro", r.ID), nil, htmx)
	mustStatus(t, w, http.StatusBadRequest)
	// Without «parte» htmx still gets the whole panel: a page open from
	// before the panel had parts keeps working.
	w = e.do(http.MethodGet, fmt.Sprintf("/richieste/%d/stato", r.ID), nil, htmx)
	mustStatus(t, w, http.StatusOK)
	if got := body(w); !strings.HasPrefix(got, `<section id="richiesta"`) || !reStatePart.MatchString(got) || !reTablePart.MatchString(got) {
		t.Errorf("the whole panel:\n%s", got)
	}
}

// The cell «N di M in libreria» becomes the button of its list right after
// the swap, before the browser paints, not only after the settle (20 ms):
// in Chromium the plain text was painted for some frames at every swap and
// the column changed width (outcome 366 §2).
func TestSeasonFoldsAreMadeRightAfterTheSwap(t *testing.T) {
	e := newEnv(t)
	js := body(e.get("/static/app.js"))
	for _, want := range []string{`document.addEventListener("htmx:afterSwap", syncFolds);`, `document.addEventListener("htmx:afterSettle", syncFolds);`} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js lacks %s", want)
		}
	}
}

// «Dettagli» is a part of its own: its text comes with its poll, which is
// answered with nothing when it did not change, and the poll of the status,
// every second, never touches it (message 662).
func TestDetailsRefreshOnTheirOwn(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	base := "/richieste/" + strconv.FormatInt(r.ID, 10) + "/stato"
	part := func(q string) *httptest.ResponseRecorder { return e.do(http.MethodGet, base+q, nil, htmx) }
	fp := regexp.MustCompile(`data-fp="([0-9a-f]+)"`)

	before := body(part("?parte=dettagli"))
	if !strings.HasPrefix(before, `<div id="richiesta-dettagli"`) || strings.Contains(before, "<details") || strings.Contains(before, "<a ") {
		t.Fatalf("nothing to say, and yet:\n%s", before)
	}
	at := "?parte=dettagli&fp=" + fp.FindStringSubmatch(before)[1]
	if w := part(at); w.Code != http.StatusNoContent {
		t.Fatalf("the same: %d", w.Code)
	}
	if err := e.st.SetItem(context.Background(), r.ID, 0, 0, store.StateNotFound, requests.Silence{Names: []string{"Uno"}}.Note(time.Time{}, time.Now())); err != nil {
		t.Fatal(err)
	}
	after := part(at)
	if after.Code != http.StatusOK || !strings.Contains(body(after), "Uno non ha risposto") || !strings.Contains(body(after), "waitdot") {
		t.Errorf("changed: %d\n%s", after.Code, body(after))
	}
	if s := body(part("?parte=stato")); strings.Contains(s, "dettagli") || strings.Contains(s, "Dettagli") {
		t.Errorf("the status has the details:\n%s", s)
	}
}
