package web

import (
	"context"
	"fmt"
	"github.com/manuwazhere/eminenza/internal/view"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

var (
	reSeasonsForm = regexp.MustCompile(`(?s)<form class="reqform" id="stagioni" method="post" action="([^"]+)"[^>]*>(.*?)</form>`)
	reFormButton  = regexp.MustCompile(`<button class="[^"]*" type="(?:submit|button)"(?: aria-pressed="[a-z]+"\s+hx-post="([^"]+)")?[^>]*>(<svg class="mark"[^>]*>.*?</svg> )?([^<]+)</button>`)
	reFieldInput  = regexp.MustCompile(`<input type="(hidden|checkbox|radio)" name="([^"]+)" value="([^"]*)"([^>]*)>`)
	reFieldSelect = regexp.MustCompile(`(?s)<select name="([^"]+)"[^>]*>(.*?)</select>`)
	reSelected    = regexp.MustCompile(`<option value="([^"]*)" selected>`)
)

// followFormOf is the form of the seasons of the page of a show requested,
// where the box «Segui la serie» is (R20b): its address and its markup.
func (e *env) followFormOf(r store.Request) (string, string) {
	e.t.Helper()
	w := e.get(fmt.Sprintf("/titolo/tv/%d", r.TMDBID))
	mustStatus(e.t, w, http.StatusOK)
	m := reSeasonsForm.FindStringSubmatch(body(w))
	if m == nil {
		e.t.Fatalf("no form of the seasons on the page of the show:\n%s", body(w))
	}
	return html.UnescapeString(m[1]), m[2]
}

// labelOf is the label of a button as the tests name it: "✓ " before the
// text when the button has the check mark (a drawing) before it.
func labelOf(svg, text string) string {
	if svg != "" {
		return "✓ " + text
	}
	return text
}

// pressInForm sends the form of the seasons with its button that says
// label, as the browser does: to the address of the button (formaction) or
// of the form, with the hidden fields, the boxes and the choices ticked and
// the options chosen; tick names the boxes the person ticks first. It is a
// plain form: the answer is not followed. The button of the follow is a
// button of htmx (type="button", so that Enter in a box of the form sends
// «Richiedi»): it posts the form to its hx-post, as htmx does.
func (e *env) pressInForm(r store.Request, label string, tick ...string) *httpResponse {
	e.t.Helper()
	action, form := e.followFormOf(r)
	to := ""
	for _, b := range reFormButton.FindAllStringSubmatch(form, -1) {
		if labelOf(b[2], b[3]) == label {
			to = action
			if b[1] != "" {
				to = html.UnescapeString(b[1])
			}
		}
	}
	if to == "" {
		e.t.Fatalf("no button %q in the form:\n%s", label, form)
	}
	w := e.post(linkOf(to), fieldsOf(form, tick...))
	return &httpResponse{w.Code, w.Header().Get("Location"), body(w)}
}

// fieldsOf is what the browser sends of a form: the hidden fields, the boxes
// and the choices ticked, the options chosen; tick names the boxes the person
// ticks first.
func fieldsOf(form string, tick ...string) url.Values {
	v := url.Values{}
	for _, in := range reFieldInput.FindAllStringSubmatch(form, -1) {
		if in[1] == "hidden" || strings.Contains(in[4], " checked") || in[1] == "checkbox" && slices.Contains(tick, in[2]) {
			v.Add(in[2], html.UnescapeString(in[3]))
		}
	}
	for _, sel := range reFieldSelect.FindAllStringSubmatch(form, -1) {
		if o := reSelected.FindStringSubmatch(sel[2]); o != nil {
			v.Set(sel[1], o[1])
		}
	}
	return v
}

type httpResponse struct {
	code     int
	location string
	body     string
}

// R20b: on the page of a show requested the button «Segui le future
// stagioni» is always there, with the seasons to add when there are some: a
// button that says ✓ when the show is followed, with the line of what that
// does. The panel has none of it.
func TestFollowBoxIsAlwaysThere(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name          string
		seasons       []int
		followed      bool
		want, wantNot []string
		richiedi      bool
	}{
		{name: "not followed, a season to add", seasons: []int{1},
			want:    []string{`<fieldset class="seasonsbox">`, "Elenco delle stagioni (1)", `class="btn followtoggle" type="button"`, `hx-post="richieste/1/segui"`, `aria-pressed="false"`, ">Segui le future stagioni</button>", "Le stagioni che usciranno si aggiungono da sole."},
			wantNot: []string{"</svg> Segui le future stagioni</button>", "non-seguire", `name="segui"`, "Solo l'ultima"}, richiedi: true},
		// The last season that has come out (the 1st) is still to ask for: «Ultima stagione» is there.
		{name: "not followed, only the season to come asked for", seasons: []int{2},
			want:     []string{`<fieldset class="seasonsbox">`, "Elenco delle stagioni (1)", `<input type="radio" name="scelta" value="last" data-mode="last" data-lastseason="1"> <strong>Solo l'ultima</strong>`, "Tutte le stagioni", "Scelgo io"},
			richiedi: true},
		{name: "not followed, every season asked for", seasons: []int{1, 2},
			want:    []string{`class="btn followtoggle" type="button"`, `hx-post="richieste/1/segui"`, ">Segui le future stagioni</button>"},
			wantNot: []string{"seasonsbox", `name="segui"`, `name="da"`, `id="riepilogo"`, "hx-get", "Segui la serie"}},
		{name: "followed, a season to add", seasons: []int{1}, followed: true,
			want:    []string{`<fieldset class="seasonsbox">`, `class="btn followtoggle on" type="button"`, `hx-post="richieste/1/non-seguire"`, `aria-pressed="true"`, "</svg> Segui le future stagioni</button>", `<p class="note followline">Segue le future stagioni`},
			wantNot: []string{`name="segui"`, `name="da"`, "Non seguire più"}, richiedi: true},
		{name: "followed, every season asked for", seasons: []int{1, 2}, followed: true,
			want:    []string{`class="btn followtoggle on" type="button"`, `hx-post="richieste/1/non-seguire"`, "</svg> Segui le future stagioni</button>"},
			wantNot: []string{"seasonsbox", `name="segui"`, `class="reqsend"`}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			var items []store.Item
			for _, n := range c.seasons {
				items = append(items, store.Item{Season: n})
			}
			r, _, err := e.st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 1399, Title: "Serie in corso", Year: 2024, Followed: c.followed}, items)
			if err != nil {
				t.Fatal(err)
			}
			_, form := e.followFormOf(r)
			for _, s := range c.want {
				if !strings.Contains(form, s) {
					t.Errorf("the form lacks %q:\n%s", s, form)
				}
			}
			for _, s := range c.wantNot {
				if strings.Contains(form, s) {
					t.Errorf("the form has %q:\n%s", s, form)
				}
			}
			if got := strings.Contains(form, ">Richiedi</button>"); got != c.richiedi {
				t.Errorf("«Richiedi» in the form: %v, want %v", got, c.richiedi)
			}
			panel := e.panelOf(r)
			for _, s := range []string{"Segui la serie", "Non seguire più", "followline", "/segui", "/non-seguire"} {
				if strings.Contains(panel, s) {
					t.Errorf("the panel still has %q", s)
				}
			}
		})
	}
}

