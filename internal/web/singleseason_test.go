package web

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// twoSeasonsOut adds the show 1400, a show in production like 1399 but with
// two seasons out: the form of the seasons has something to choose. Season 2
// has started and its episodes are all to come (what 1399 has as «announced»
// is, here, a season out with nothing aired yet), so the summaries read as
// those of 1399. Call it after overSeason1, which replaces the seasons.
func (e *env) twoSeasonsOut() {
	sh := e.tmdb.shows[1399]
	sh.ID, sh.Title, sh.OriginalTitle = 1400, "Serie con due stagioni", "Serie con due stagioni"
	sh.Seasons = []tmdb.SeasonSummary{sh.Seasons[0], {Number: 2, Name: "Stagione 2", EpisodeCount: 6, AirDate: time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)}}
	e.tmdb.shows[1400] = sh
	var s1, s2 tmdb.Season
	for i := 1; i <= 8; i++ {
		s1.Episodes = append(s1.Episodes, tmdb.Episode{Number: i, AirDate: time.Date(2024, 1, 7*i, 0, 0, 0, 0, time.UTC)})
	}
	for i := 1; i <= 6; i++ {
		s2.Episodes = append(s2.Episodes, tmdb.Episode{Number: i, AirDate: time.Date(2099, 1, i, 0, 0, 0, 0, time.UTC)})
	}
	if e.tmdb.seasons == nil {
		e.tmdb.seasons = map[int]map[int]tmdb.Season{}
	}
	e.tmdb.seasons[1400] = map[int]tmdb.Season{1: s1, 2: s2}
}

// A show with a single season out (1399: the second is only announced) has
// nothing to choose: no «Quali stagioni vuoi?», no «Tutte le stagioni», no
// «Ultima stagione», no list; one «Richiedi», in the line of the actions where
// the movies have theirs, that asks for that season (the form sent as the
// browser sends it), and «Segui le future stagioni» on.
func TestShowWithOneSeasonOutHasNothingToChoose(t *testing.T) {
	e := newEnv(t)
	w := e.get("/titolo/tv/1399")
	mustStatus(t, w, http.StatusOK)
	mustNotContain(t, w, "Quali stagioni vuoi?", "Tutte le stagioni", "Solo l'ultima", "Scelgo io", "Elenco delle stagioni", `type="checkbox" name="stagione"`, `class="seasonsbox"`, `href="titolo/tv/1399#stagioni"`)
	page := body(w)
	if n := strings.Count(page, ">Richiedi</button>"); n != 1 {
		t.Fatalf("%d buttons «Richiedi» on the page, want 1", n)
	}
	// the button is in the actions and belongs to the form of the seasons
	actions := page[strings.Index(page, `id="azioni-titolo"`):]
	actions = actions[:strings.Index(actions, "</div>")]
	if !strings.Contains(actions, `<button class="btn act primary" type="submit" form="stagioni">Richiedi</button>`) {
		t.Fatalf("no «Richiedi» of the form in the actions:\n%s", actions)
	}
	form := page[strings.Index(page, `id="stagioni"`):]
	form = form[:strings.Index(form, "</form>")]
	mustHave := []string{`<input type="hidden" name="stagione" value="1">`, `class="btn followtoggle" type="button" aria-pressed="false"`, `hx-post="titolo/tv/1399/segui"`, "Segui le future stagioni", `id="riepilogo"`, "Verranno cercati subito 8 episodi usciti della stagione 1."}
	for _, want := range mustHave {
		if !strings.Contains(form, want) {
			t.Errorf("the form lacks %q:\n%s", want, form)
		}
	}
	if strings.Contains(form, "data-last=") || strings.Contains(form, "stagioni 1 e 2") || strings.Contains(form, "stagione 2") {
		t.Errorf("the form still looks at a second season:\n%s", form)
	}
	// what the browser sends: the hidden season (the last season out: «Richiedi» follows by itself)
	vals := url.Values{}
	for _, m := range regexp.MustCompile(`<input type="hidden" name="([^"]+)" value="([^"]*)"`).FindAllStringSubmatch(form, -1) {
		vals.Add(m[1], m[2])
	}
	mustStatus(t, e.post("/titolo/tv/1399/richiedi", vals), http.StatusSeeOther)
	r, err := e.st.RequestByTMDB(context.Background(), "tv", 1399)
	if err != nil || !r.Followed {
		t.Fatalf("request %+v, %v: want followed", r, err)
	}
	items, _ := e.st.Items(context.Background(), r.ID)
	if len(items) != 1 || items[0].Season != 1 {
		t.Errorf("items = %+v, want season 1 only", items)
	}
}

// With two seasons out the choice stays, and the only «Richiedi» is the one
// under the seasons: none in the actions.
func TestShowWithTwoSeasonsOutKeepsTheChoiceAndOneButton(t *testing.T) {
	e := newEnv(t)
	e.overSeason1()
	e.twoSeasonsOut()
	w := e.get("/titolo/tv/1400")
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Quali stagioni vuoi?", "Tutte le stagioni", "Solo l'ultima", "Scelgo io", "Elenco delle stagioni (2)")
	page := body(w)
	if n := strings.Count(page, ">Richiedi</button>"); n != 1 {
		t.Fatalf("%d buttons «Richiedi» on the page, want 1", n)
	}
	actions := page[strings.Index(page, `id="azioni-titolo"`):]
	actions = actions[:strings.Index(actions, "</div>")]
	if strings.Contains(actions, "Richiedi") {
		t.Errorf("«Richiedi» in the actions of a show with seasons to choose:\n%s", actions)
	}
}

// A movie keeps its one button in the actions.
func TestMovieKeepsItsOneButton(t *testing.T) {
	e := newEnv(t)
	page := body(e.get("/titolo/movie/192"))
	if n := strings.Count(page, ">Richiedi</button>"); n != 1 {
		t.Fatalf("%d buttons «Richiedi» on the page of a movie, want 1", n)
	}
}
