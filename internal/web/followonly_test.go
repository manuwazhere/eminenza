package web

import (
	"context"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/store"
)

// The button «Segui le future stagioni» of a show not requested shows the
// true state (off) and a touch makes the request that only follows, with no
// season and no search; a second touch removes it whole when nothing else was
// asked, and only stops the following when it has seasons. Everything is sent
// as the browser sends it (the button of the markup, by htmx).

// panelOfPage is the panel of the request of a page of a title, or its empty
// place (what htmx swaps out of band), and the actions of the title.
var (
	rePanelOrPlace = regexp.MustCompile(`(?s)<section id="richiesta".*?</section>|<div id="richiesta" hidden></div>`)
	reActions      = regexp.MustCompile(`(?s)<div class="titleactions" id="azioni-titolo">.*?</div>`)
)

// everyTargetIsThere checks that each id the button swaps (its target and the
// ones it takes out of band) is in the page before the swap: htmx skips an
// out-of-band id that the page does not have.
func everyTargetIsThere(t *testing.T, page, button string) {
	t.Helper()
	ids := []string{strings.TrimPrefix(attrOf(button, "hx-target"), "#")}
	for _, id := range strings.Split(attrOf(button, "hx-select-oob"), ",") {
		ids = append(ids, strings.TrimPrefix(strings.TrimSpace(id), "#"))
	}
	for _, id := range ids {
		if n := strings.Count(page, `id="`+id+`"`); n != 1 {
			t.Errorf("id %q is %d times in the page before the swap, want 1", id, n)
		}
	}
}

// buttonWith is the button that says label; a label that starts with "✓ " is
// the one with the check mark (a drawing, markcheck) before the text.
func buttonWith(label string) *regexp.Regexp {
	if rest, ok := strings.CutPrefix(label, "✓ "); ok {
		return regexp.MustCompile(`(?s)<button[^>]*><svg class="mark"[^>]*>.*?</svg> ` + regexp.QuoteMeta(rest) + `</button>`)
	}
	return regexp.MustCompile(`(?s)<button[^>]*>` + regexp.QuoteMeta(label) + `</button>`)
}

const (
	followOff = "Segui le future stagioni"
	followOn  = "✓ Segui le future stagioni" // the check mark is a drawing (markcheck) before the text
)

// oneSeasonShow is the show 1399 with only its first season, which is over.
func (e *env) oneSeasonShow() {
	sh := e.tmdb.shows[1399]
	sh.Seasons = sh.Seasons[:1]
	e.tmdb.shows[1399] = sh
	e.overSeason1()
}

func TestFollowTouchMakesTheRequestThatOnlyFollows(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	e.oneSeasonShow()
	press := store.Request{TMDBID: 1399}

	w, page := e.followRequest(press, followOff)
	for _, want := range []string{`class="btn followtoggle" type="button"`, `aria-pressed="false"`, `hx-post="titolo/tv/1399/segui"`} {
		if !strings.Contains(page, want) {
			t.Errorf("the page of the show not requested lacks %q", want)
		}
	}
	if strings.Contains(page, `name="segui"`) {
		t.Error("the page still has the field «segui»")
	}
	mustStatus(t, w, http.StatusOK)
	if w.Header().Get("HX-Refresh") != "" {
		t.Error("the answer reloads the page: it must change in place")
	}
	mustContain(t, w, `id="stagioni"`, `id="richiesta"`, `id="azioni-titolo"`, `class="btn followtoggle on"`, `aria-pressed="true"`, "</svg> Segui le future stagioni</button>")
	everyTargetIsThere(t, page, buttonWith(followOff).FindString(page))
	// What the browser takes out of band: the panel of the request just made in
	// the place that was empty (it polls: only that it is there is compared), and
	// the actions of the title, which are those of a new visit.
	if !strings.Contains(rePanelOrPlace.FindString(body(w)), `class="panel"`) {
		t.Error("the panel of the request is not in the answer")
	}
	if got, want := reActions.FindString(body(w)), reActions.FindString(body(e.get("/titolo/tv/1399"))); got == "" || got != want {
		t.Errorf("actions of the answer:\n%s\nwant the ones of a new visit:\n%s", got, want)
	}

	r, err := e.st.RequestByTMDB(ctx, "tv", 1399)
	if err != nil || !r.Followed {
		t.Fatalf("request = %+v, %v, want followed", r, err)
	}
	if items, _ := e.st.Items(ctx, r.ID); len(items) != 0 {
		t.Errorf("items = %+v, want none", items)
	}
	if grabs, _ := e.st.Grabs(ctx, r.ID); len(grabs) != 0 {
		t.Errorf("grabs = %+v, want none", grabs)
	}
	if n := e.searcher.calls.Load(); n != 0 {
		t.Errorf("%d searches started, want none", n)
	}

	// The request that waits still lets the seasons be asked for: the form
	// is there (one season out: the hidden season and «Richiedi»), and the
	// button stays on.
	page = body(e.get("/titolo/tv/1399"))
	m := reSeasonsForm.FindStringSubmatch(page)
	if m == nil || !strings.Contains(m[2], `<input type="hidden" name="stagione" value="1">`) || !strings.Contains(page, ">Richiedi</button>") {
		t.Fatalf("no way to ask for the season after the follow alone:\n%s", page)
	}
	w2 := e.do(http.MethodPost, linkOf(m[1]), fieldsOf(m[2]), nil)
	mustStatus(t, w2, http.StatusSeeOther)
	if items, _ := e.st.Items(ctx, r.ID); len(items) != 1 || items[0].Season != 1 {
		t.Errorf("items = %+v, want season 1", items)
	}
	if got, _ := e.st.Request(ctx, r.ID); !got.Followed {
		t.Errorf("request = %+v, want still followed", got)
	}
}