// R20b: the button alone, sent as the browser sends it, follows the show and
// then stops following it; the page of the title again, on the box. The
// form with «segui» and no season follows a show requested too. With no
// request «segui» alone makes the one that waits for the seasons to come; with
// neither a season must be chosen.
func TestFollowBoxAloneFollows(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	r, _, err := e.st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 1399, Title: "Serie in corso", Year: 2024}, []store.Item{{Season: 1}, {Season: 2}})
	if err != nil {
		t.Fatal(err)
	}
	res := e.pressInForm(r, "Segui le future stagioni")
	if res.code != http.StatusSeeOther || !strings.HasSuffix(res.location, "titolo/tv/1399#stagioni") {
		t.Fatalf("«Segui le future stagioni»: %d to %q, want 303 to the box", res.code, res.location)
	}
	if got, _ := e.st.Request(ctx, r.ID); !got.Followed {
		t.Errorf("request = %+v, want followed", got)
	}
	_, form := e.followFormOf(r)
	if !strings.Contains(form, "Segue le future stagioni") {
		t.Errorf("the box does not say how it is followed:\n%s", form)
	}

	res = e.pressInForm(r, "✓ Segui le future stagioni")
	if res.code != http.StatusSeeOther || !strings.HasSuffix(res.location, "titolo/tv/1399#stagioni") {
		t.Fatalf("«✓ Segui le future stagioni»: %d to %q, want 303 to the box", res.code, res.location)
	}
	if got, _ := e.st.Request(ctx, r.ID); got.Followed {
		t.Error("still followed")
	}

	// A page of before still open, with the button of a show not requested:
	// its address on a show that has the request follows it.
	mustStatus(t, e.post("/titolo/tv/1399/segui", url.Values{}), http.StatusSeeOther)
	if got, _ := e.st.Request(ctx, r.ID); !got.Followed {
		t.Errorf("request = %+v, want followed", got)
	}

	// No request: the form cannot follow alone any more (the field «segui» is
	// gone: «Richiedi» follows by itself), a season must be chosen; the button
	// of the show not requested makes the request that waits for the seasons
	// to come.
	e2 := newEnv(t)
	for _, v := range []url.Values{{}, {"segui": {"1"}}} {
		w := e2.post("/titolo/tv/1399/richiedi", v)
		mustStatus(t, w, http.StatusBadRequest)
		mustContain(t, w, "Scegli almeno una stagione.")
	}
	if _, err := e2.st.RequestByTMDB(ctx, "tv", 1399); err == nil {
		t.Fatal("a request was made with no season")
	}
	mustStatus(t, e2.post("/titolo/tv/1399/segui", url.Values{}), http.StatusSeeOther)
	waiting, err := e2.st.RequestByTMDB(ctx, "tv", 1399)
	if err != nil || !waiting.Followed {
		t.Fatalf("request = %+v, %v, want followed", waiting, err)
	}
	if items, _ := e2.st.Items(ctx, waiting.ID); len(items) != 0 {
		t.Errorf("items = %+v, want none: it waits for the seasons to come", items)
	}
}

