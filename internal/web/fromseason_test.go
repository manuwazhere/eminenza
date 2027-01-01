package web

import (
	"context"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

var (
	reChecked      = regexp.MustCompile(`<input type="checkbox" name="stagione" value="(\d+)" checked>`)
	reModeRadio    = regexp.MustCompile(`<input type="radio" name="scelta" value="(\w+)" data-mode="(\w+)"( data-lastseason="\d+")?( checked)?>`)
	reChoiceLink   = regexp.MustCompile(`<a class="btn( primary)?" href="([^"]+)">(Sì, continua a seguirla|Smetti di seguire)</a>`)
	reChangeChoice = regexp.MustCompile(`<a class="btn small" href="[^"]+">Cambia la scelta sulla serie seguita</a>`)
	reConfirmForm  = regexp.MustCompile(`(?s)<form class="confirm" method="post" action="([^"]+)">(.*?)</form>`)
)

// overSeason1 makes season 1 of the show in production (1399) over, all its
// 8 episodes aired in 2024: the first season not over is the 2nd (2099).
func (e *env) overSeason1() {
	var sd tmdb.Season
	for i := 1; i <= 8; i++ {
		sd.Episodes = append(sd.Episodes, tmdb.Episode{Number: i, AirDate: time.Date(2024, 1, 7*i, 0, 0, 0, 0, time.UTC)})
	}
	e.tmdb.seasons = map[int]map[int]tmdb.Season{1399: {1: sd}}
}

// formOf reads a confirmation form of a page: its address and its hidden
// fields, as a browser sends them.
func formOf(t *testing.T, page string) (string, url.Values) {
	t.Helper()
	m := reConfirmForm.FindStringSubmatch(page)
	if m == nil {
		t.Fatalf("no confirmation form in:\n%s", page)
	}
	form := url.Values{}
	for _, in := range reInput.FindAllStringSubmatch(m[2], -1) {
		form.Add(in[1], html.UnescapeString(in[2]))
	}
	at, _ := url.Parse("http://arr.lan/")
	action, _ := at.Parse(html.UnescapeString(m[1]))
	return action.Path, form
}

// linkOf resolves an address of a page as the browser does.
func linkOf(href string) string {
	at, _ := url.Parse("http://arr.lan/")
	l, _ := at.Parse(html.UnescapeString(href))
	return l.RequestURI()
}

// The form of the seasons of a show in production offers the seasons and three
// exclusive choices (the radios «Tutte le stagioni», «Solo l'ultima», «Scelgo
// io»); «Segui le future stagioni» is not a field of the form: the button is
// the one of the requests, and «Richiedi» follows by itself when the last
// season that has come out is among the seasons chosen. The form sent as the
// browser sends it (the values of the markup) asks for its seasons and, with
// the last season out among them, follows the show (the seasons to come are
// taken on).
func TestRequestFollowedFromTheForm(t *testing.T) {
	e := newEnv(t)
	e.overSeason1()
	e.twoSeasonsOut() // the form has seasons to choose only with two out: 1400
	w := e.get("/titolo/tv/1400")
	mustStatus(t, w, http.StatusOK)
	page := body(w)
	if strings.Contains(page, `name="da"`) || strings.Contains(page, "Dalla stagione") || strings.Contains(page, "Solo le nuove") {
		t.Fatalf("the form still has the choices of D43:\n%s", page)
	}
	mustContain(t, w, "Quali stagioni vuoi?", "Tutte le stagioni", "Solo l'ultima", "Scelgo io", `data-lastseason="2"`, "Segui le future stagioni")
	mustNotContain(t, w, `name="segui"`, "Ultima stagione")
	var checked []string
	for _, m := range reChecked.FindAllStringSubmatch(page, -1) {
		checked = append(checked, m[1])
	}
	radios := reModeRadio.FindAllStringSubmatch(page, -1)
	if len(radios) != 3 || len(checked) != 1 || checked[0] != "2" || radios[0][4] != "" || radios[1][2] != "last" || radios[1][4] == "" || radios[2][4] != "" {
		t.Fatalf("radios %q, seasons checked %v: want three, «Solo l'ultima» the one on, and only the last season (2) checked", radios, checked)
	}

	for _, c := range []struct {
		name    string
		form    url.Values
		followd bool
		seasons []int
	}{
		{"every season checked: the last out is among them", url.Values{"scelta": {"all"}, "stagione": {"1", "2"}}, true, []int{1, 2}},
		{"only the last season that came out", url.Values{"scelta": {"last"}, "stagione": {"1"}}, true, []int{1}},
		{"only a season to come: not the last out, no follow", url.Values{"scelta": {"pick"}, "stagione": {"2"}}, false, []int{2}},
		{"the old field «segui» is not read", url.Values{"segui": {"1"}, "stagione": {"2"}}, false, []int{2}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			e.overSeason1()
			mustStatus(t, e.post("/titolo/tv/1399/richiedi", c.form), http.StatusSeeOther)
			r, err := e.st.RequestByTMDB(context.Background(), "tv", 1399)
			if err != nil || r.Followed != c.followd || c.followd && r.SeenSeason != 1 {
				t.Fatalf("request = %+v, %v, want followed %v, seen 1", r, err, c.followd)
			}
			items, _ := e.st.Items(context.Background(), r.ID)
			var got []int
			for _, it := range items {
				got = append(got, it.Season)
			}
			if !slices.Equal(got, c.seasons) {
				t.Errorf("seasons = %v, want %v", got, c.seasons)
			}
		})
	}

	// The summary says it too: with the last season out chosen, the seasons to come.
	sum := body(e.get("/titolo/tv/1399/riepilogo?stagione=1"))
	if !strings.Contains(sum, "stagioni che usciranno") {
		t.Errorf("summary with the last season out chosen = %q", sum)
	}
	sum = body(e.get("/titolo/tv/1399/riepilogo?stagione=2"))
	if strings.Contains(sum, "In futuro verranno cercati") {
		t.Errorf("summary with a season to come alone chosen = %q", sum)
	}
	// Without a season there is nothing to ask for.
	mustStatus(t, e.post("/titolo/tv/1399/richiedi", url.Values{"da": {"tutte"}}), http.StatusBadRequest)
	mustStatus(t, e.post("/titolo/tv/1399/richiedi", url.Values{"stagione": {"x"}}), http.StatusBadRequest)
	if requestCount(t, e.st) != 0 {
		t.Error("a refused form made a request")
	}
}