func TestFollowSecondTouchRemovesTheRequestThatOnlyFollows(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	e.oneSeasonShow()
	press := store.Request{TMDBID: 1399}
	if w, _ := e.followRequest(press, followOff); w.Code != http.StatusOK {
		t.Fatalf("first touch: %d", w.Code)
	}
	w, page := e.followRequest(press, followOn)
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, `id="stagioni"`, `class="btn followtoggle" type="button"`, `aria-pressed="false"`, `hx-post="titolo/tv/1399/segui"`)
	mustNotContain(t, w, `class="btn followtoggle on"`)
	everyTargetIsThere(t, page, buttonWith(followOn).FindString(page))
	// The panel of the request that is gone must go from the page: the answer
	// has the empty place in its stead, as a new visit does.
	if got := rePanelOrPlace.FindString(body(w)); got != `<div id="richiesta" hidden></div>` {
		t.Errorf("the panel in the answer = %q, want the empty place", got)
	}
	if want := rePanelOrPlace.FindString(body(e.get("/titolo/tv/1399"))); want != `<div id="richiesta" hidden></div>` {
		t.Errorf("a new visit shows %q, want the empty place", want)
	}
	if n := requestCount(t, e.st); n != 0 {
		t.Errorf("%d requests, want none: only the following was asked", n)
	}
	// And again: the button is the one of a show not requested.
	if w, _ := e.followRequest(press, followOff); w.Code != http.StatusOK {
		t.Fatalf("a touch again: %d", w.Code)
	}
	if r, err := e.st.RequestByTMDB(ctx, "tv", 1399); err != nil || !r.Followed {
		t.Errorf("request = %+v, %v, want followed again", r, err)
	}
}

// With a season asked for, or a grab, the second touch only stops following.
func TestFollowSecondTouchKeepsARequestWithSeasonsOrGrabs(t *testing.T) {
	ctx := context.Background()
	for _, grab := range []bool{false, true} {
		e := newEnv(t)
		var items []store.Item
		if !grab {
			items = []store.Item{{Season: 1}}
		}
		r, _, err := e.st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 1399, Title: "Serie in corso", Year: 2024, Followed: true}, items)
		if err != nil {
			t.Fatal(err)
		}
		if grab {
			e.addGrab(r, strings.Repeat("a", 40), store.GrabHeld, 0)
		}
		w, _ := e.followRequest(r, followOn)
		mustStatus(t, w, http.StatusOK)
		got, err := e.st.Request(ctx, r.ID)
		if err != nil || got.Followed {
			t.Errorf("grab %v: request = %+v, %v, want it there and not followed", grab, got, err)
		}
	}
}

