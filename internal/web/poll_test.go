package web

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

// The parts that refresh themselves give up a reading after 10 s, so that a
// server that does not answer shows the notice of the lost connection
// (htmx:timeout) instead of keeping the page still with no word; the forms
// inside them (Cerca ora, Segui) do not take that timeout.
func TestPollsHaveATimeoutOfTheirOwn(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	e.addGrab(r, hash40("a"), store.GrabDownloading, .3)
	const attrs = `hx-request='{"timeout":10000}' hx-disinherit="hx-request" data-poll>`
	for _, c := range []struct{ path, id string }{
		{"/titolo/movie/192", `id="richiesta-stato"`},
		{"/titolo/movie/192", `id="richiesta-tabella"`},
		{fmt.Sprintf("/richieste/%d/stato", r.ID), `id="richiesta-stato"`},
		{fmt.Sprintf("/richieste/%d/stato", r.ID), `id="richiesta-tabella"`},
		{fmt.Sprintf("/richieste/%d/stato?parte=stato", r.ID), `id="richiesta-stato"`},
		{fmt.Sprintf("/richieste/%d/stato?parte=tabella", r.ID), `id="richiesta-tabella"`},
		{"/richieste", `id="griglia"`},
		{"/richieste/griglia", `id="griglia"`},
		{"/", `id="mie"`},
		{"/home/mie", `id="mie"`},
	} {
		page := body(e.do("GET", c.path, nil, htmx))
		i := strings.Index(page, c.id)
		if i < 0 {
			t.Errorf("%s: no %s", c.path, c.id)
			continue
		}
		tag := page[i:]
		tag = tag[:strings.Index(tag, ">")+1]
		if !strings.HasSuffix(tag, attrs) {
			t.Errorf("%s: %s…, want it to end with %s", c.path, tag, attrs)
		}
	}
	// The panel itself does not ask for itself any more: its two parts do.
	page := body(e.do("GET", "/titolo/movie/192", nil, htmx))
	if i := strings.Index(page, `<section id="richiesta"`); i < 0 {
		t.Error("no panel")
	} else if tag := page[i : i+strings.Index(page[i:], ">")+1]; strings.Contains(tag, "hx-get") || strings.Contains(tag, "hx-trigger") || strings.Contains(tag, "data-poll") {
		t.Errorf("the panel asks for itself: %s", tag)
	}
}

// The two blocks of the home and of the list of the requests that refresh
// themselves are not swapped when nothing changed (the pictures in them are not
// redrawn, not even the first time): each carries the fingerprint of what it
// shows (data-fp, written by the server in the page too), our own script sends
// it with every poll (fp), and the server answers 204 when it would render the
// same; a poll with another fingerprint gets the block, with the new one. The
// panel of a request is not one of them. Checked in Chromium with a stub
// server: still data, no swap at all; a change, a swap.
func TestPolledBlocksAreNotSwappedWhenNothingChanged(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	e.addGrab(r, hash40("a"), store.GrabDownloading, .3)
	fpRe := regexp.MustCompile(` data-nochange data-fp="([0-9a-f]+)" hx-request`)
	for _, c := range []struct{ page, poll, id string }{
		{"/", "/home/mie", `id="mie"`},
		{"/richieste", "/richieste/griglia", `id="griglia"`},
	} {
		// The first page already has the fingerprint, and it is the one of the poll.
		first := fpRe.FindStringSubmatch(body(e.get(c.page)))
		if first == nil {
			t.Fatalf("%s: no data-fp in the page", c.page)
		}
		w := e.do("GET", c.poll, nil, htmx)
		mustStatus(t, w, http.StatusOK)
		if m := fpRe.FindStringSubmatch(body(w)); m == nil || m[1] != first[1] {
			t.Fatalf("%s: the poll has %v, the page %v", c.poll, m, first)
		}
		// With the fingerprint the page has: nothing to swap.
		same := e.do("GET", c.poll+"?fp="+first[1]+"&filtro=tutte", nil, htmx)
		if same.Code != http.StatusNoContent || body(same) != "" {
			t.Errorf("%s with the fingerprint of the page: %d %q, want 204 and no body", c.poll, same.Code, body(same))
		}
		// With another one: the block, with its own.
		other := e.do("GET", c.poll+"?fp=0000&filtro=tutte", nil, htmx)
		mustStatus(t, other, http.StatusOK)
		mustContain(t, other, c.id)
	}
	// A change of what is shown changes the fingerprint: the old one now gets the block.
	before := fpRe.FindStringSubmatch(body(e.get("/")))[1]
	if _, _, err := e.st.AddRequest(context.Background(), store.Request{Kind: "movie", TMDBID: 603, Title: "Matrix", Year: 1999}, []store.Item{{}}); err != nil {
		t.Fatal(err)
	}
	if w := e.do("GET", "/home/mie?fp="+before, nil, htmx); w.Code != http.StatusOK {
		t.Errorf("the home changed and the old fingerprint got %d, want the block", w.Code)
	}
	// In the panel of a request the part of the table and «Dettagli» have it:
	// the status changes every second while a torrent downloads.
	panel := body(e.do("GET", fmt.Sprintf("/richieste/%d/stato", r.ID), nil, htmx))
	if n := strings.Count(panel, "data-nochange"); n != 2 || !regexp.MustCompile(`<div id="richiesta-tabella" [^>]*data-nochange data-fp="[0-9a-f]+"`).MatchString(panel) ||
		!regexp.MustCompile(`<div id="richiesta-dettagli" [^>]*data-nochange data-fp="[0-9a-f]+"`).MatchString(panel) {
		t.Errorf("data-nochange %d times in the panel, want twice, on #richiesta-tabella and #richiesta-dettagli:\n%s", n, panel)
	}
	js := body(e.get("/static/app.js"))
	for _, want := range []string{`hasAttribute("data-nochange")`, "htmx:configRequest", `getAttribute("data-fp")`, `d.parameters["fp"]`} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js lacks %q", want)
		}
	}
}