// R20b: a request of htmx to «Segui» or «Non seguire più» (a page of before
// the change, still open) gets the page reloaded, not a panel.
func TestFollowByHTMXReloadsThePage(t *testing.T) {
	e := newEnv(t)
	r := e.addShow()
	w := e.do(http.MethodPost, fmt.Sprintf("/richieste/%d/segui", r.ID), url.Values{}, htmx)
	mustStatus(t, w, http.StatusOK)
	if w.Header().Get("HX-Refresh") != "true" || strings.Contains(body(w), `id="richiesta"`) {
		t.Errorf("answer: HX-Refresh %q, body %q; want the page reloaded", w.Header().Get("HX-Refresh"), body(w))
	}
}

// The script of the three choices of the seasons (radios that set the boxes
// of the list; a box touched moves the choice to «Scelgo io»).
func TestScriptOfTheFollowBox(t *testing.T) {
	e := newEnv(t)
	js := body(e.get("/static/app.js"))
	for _, s := range []string{`input[data-mode]`, `"data-lastseason"`, `modeRadio(form, "pick")`, `details.seasonlist`} {
		if !strings.Contains(js, s) {
			t.Errorf("app.js lacks %q", s)
		}
	}
	for _, s := range []string{`syncFollowFrom`, `followfrom`, `input[name=da]`, `input[name=segui]`, `data-selectall`} {
		if strings.Contains(js, s) {
			t.Errorf("app.js still has %q", s)
		}
	}
}

// Enter in a box of the form sends «Richiedi», not the button of the follow
// (the first submit button of the form would be the one sent): the follow is
// a button of htmx, and «Richiedi» the only submit button.
func TestEnterInABoxSendsRichiedi(t *testing.T) {
	e := newEnv(t)
	r, _, err := e.st.AddRequest(context.Background(), store.Request{Kind: "tv", TMDBID: 1399, Title: "Serie in corso", Year: 2024}, []store.Item{{Season: 1}})
	if err != nil {
		t.Fatal(err)
	}
	_, form := e.followFormOf(r)
	submits := regexp.MustCompile(`<button[^>]*type="submit"[^>]*>([^<]*)</button>`).FindAllStringSubmatch(form, -1)
	if len(submits) != 1 || submits[0][1] != "Richiedi" {
		t.Errorf("submit buttons of the form = %q, want «Richiedi» alone:\n%s", submits, form)
	}
	if !strings.Contains(form, `class="btn followtoggle" type="button"`) {
		t.Errorf("the follow is not a button of htmx:\n%s", form)
	}
}

// The limit of a .torrent file is written one way in every form that takes
// one: «5,0 MiB», as the other sizes of the interface (it was «5 MiB» in the
// form of «Collega» and «5,0 MiB» in the others).
func TestUploadLimitIsWrittenOneWay(t *testing.T) {
	e := newEnv(t)
	if maxUpload != maxTorrentUpload {
		t.Fatalf("the two forms have two limits: %d and %d", maxUpload, maxTorrentUpload)
	}
	r := e.addMovie()
	w := e.get(fmt.Sprintf("/richieste/%d/torrent", r.ID))
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "al massimo 5,0 MiB")
	mustNotContain(t, w, "5 MiB)")
	if got := view.BytesText(maxTorrentUpload); got != "5,0 MiB" { // what the form of the downloads says
		t.Errorf("the form of the downloads says %q", got)
	}
}