// With two seasons out the request that only follows asks for its seasons as a
// show not requested does («Quali stagioni vuoi?», «Tutte le stagioni» on); a
// request that has a season offers the others with «Scelgo io» on and the
// list open (nothing is chosen for the person).
func TestRadiosOfTheSeasonsFollowTheStateOfTheRequest(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	e.overSeason1()
	e.twoSeasonsOut()
	press := store.Request{TMDBID: 1400}
	if w, _ := e.followRequest(press, followOff); w.Code != http.StatusOK {
		t.Fatalf("touch: %d", w.Code)
	}
	page := body(e.get("/titolo/tv/1400"))
	m := reModeRadio.FindAllStringSubmatch(page, -1)
	if !strings.Contains(page, "Quali stagioni vuoi?") || len(m) != 3 || m[0][4] != "" || m[1][2] != "last" || m[1][4] == "" {
		t.Fatalf("a request that only follows: radios %q, want «Quali stagioni vuoi?» and «Solo l'ultima» on:\n%s", m, page)
	}
	f := reSeasonsForm.FindStringSubmatch(page)
	if w := e.do(http.MethodPost, linkOf(f[1]), fieldsOf(f[2]), nil); w.Code != http.StatusSeeOther {
		t.Fatalf("Richiedi: %d", w.Code)
	}
	r, _ := e.st.RequestByTMDB(ctx, "tv", 1400)
	if items, _ := e.st.Items(ctx, r.ID); len(items) != 1 || items[0].Season != 2 {
		t.Errorf("items = %+v, want only the last season, as the form asked", items)
	}

	// A request with one season: the other is offered, «Scelgo io» on, nothing ticked.
	e2 := newEnv(t)
	e2.overSeason1()
	e2.twoSeasonsOut()
	if _, _, err := e2.st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 1400, Title: "Serie con due stagioni", Year: 2024}, []store.Item{{Season: 1}}); err != nil {
		t.Fatal(err)
	}
	page = body(e2.get("/titolo/tv/1400"))
	m = reModeRadio.FindAllStringSubmatch(page, -1)
	if !strings.Contains(page, "Aggiungi altre stagioni") || len(m) < 2 || m[len(m)-1][2] != "pick" || m[len(m)-1][4] == "" || m[0][4] != "" {
		t.Errorf("a request with a season: radios %q, want «Scelgo io» on", m)
	}
	if strings.Contains(page, `name="stagione" value="2" checked`) || !strings.Contains(page, `<details class="seasonlist" open>`) {
		t.Errorf("a request with a season: season 2 ticked or the list closed:\n%s", page)
	}
}

// The rule «Richiedi follows with the last season out among those chosen» is
// for a show not requested. On a request that is there, the summary and the
// form leave the following as it is.
func TestTheLastSeasonOutFollowsOnlyAShowNotRequested(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	e.overSeason1()
	e.twoSeasonsOut()
	// Not requested: the summary of the last season out says it follows.
	if sum := body(e.get("/titolo/tv/1400/riepilogo?stagione=2")); !strings.Contains(sum, "stagioni che usciranno") {
		t.Errorf("not requested: summary = %q, want it to follow", sum)
	}
	r, _, err := e.st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 1400, Title: "Serie con due stagioni", Year: 2024}, []store.Item{{Season: 1}})
	if err != nil {
		t.Fatal(err)
	}
	if sum := body(e.get("/titolo/tv/1400/riepilogo?stagione=2")); strings.Contains(sum, "In futuro verranno cercati") {
		t.Errorf("requested, not followed: summary = %q, want it not to follow", sum)
	}
	mustStatus(t, e.post("/titolo/tv/1400/richiedi", map[string][]string{"stagione": {"2"}}), http.StatusSeeOther)
	if got, _ := e.st.Request(ctx, r.ID); got.Followed {
		t.Errorf("request = %+v: asking for the last season out followed a request that was not", got)
	}
}

// The request that only follows says «In attesa» (badge on the page, in the
// list and in the panel; yellow like «Nessuna release»), not «Disponibile»:
// there is nothing in the library. Over on TMDB it is kept in case it comes
// back. With a season imported it is «Disponibile» as before.
func TestARequestThatOnlyFollowsIsWaiting(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name, path string
		id         int
		text       string
	}{
		{"in production", "/titolo/tv/1399", 1399, "In attesa di nuovi episodi"},
		{"over on TMDB", "/titolo/tv/87108", 87108, "Seguita nel caso riprenda"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			e.oneSeasonShow()
			w, _ := e.followRequest(store.Request{TMDBID: c.id}, followOff)
			mustStatus(t, w, http.StatusOK)
			if c.id == 87108 { // the scheduler writes the status of TMDB at its first round
				r, _ := e.st.RequestByTMDB(ctx, "tv", c.id)
				if err := e.st.SetMeta(ctx, r.ID, "Ended", time.Time{}, time.Time{}); err != nil {
					t.Fatal(err)
				}
			}
			page := body(e.get(c.path))
			panel := rePanelOrPlace.FindString(page)
			if !strings.Contains(panel, `class="pstate pframe k-waiting">`+c.text) {
				t.Errorf("the panel:\n%s", panel)
			}
			mustNotContain(t, e.get(c.path), "Disponibile")
			list := e.get("/richieste")
			mustStatus(t, list, http.StatusOK)
			mustContain(t, list, "In attesa")
		})
	}
	// An episode in the library: as before.
	e := newEnv(t)
	r, _, err := e.st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 1399, Title: "Serie in corso", Year: 2024, Followed: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	e.addGrab(r, strings.Repeat("d", 40), store.GrabImported, 1)
	w := e.get("/titolo/tv/1399")
	mustNotContain(t, w, "k-waiting")
}