// The button alone on a show whose only season is over: no season asked for,
// the page of the request says it waits for the next one.
func TestRequestFollowAloneWaits(t *testing.T) {
	e := newEnv(t)
	sh := e.tmdb.shows[1399]
	sh.Seasons = sh.Seasons[:1] // only the 1st, over
	e.tmdb.shows[1399] = sh
	e.overSeason1()
	mustStatus(t, e.post("/titolo/tv/1399/segui", url.Values{}), http.StatusSeeOther)
	r, err := e.st.RequestByTMDB(context.Background(), "tv", 1399)
	if err != nil || !r.Followed || r.SeenSeason != 1 {
		t.Fatalf("request = %+v, %v, want followed, seen 1", r, err)
	}
	w := e.get("/titolo/tv/1399")
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "In attesa di nuovi episodi", "Segue le future stagioni")
	mustNotContain(t, w, "Disponibile, in attesa")
}

// followedShow asks for seasons 1 and 2 of the show in production, followed,
// with the seasons up to seen already seen.
func (e *env) followedShow(seen int) store.Request {
	e.t.Helper()
	r, _, err := e.st.AddRequest(context.Background(), store.Request{Kind: "tv", TMDBID: 1399, Title: "Serie in corso", Year: 2024, Followed: true, SeenSeason: seen},
		[]store.Item{{Season: 1}, {Season: 2}})
	if err != nil {
		e.t.Fatal(err)
	}
	return r
}

// «Elimina» of the last season asked for of a followed show, as a browser
// follows it: the plan asks «Continuo a seguire le future stagioni?» and has
// no confirmation; each choice is a link to the plan with it, whose
// confirmation deletes the season and does the choice.
func TestDeleteTheLastSeasonOfAFollowedShow(t *testing.T) {
	for _, c := range []struct {
		choice   string
		followed bool
		seen     int
		plan     string
	}{
		{"Sì, continua a seguirla", true, 2, "continua a seguirla"},
		{"Smetti di seguire", false, 0, "smette di seguirla"},
	} {
		t.Run(c.choice, func(t *testing.T) {
			e := newEnv(t)
			r := e.twoSeasons(true, 2)
			links := reSeasonDelete.FindAllStringSubmatch(e.panelOf(r), -1)
			if len(links) != 2 {
				t.Fatalf("season links = %v", links)
			}
			w := e.get(linkOf(links[1][1]))
			mustStatus(t, w, http.StatusOK)
			mustContain(t, w, "Continuo a seguire le future stagioni?", "Indietro", "È l'ultima stagione richiesta di una serie seguita")
			page := body(w)
			if reConfirmForm.MatchString(page) {
				t.Fatal("a confirmation before the choice")
			}
			// The question comes first, before the plan and its list of
			// files: until it is answered, nothing can be confirmed.
			if q, plan := strings.Index(page, `id="h-follow"`), strings.Index(page, `aria-label="Cosa succede"`); q < 0 || plan < 0 || q > plan {
				t.Errorf("question at %d, plan at %d: want the question before the plan", q, plan)
			}
			var href string
			for _, l := range reChoiceLink.FindAllStringSubmatch(page, -1) {
				if l[3] == c.choice {
					href = l[2]
				}
			}
			if href == "" {
				t.Fatalf("no link %q", c.choice)
			}
			w = e.get(linkOf(href))
			mustStatus(t, w, http.StatusOK)
			mustContain(t, w, c.plan, "Cambia la scelta sulla serie seguita")
			if !reChangeChoice.MatchString(body(w)) {
				t.Error("«Cambia la scelta sulla serie seguita» is not a button")
			}
			action, form := formOf(t, body(w))
			w = e.post(action, form)
			mustStatus(t, w, http.StatusOK)
			mustContain(t, w, "Stagione eliminata")
			got, _ := e.st.Request(context.Background(), r.ID)
			if got.Followed != c.followed || got.SeenSeason != c.seen {
				t.Errorf("request = %+v, want followed %v seen %d", got, c.followed, c.seen)
			}
			items, _ := e.st.Items(context.Background(), r.ID)
			if len(items) != 1 || items[0].Season != 1 {
				t.Errorf("items = %+v, want season 1 only", items)
			}
		})
	}
}

