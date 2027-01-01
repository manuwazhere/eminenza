package web

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

// «Segui le future stagioni» (on and off) changes the box in place (R22b, 2
// December): by htmx the answer is the page of the title again, of which the
// browser takes the box and, with it, the panel and the actions of the title
// (hx-select, hx-select-oob), so the page does not reload or jump to the
// seasons. (The plain form without htmx is not tested here any more: no
// browser sends it, the button needs htmx.)

// htmxOf reads from a tag the attributes of htmx the browser acts on.
func attrOf(tag, name string) string {
	m := regexp.MustCompile(`\s` + regexp.QuoteMeta(name) + `="([^"]*)"`).FindStringSubmatch(tag)
	if m == nil {
		return ""
	}
	return html.UnescapeString(m[1])
}

// followRequest sends what the browser sends by htmx when the person presses
// label in the box «Segui le future stagioni» of the page of the show: the element that
// carries hx-post (the button, or the form that sends itself), to its
// address, with the fields of the form and the id of its target in HX-Target.
// There is no plain form here: the browser sends this by htmx or not at all.
func (e *env) followRequest(r store.Request, label string, tick ...string) (*httptest.ResponseRecorder, string) {
	e.t.Helper()
	page := body(e.get(fmt.Sprintf("/titolo/tv/%d", r.TMDBID)))
	m := reSeasonsForm.FindStringSubmatch(page)
	if m == nil {
		e.t.Fatalf("no form of the seasons on the page:\n%s", page)
	}
	formTag := m[0][:strings.Index(m[0], ">")+1]
	tag, to := "", ""
	if label == "" { // the form sends itself
		tag, to = formTag, attrOf(formTag, "hx-post")
	} else {
		for _, b := range buttonWith(label).FindAllString(m[2], -1) {
			tag, to = b, attrOf(b, "hx-post")
		}
	}
	if tag == "" || to == "" {
		e.t.Fatalf("no element %q to press in the form:\n%s", label, m[0])
	}
	head := map[string]string{"HX-Request": "true", "HX-Target": strings.TrimPrefix(attrOf(tag, "hx-target"), "#")}
	return e.do(http.MethodPost, linkOf(to), fieldsOf(m[2], tick...), head), page
}

func TestFollowBoxChangesInPlaceByHTMX(t *testing.T) {
	ctx := context.Background()
	const (
		following = `class="btn followtoggle on"`
		notFollow = `class="btn followtoggle" `
		on        = "✓ Segui le future stagioni"
		off       = "Segui le future stagioni"
	)
	add := func(e *env, followed bool, seasons ...int) store.Request {
		t.Helper()
		var items []store.Item
		for _, n := range seasons {
			items = append(items, store.Item{Season: n})
		}
		r, _, err := e.st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 1399, Title: "Serie in corso", Year: 2024, Followed: followed}, items)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	for _, c := range []struct {
		name     string
		followed bool
		seasons  []int
		label    string // the button pressed
		before   string
		after    string // the box in the answer
	}{
		{name: "followed, every season asked for: not any more", followed: true, seasons: []int{1, 2}, label: on, before: following, after: notFollow},
		{name: "followed, a season to add: not any more", followed: true, seasons: []int{1}, label: on, before: following, after: notFollow},
		{name: "not followed, every season asked for: follow", seasons: []int{1, 2}, label: off, before: notFollow, after: following},
		{name: "not followed, a season to add: follow", seasons: []int{1}, label: off, before: notFollow, after: following},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			r := add(e, c.followed, c.seasons...)
			w, page := e.followRequest(r, c.label)
			if !strings.Contains(page, c.before) {
				t.Fatalf("the page before lacks %q:\n%s", c.before, page)
			}
			mustStatus(t, w, http.StatusOK)
			if w.Header().Get("HX-Refresh") != "" || w.Header().Get("Location") != "" {
				t.Errorf("answer by htmx with HX-Refresh %q, Location %q: the page must not reload", w.Header().Get("HX-Refresh"), w.Header().Get("Location"))
			}
			// The page of the title again, from which the browser takes the box
			// and the two others, which are in it.
			mustContain(t, w, `<h1>Serie in corso`, `id="stagioni"`, `id="richiesta"`, `id="azioni-titolo"`, c.after)
			mustNotContain(t, w, c.before)
			// What the browser takes is what a new visit shows.
			fresh := reSeasonsForm.FindString(body(e.get("/titolo/tv/1399")))
			if got := reSeasonsForm.FindString(body(w)); got != fresh {
				t.Errorf("the box in the answer is not the box of the page:\n%s\nwant\n%s", got, fresh)
			}
		})
	}
}

