package web

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

var (
	reQuality     = regexp.MustCompile(`(?s)<select class="qual".*?</select>`)
	reQualityForm = regexp.MustCompile(`<select class="qual"[^>]* form="([^"]+)"`)
	reChosen      = regexp.MustCompile(`<option value="([^"]+)" data-note="[^"]*" selected>([^<]*)<`)
)

// The menu «Qualità» before the request goes with «Richiedi», and makes no
// request alone; after it, it is saved at once and touches nothing else.
func TestTheQualityOfATitleFromItsPage(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct{ kind, page, form string }{{"tv", "titolo/tv/1399", "stagioni"}, {"movie", "titolo/movie/7", "richiedi"}} {
		t.Run(c.kind, func(t *testing.T) {
			e := newEnv(t)
			page := body(e.get("/" + c.page))
			m := reQualityForm.FindStringSubmatch(page)
			if m == nil || m[1] != c.form || !regexp.MustCompile(`<form[^>]* id="`+c.form+`"[^>]* action="`+c.page+`/richiedi"`).MatchString(page) {
				t.Fatalf("the menu does not go with «Richiedi»: %q", m)
			}
			if s := reChosen.FindStringSubmatch(page); s == nil || s[1] != "auto" || strings.Count(reQuality.FindString(page), "<option") != 3 {
				t.Fatalf("chosen %q in %s", s, reQuality.FindString(page))
			}
			if w := e.post("/"+c.page+"/qualita", url.Values{"qualita": {"2160p"}}); w.Code != http.StatusNotFound {
				t.Errorf("a quality alone: %d", w.Code)
			}
			v := url.Values{"qualita": {"2160p"}}
			if c.kind == "tv" {
				v.Set("stagione", "1")
			}
			e.post("/"+c.page+"/richiedi", v)
			reqs, err := e.st.Requests(ctx)
			if err != nil || len(reqs) != 1 || reqs[0].Quality != 2160 {
				t.Fatalf("requests %+v, %v", reqs, err)
			}

			page = body(e.get("/" + c.page))
			m = reQualityForm.FindStringSubmatch(page)
			if m == nil || m[1] != "qualita-form" || !strings.Contains(page, `id="qualita-form" method="post" action="`+c.page+`/qualita"`) {
				t.Fatalf("after the request the menu is of %q", m)
			}
			if s := reChosen.FindStringSubmatch(page); s == nil || s[2] != "Qualità: 2160p anche se pesante" {
				t.Errorf("chosen %q", s)
			}
			// The line is in «Dettagli», without the dot: nothing waits (message 662).
			const line = "2160p quando c&#39;è, anche se supera il limite di peso. Vale dalle prossime ricerche.</p>"
			if strings.Count(page, line) != 1 || !strings.Contains(page, "<h3>Qualità: 2160p anche se pesante</h3>") || strings.Contains(page, "waitdot") {
				t.Error("«Dettagli» does not say the quality, alone and without the dot")
			}
			if w := e.post("/"+c.page+"/qualita", url.Values{"qualita": {"720p"}}); w.Code != http.StatusBadRequest {
				t.Errorf("720p: %d", w.Code)
			}
			before, _ := e.st.Items(ctx, reqs[0].ID)
			e.post("/"+c.page+"/qualita", url.Values{"qualita": {"1080p"}})
			// The choice from the page: the answer says the line for a moment
			// under the menu, and a new «Dettagli» comes with it.
			answer := body(e.do(http.MethodPost, "/"+c.page+"/qualita", url.Values{"qualita": {"1080p"}}, htmx))
			if !regexp.MustCompile(`id="qualita-nota" aria-live="polite" data-brief>Per quest[^<]+mai più del 1080p`).MatchString(answer) || !strings.Contains(answer, "<h3>Qualità: 1080p</h3>") ||
				!strings.Contains(page, `hx-select-oob="#qualita-nota,#richiesta-dettagli"`) {
				t.Errorf("the answer to the choice does not confirm it:\n%s", answer)
			}
			req, err := e.st.Request(ctx, reqs[0].ID)
			after, _ := e.st.Items(ctx, reqs[0].ID)
			if e.post("/"+c.page+"/qualita", url.Values{"qualita": {"auto"}}); strings.Contains(body(e.get("/"+c.page)), `id="dettagli"`) {
				t.Error("«Dettagli» for the automatic quality, which says nothing")
			}
			if err != nil || req.Quality != 1080 || len(before) != len(after) || before[0].State != after[0].State {
				t.Errorf("saved %d, %v; items %v, were %v", req.Quality, err, after, before)
			}
		})
	}
}

// «Segui» on a show not requested takes the quality chosen too.
func TestFollowTakesTheQuality(t *testing.T) {
	e := newEnv(t)
	e.post("/titolo/tv/1399/segui", url.Values{"qualita": {"2160p"}})
	if reqs, err := e.st.Requests(context.Background()); err != nil || len(reqs) != 1 || reqs[0].Quality != 2160 || !reqs[0].Followed {
		t.Errorf("%+v, %v", reqs, err)
	}
}

// The automatic one says the value of the settings, and the other two are there
// whatever it is.
func TestTheAutomaticQualitySaysTheSettings(t *testing.T) {
	for tv, want := range map[string]string{"1080p": "Qualità: automatica (1080p)", "2160p": "Qualità: automatica (2160p)"} {
		l, _, _ := westworldWith(t, store.GrabImported, false, func(o *Options) {
			o.Settings = &memSettings{m: map[string]string{"MAX_RESOLUTION_TV": tv}}
		})
		menu := reQuality.FindString(body(l.get("/titolo/tv/87108")))
		for _, s := range []string{want, "Qualità: 1080p<", "Qualità: 2160p anche se pesante<"} {
			if !strings.Contains(menu, s) {
				t.Errorf("settings %s: no %q in %s", tv, s, menu)
			}
		}
	}
}