// Another season of a followed show: no question, the confirmation at once,
// and the following stays.
func TestDeleteAnotherSeasonOfAFollowedShowAsksNothing(t *testing.T) {
	e := newEnv(t)
	r := e.twoSeasons(true, 2)
	links := reSeasonDelete.FindAllStringSubmatch(e.panelOf(r), -1)
	if len(links) != 2 {
		t.Fatalf("season links = %v", links)
	}
	w := e.get(linkOf(links[0][1]))
	mustStatus(t, w, http.StatusOK)
	mustNotContain(t, w, "Continuo a seguire")
	action, form := formOf(t, body(w))
	mustStatus(t, e.post(action, form), http.StatusOK)
	if got, _ := e.st.Request(context.Background(), r.ID); !got.Followed || got.SeenSeason != 2 {
		t.Errorf("request = %+v, want still followed, seen 2", got)
	}
}

// A show that is over is followed from the form of the title as the browser
// sends it, in case it comes back: «Richiedi» follows there too, with the last
// season out among the seasons asked for.
func TestFollowAShowThatIsOverFromTheForm(t *testing.T) {
	e := newEnv(t)
	w := e.get("/titolo/tv/87108")
	mustStatus(t, w, http.StatusOK)
	page := body(w)
	var checked []string
	for _, m := range reChecked.FindAllStringSubmatch(page, -1) {
		checked = append(checked, m[1])
	}
	if len(checked) == 0 || strings.Contains(page, `name="da"`) || strings.Contains(page, `name="segui"`) {
		t.Fatalf("seasons %v", checked)
	}
	mustContain(t, w, "Serie conclusa: la segui nel caso riprenda.")
	mustStatus(t, e.post("/titolo/tv/87108/richiedi", url.Values{"stagione": checked}), http.StatusSeeOther)
	r, err := e.st.RequestByTMDB(context.Background(), "tv", 87108)
	if err != nil || !r.Followed {
		t.Fatalf("request = %+v, %v, want followed", r, err)
	}
}

// The boxes share one border, one corner and the room of a button (the
// box of the summary without its bar on the left); the line of how a show
// is followed and the line of the last search read as the rest of the
// panel, not grey.
func TestBoxesAndLinesOfThePanel(t *testing.T) {
	e := newEnv(t)
	css := body(e.get("/static/app.css"))
	if r := ruleOf(t, css, ".notice, .summary, .planbox"); !strings.Contains(r, "border: 1px solid var(--line)") || !strings.Contains(r, "border-radius: var(--radius-ctl)") || !strings.Contains(r, "padding: var(--s1) var(--s3)") {
		t.Errorf("the boxes do not share one style: %s", r)
	}
	if strings.Contains(css, "border-left: 3px") {
		t.Error("a box still has a bar on the left")
	}
	for _, sel := range []string{".summary", ".notice.error", ".planbox"} {
		if r := ruleOf(t, css, sel); strings.Contains(r, "border-radius") || strings.Contains(r, "border:") {
			t.Errorf("%s has a border or a corner of its own: %s", sel, r)
		}
	}
	if r := ruleOf(t, css, ".lastjob"); !strings.Contains(r, "color: var(--text)") {
		t.Errorf(".lastjob is still grey: %s", r)
	}

	r := e.followedShow(2)
	_, panel := e.followFormOf(r)
	if !strings.Contains(panel, `<p class="note followline">Segue le future stagioni: arrivano da sole.`) {
		t.Errorf("the line of how the show is followed:\n%s", panel)
	}
}

// «Non seguire più» and «Segui la serie», sent with the forms of the panel
// as the browser sends them, leave their events.
func TestFollowFromThePanelLeavesItsEvents(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	r := e.followedShow(2)
	last := func() store.Event {
		t.Helper()
		evs, err := e.st.Events(ctx, r.ID)
		if err != nil || len(evs) == 0 {
			t.Fatalf("events: %v, %v", evs, err)
		}
		return evs[len(evs)-1]
	}
	for _, c := range []struct{ action, kind, message string }{
		{"✓ Segui le future stagioni", "unfollowed", "non più seguita"},
		{"Segui le future stagioni", "followed", "seguita: le stagioni che usciranno si aggiungono da sole"},
	} {
		// From the box of the form (R20b), as the browser sends it.
		if res := e.pressInForm(r, c.action); res.code != http.StatusSeeOther {
			t.Fatalf("%s: %d, want 303", c.action, res.code)
		}
		if ev := last(); ev.Kind != c.kind || ev.Message != c.message {
			t.Errorf("after %s: event %+v, want %s %q", c.action, ev, c.kind, c.message)
		}
	}
}