// A season that is not valid, by htmx, leaves the box where it is and puts
// the reason in the place of the notices.
func TestFollowBoxErrorsByHTMX(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	r, _, err := e.st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 1399, Title: "Serie in corso", Year: 2024}, []store.Item{{Season: 1}})
	if err != nil {
		t.Fatal(err)
	}
	_, form := e.followFormOf(r)
	if strings.Contains(form, `name="da"`) || strings.Contains(form, `value="tutte"`) {
		t.Fatalf("the form still has the choices of D43:\n%s", form)
	}
	v := fieldsOf(form)
	v.Set("stagione", "x")
	w := e.do(http.MethodPost, "/titolo/tv/1399/richiedi", v, map[string]string{"HX-Request": "true", "HX-Target": "stagioni"})
	mustStatus(t, w, http.StatusBadRequest)
	if w.Header().Get("HX-Retarget") != "#avvisi" || w.Header().Get("HX-Reselect") != ".notice" {
		t.Errorf("an error by htmx: HX-Retarget %q, HX-Reselect %q, want #avvisi and .notice (the box looks for its own in the answer)", w.Header().Get("HX-Retarget"), w.Header().Get("HX-Reselect"))
	}
	mustContain(t, w, `class="notice error"`)
	mustNotContain(t, w, `id="stagioni"`)
}

// The box and what the browser takes of the answer: the target of the
// request is the form of the seasons, the two others that change with it are
// taken out of band, and all three are in the page; the box asked for with
// seasons to add (the form of «Richiedi») keeps its own button.
func TestFollowBoxMarkupForHTMX(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name     string
		followed bool
		seasons  []int
		label    string
	}{
		{name: "followed", followed: true, seasons: []int{1, 2}, label: "✓ Segui le future stagioni"},
		{name: "followed, a season to add", followed: true, seasons: []int{1}, label: "✓ Segui le future stagioni"},
		{name: "not followed, every season asked for", seasons: []int{1, 2}, label: "Segui le future stagioni"},
		{name: "not followed, a season to add", seasons: []int{1}, label: "Segui le future stagioni"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			var items []store.Item
			for _, n := range c.seasons {
				items = append(items, store.Item{Season: n})
			}
			if _, _, err := e.st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 1399, Title: "Serie in corso", Year: 2024, Followed: c.followed}, items); err != nil {
				t.Fatal(err)
			}
			page := body(e.get("/titolo/tv/1399"))
			m := reSeasonsForm.FindStringSubmatch(page)
			if m == nil {
				t.Fatalf("no form of the seasons:\n%s", page)
			}
			tag := buttonWith(c.label).FindString(m[2])
			if tag == "" || attrOf(tag, "hx-post") == "" {
				t.Fatalf("no hx-post on the button:\n%s", m[0])
			}
			if got := attrOf(tag, "hx-target"); got != "#stagioni" {
				t.Errorf("hx-target %q, want #stagioni", got)
			}
			if got := attrOf(tag, "hx-select"); got != "#stagioni" {
				t.Errorf("hx-select %q, want #stagioni", got)
			}
			if got := attrOf(tag, "hx-swap"); got != "outerHTML" {
				t.Errorf("hx-swap %q, want outerHTML", got)
			}
			oob := attrOf(tag, "hx-select-oob")
			if oob != "#richiesta,#azioni-titolo,#esplora-slot" {
				t.Fatalf("hx-select-oob %q, want #richiesta,#azioni-titolo,#esplora-slot", oob)
			}
			for _, id := range append(strings.Split(oob, ","), "#stagioni") {
				if n := strings.Count(page, ` id="`+strings.TrimPrefix(id, "#")+`"`); n != 1 {
					t.Errorf("%s: %d elements in the page, want one", id, n)
				}
			}
		})
	}
}

// The script that gives the focus back to the box once swapped (the button
// that was pressed goes with the old box).
func TestScriptKeepsTheFocusInTheFollowBox(t *testing.T) {
	e := newEnv(t)
	js := body(e.get("/static/app.js"))
	for _, s := range []string{`"htmx:beforeRequest"`, `box.contains(document.activeElement)`, `#stagioni .followacts button`, `c.focus({ preventScroll: true })`, `style.overflowAnchor = "none"`} {
		if !strings.Contains(js, s) {
			t.Errorf("app.js lacks %q", s)
		}
	}
}
