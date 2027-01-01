package web

import (
	"context"
	"io/fs"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// textOf is a page as it is read, without tags.
func textOf(page string) string {
	page = regexp.MustCompile(`(?s)<(script|style|noscript|title)\b.*?</(script|style|noscript|title)>`).ReplaceAllString(page, " ")
	return strings.Join(strings.Fields(strings.ReplaceAll(handTags.ReplaceAllString(page, " "), "&#39;", "'")), " ")
}

func must684(t *testing.T, page string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(page, p) {
			t.Fatalf("no %q in:\n%s", p, page)
		}
	}
}

func hrefOf(t *testing.T, page, label string) string {
	t.Helper()
	m := regexp.MustCompile(`<a class="[^"]*"[^>]* href="([^"]+)"[^>]*>` + regexp.QuoteMeta(label)).FindStringSubmatch(strings.ReplaceAll(page, "&#39;", "'"))
	if m == nil {
		t.Fatalf("no link %q in:\n%s", label, page)
	}
	return "/" + strings.ReplaceAll(m[1], "&amp;", "&")
}

// A film by hand from its page: the button, the list that fills by itself, «Da
// scegliere» everywhere, and the release the person takes.
func TestAFilmByHandFromItsPage(t *testing.T) {
	h := newHandSite(t, config.ChoiceManual, nil)
	h.offerFilm(6, 8)
	h.gate = make(chan struct{})
	f := formTo(t, body(h.get("/titolo/movie/9001")), "titolo/movie/9001/richiedi")
	if f.button != "Cerca e scegli" || f.fields.Get("chisceglie") != config.ChoiceManual {
		t.Fatalf("the form: %+v", f)
	}
	list := h.press(f)
	if !strings.HasSuffix(strings.Split(list, "?")[0], "/release") {
		t.Fatalf("it leads to %s", list)
	}
	page := body(h.get(list))
	must684(t, page, "Sto cercando le release: compaiono qui da sole", `hx-trigger="every 3s"`, "<noscript>")
	ask := "/" + strings.ReplaceAll(regexp.MustCompile(`id="schede" hx-get="([^"]+)"`).FindStringSubmatch(page)[1], "&amp;", "&")
	if w := h.do(http.MethodGet, ask, nil, htmx); w.Header().Get("HX-Refresh") != "" || !strings.Contains(body(w), "attesa=corso") {
		t.Errorf("while it searches the page loads again, or stops asking: %v\n%s", w.Header(), w.Body)
	}
	close(h.gate)
	h.idle()
	if w := h.do(http.MethodGet, ask, nil, htmx); w.Header().Get("HX-Refresh") != "true" {
		t.Error("the search ended and the page does not load again")
	}
	if h.sent() != 0 {
		t.Fatalf("%d releases sent by the program", h.sent())
	}
	page = body(h.get(list))
	if n := strings.Count(page, ">Usa questa</button>"); n != 6 {
		t.Errorf("%d releases to take, want 6", n)
	}
	if strings.Contains(page, "invia la migliore release") {
		t.Error("«Rifai la ricerca» promises to send")
	}

	title := body(h.get("/titolo/movie/9001"))
	must684(t, title, `k-to_choose">Da scegliere</p>`, "14 release trovate, 6 adatte", "<h3>Scelta: la faccio io</h3>")
	if to := hrefOf(t, title, "Scegli…"); to != list {
		t.Errorf("«Scegli…» leads to %s, not %s", to, list)
	}
	lib := body(h.get("/richieste"))
	must684(t, lib, `b-to_choose" title="Da scegliere">Da scegliere</span>`, "14 release trovate, 6 adatte", `href="richieste?filtro=da-scegliere">Da scegliere <span class="count">1</span>`, `>Problemi <span class="count">0</span>`)
	if to := hrefOf(t, lib, "Scegli…"); to != list {
		t.Errorf("«Scegli…» of the library leads to %s", to)
	}
	if only := body(h.get("/richieste?filtro=da-scegliere")); strings.Count(only, `<article class="card req">`) != 1 {
		t.Error("the filter does not show the title")
	}
	if strings.Contains(textOf(body(h.get("/home/mie"))), "Nessuna release") {
		t.Error("the home says «Nessuna release»")
	}

	form := formTo(t, page, strings.TrimPrefix(strings.Split(list, "?")[0], "/")+"/scegli")
	if form.button != "Usa questa" {
		t.Fatalf("the first form: %+v", form)
	}
	h.take(form)
	if now := body(h.get("/titolo/movie/9001")); strings.Contains(now, "Scegli…") || strings.Contains(now, "Da scegliere") {
		t.Error("still to be chosen with its download there")
	}
	if strings.Contains(body(h.get("/richieste")), "filtro=da-scegliere") {
		t.Error("the filter is there with nothing to choose")
	}
}

// One release: the words in the singular.
func TestOneReleaseToChoose(t *testing.T) {
	h := newHandSite(t, config.ChoiceManual, nil)
	h.offerFilm(1, 0)
	h.press(formTo(t, body(h.get("/titolo/movie/9001")), "titolo/movie/9001/richiedi"))
	h.idle()
	must684(t, body(h.get("/titolo/movie/9001")), "1 release trovata, 1 adatta</span>")
}

// The automatic title is as before: the button, where it leads, what it sends.
func TestAnAutomaticTitleIsAsBefore(t *testing.T) {
	h := newHandSite(t, config.ChoiceAuto, nil)
	h.offerFilm(3, 2)
	page := body(h.get("/titolo/movie/9001"))
	f := formTo(t, page, "titolo/movie/9001/richiedi")
	if f.button != "Richiedi" || f.fields.Get("chisceglie") != config.ChoiceAuto {
		t.Fatalf("%+v", f)
	}
	if !strings.Contains(page, `id="scelta-nota" aria-live="polite"></p>`) {
		t.Error("a line under the menu for the choice there has always been")
	}
	if to := h.press(f); to != "/titolo/movie/9001" {
		t.Errorf("it leads to %s", to)
	}
	h.idle()
	if h.sent() != 1 {
		t.Fatalf("%d sent, want 1", h.sent())
	}
	for _, at := range []string{"/titolo/movie/9001", "/richieste"} {
		if p := body(h.get(at)); strings.Contains(p, "Da scegliere") || strings.Contains(p, "chooseline") || strings.Contains(p, "choosebox") {
			t.Errorf("%s speaks of a choice", at)
		}
	}
}

// Every place with a button to request follows the settings, read at each page,
// and a form without the menu sends the choice that its button shows.
func TestEveryButtonToRequestFollowsTheSettings(t *testing.T) {
	for choice, want := range map[string]string{config.ChoiceAuto: "Richiedi", config.ChoiceManual: "Cerca e scegli"} {
		t.Run(choice, func(t *testing.T) {
			h := newHandSite(t, "", nil)
			ctx := context.Background()
			h.connery()
			for _, it := range []store.WatchItem{{Kind: "movie", TMDBID: handFilm, Title: "L'ultimo guardiano del ghiaccio"}, {Kind: "tv", TMDBID: handShow, Title: "Stazione Borea"}} {
				if err := h.st.WatchlistAdd(ctx, it); err != nil {
					t.Fatal(err)
				}
			}
			h.settings.m[config.ReleaseChoiceKey] = choice // changed after the start
			other := map[string]string{"Richiedi": "Cerca e scegli", "Cerca e scegli": "Richiedi"}[want]
			seen := 0
			for _, at := range []string{"/home/hero", "/lista", "/persone/738", "/titolo/movie/9001", "/titolo/tv/9002", "/titolo/tv/9004"} {
				page := body(h.get(at))
				n := len(regexp.MustCompile(`>`+want+`…?</(button|a)>`).FindAllString(page, -1))
				if n == 0 || regexp.MustCompile(`>`+other+`…?</(button|a)>`).MatchString(page) {
					t.Errorf("%s: %d buttons «%s», or some «%s»", at, n, want, other)
				}
				seen += n
			}
			for _, at := range []string{"/home/hero", "/persone/738", "/lista"} {
				page := body(h.get(at))
				forms := regexp.MustCompile(`action="(titolo/movie/\d+/richiedi)"`).FindAllStringSubmatch(page, -1)
				for _, m := range forms {
					if f := formTo(t, page, m[1]); f.button != want || f.fields.Get("sceltamostrata") != choice || f.fields.Has("chisceglie") {
						t.Fatalf("%s: %+v", at, f)
					}
				}
				if len(forms) == 0 {
					t.Errorf("%s: no film to request", at)
				}
			}
			f := formTo(t, body(h.get("/lista")), "titolo/movie/9001/richiedi")
			to := h.press(f)
			if by := h.request(tmdb.KindMovie, handFilm).ByHand; by != (choice == config.ChoiceManual) || strings.Contains(to, "/release") != by {
				t.Errorf("by hand %v, leads to %s", by, to)
			}
			h.idle()
		})
	}
}

// The menu of the page wins over the settings, in both ways, also for «Segui».
func TestTheMenuOfTheFormWins(t *testing.T) {
	h := newHandSite(t, config.ChoiceAuto, nil)
	f := formTo(t, body(h.get("/titolo/tv/9002")), "titolo/tv/9002/richiedi")
	f.fields.Set("chisceglie", config.ChoiceManual)
	f.fields["stagione"] = []string{"1", "2"}
	if to := h.press(f); to != "/titolo/tv/9002" {
		t.Errorf("two seasons lead to %s", to)
	}
	h.idle()
	if !h.request(tmdb.KindShow, handShow).ByHand {
		t.Error("the show is not by hand")
	}
	h.settings.m[config.ReleaseChoiceKey] = config.ChoiceManual
	if w := h.post("/titolo/tv/9004/segui", url.Values{"chisceglie": {config.ChoiceAuto}}); w.Code >= 400 || h.request(tmdb.KindShow, handShort).ByHand {
		t.Errorf("«Segui»: %d", w.Code)
	}
	if w := h.post("/titolo/movie/9001/richiedi", url.Values{"chisceglie": {"forse"}}); w.Code != http.StatusBadRequest {
		t.Errorf("a wrong choice: %d", w.Code)
	}
	if w := h.post("/titolo/movie/9001/richiedi", url.Values{"sceltamostrata": {"forse"}}); w.Code != http.StatusBadRequest {
		t.Errorf("a wrong choice shown: %d", w.Code)
	}
}

// A show with one season leads to the list of that season.
func TestAShowWithOneSeasonLeadsToItsList(t *testing.T) {
	h := newHandSite(t, config.ChoiceManual, nil)
	h.offer(9, "La.Costa.Dei.Venti.S01.ITA.1080p.WEB-DL.x265-ESEMPIO")
	list := h.press(formTo(t, body(h.get("/titolo/tv/9004")), "titolo/tv/9004/richiedi"))
	must684(t, list, "/release?episodio=0&stagione=1")
	h.idle()
	must684(t, body(h.get(list)), "La.Costa.Dei.Venti.S01.ITA", ">Usa questa</button>")
}

// A season that comes later has nothing to choose yet: its request leads to the
// page of the show, which says so, not to a list that stays empty (message 687).
func TestASeasonNotOutLeadsToTheShow(t *testing.T) {
	h := newHandSite(t, config.ChoiceManual, func(o *Options) {
		tm, air := o.TMDB.(*fakeTMDB), time.Now().AddDate(1, 0, 0)
		sh := tm.shows[handShow]
		sh.Seasons = append(slices.Clone(sh.Seasons), tmdb.SeasonSummary{Number: 3, Name: "Stagione 3", EpisodeCount: 1, AirDate: air})
		tm.shows[handShow] = sh
		tm.seasons[handShow][3] = tmdb.Season{Number: 3, AirDate: air, Episodes: []tmdb.Episode{{Number: 1, Name: "Il ritorno", AirDate: air}}}
	})
	for season, want := range map[string]string{"3": "/titolo/tv/9002", "2": "/release?episodio=0&stagione=2"} {
		f := formTo(t, body(h.get("/titolo/tv/9002")), "titolo/tv/9002/richiedi")
		f.fields["stagione"] = []string{season}
		if to := h.press(f); !strings.HasSuffix(to, want) {
			t.Errorf("season %s leads to %s, want %s", season, to, want)
		}
		h.idle()
	}
}

// The menu of a title requested: it saves at once, the note says what happens,
// the panel comes with it; the guard and the values are those of every POST.
func TestTheChoiceOfARequestedTitle(t *testing.T) {
	h := newHandSite(t, config.ChoiceManual, nil)
	h.offerFilm(2, 1)
	h.press(formTo(t, body(h.get("/titolo/movie/9001")), "titolo/movie/9001/richiedi"))
	h.idle()
	page := body(h.get("/titolo/movie/9001"))
	f := formTo(t, page, "titolo/movie/9001/scelta")
	must684(t, page, `id="scelta-form" method="post" action="titolo/movie/9001/scelta" hx-post="titolo/movie/9001/scelta" hx-trigger="change"`, `hx-select-oob="#scelta-nota,#scelta-mostrata,#richiesta"`)
	if f.button != "Salva" || f.fields.Get("chisceglie") != config.ChoiceManual || len(f.fields) != 1 {
		t.Fatalf("%+v", f)
	}
	for _, hd := range []map[string]string{{"Origin": "http://altrove.example"}, {"Host": "x"}} {
		if w := h.do(http.MethodPost, "/"+f.action, url.Values{"chisceglie": {config.ChoiceAuto}}, hd); hd["Origin"] != "" && w.Code != http.StatusForbidden {
			t.Errorf("another origin: %d", w.Code)
		}
		if hd["Origin"] != "" && !h.request(tmdb.KindMovie, handFilm).ByHand {
			t.Fatal("changed from another origin")
		}
	}
	f.fields.Set("chisceglie", config.ChoiceManual)
	h.press(f) // without the script
	answer := body(h.do(http.MethodPost, "/"+f.action, url.Values{"chisceglie": {config.ChoiceAuto}}, htmx))
	must684(t, answer, `id="scelta-nota" aria-live="polite">Sceglie Eminenza: quello che era da scegliere lo prende al prossimo giro di ricerche.</p>`, `<section id="richiesta"`)
	if strings.Contains(answer, "Scegli…") || h.request(tmdb.KindMovie, handFilm).ByHand {
		t.Error("the panel still asks to choose, or nothing was saved")
	}
	answer = body(h.do(http.MethodPost, "/"+f.action, url.Values{"chisceglie": {config.ChoiceManual}}, htmx))
	must684(t, answer, "Scegli tu: niente si ferma e niente si toglie.", "Da ora Eminenza cerca", "3 release trovate, 2 adatte")
	if later := body(h.get("/titolo/movie/9001")); strings.Contains(later, ">Scegli tu:") || strings.Contains(textOf(later), "Da ora") ||
		!strings.Contains(textOf(later), "Scelta: la faccio io Eminenza cerca e ti mostra le release trovate: non scarica niente finché non ne scegli una.") {
		t.Error("«Dettagli» speaks of the moment of the change, or says nothing")
	}
	for _, v := range []url.Values{{}, {"chisceglie": {"forse"}}} {
		if w := h.post("/"+f.action, v); w.Code != http.StatusBadRequest {
			t.Errorf("%v: %d", v, w.Code)
		}
	}
	if w := h.post("/titolo/movie/9003/scelta", url.Values{"chisceglie": {config.ChoiceAuto}}); w.Code != http.StatusNotFound {
		t.Errorf("a title with no request: %d", w.Code)
	}

	// The title busy: a message, not a wait without end, and nothing changed.
	h.srv.choiceWait = 20 * time.Millisecond
	unlock, err := h.st.RequestLocks().Lock(context.Background(), h.request(tmdb.KindMovie, handFilm).ID)
	if err != nil {
		t.Fatal(err)
	}
	w := h.do(http.MethodPost, "/"+f.action, url.Values{"chisceglie": {config.ChoiceAuto}}, htmx)
	unlock()
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "Il titolo è occupato") || !h.request(tmdb.KindMovie, handFilm).ByHand {
		t.Errorf("busy: %d %s", w.Code, w.Body)
	}
}

// Season by season and episode by episode: what there is to choose, its words
// and its list.
func TestToChooseBySeasonAndEpisode(t *testing.T) {
	h := newHandSite(t, config.ChoiceManual, nil)
	h.offer(9, "Stazione.Borea.S01.ITA.1080p.WEB-DL.x265-ESEMPIO", "Stazione.Borea.S01.1080p.WEB-DL.ENG.x265-PROVA")
	h.offer(1.5, "Stazione.Borea.S02E03.ITA.1080p.WEB-DL.x265-ESEMPIO", "Stazione.Borea.S02E05.ITA.1080p.WEB-DL.x265-ESEMPIO")
	f := formTo(t, body(h.get("/titolo/tv/9002")), "titolo/tv/9002/richiedi")
	f.fields["stagione"] = []string{"1", "2"}
	h.press(f)
	h.idle()
	// The first round leaves the episodes to the next ones: «Cerca ora» does all.
	h.press(formTo(t, body(h.get("/titolo/tv/9002")), regexp.MustCompile(`richieste/\d+/cerca`).FindString(body(h.get("/titolo/tv/9002")))))
	h.idle()
	if h.sent() != 0 {
		t.Fatal("sent by the program")
	}
	page := body(h.get("/titolo/tv/9002"))
	must684(t, page, `k-to_choose">Da scegliere</p>`, "3 voci: ")
	rows := regexp.MustCompile(`(?s)<tr class="seasonrow".*?</tr>`).FindAllString(page, -1)
	if len(rows) != 2 {
		t.Fatalf("%d seasons", len(rows))
	}
	must684(t, rows[0], "da scegliere", "1 adatta</span>")
	must684(t, hrefOf(t, rows[0], "Scegli…"), "episodio=0&stagione=1")
	must684(t, rows[1], "da scegliere", "2 puntate da scegliere")
	must684(t, hrefOf(t, rows[1], "Scegli…"), "episodio=3&stagione=2")
	src := regexp.MustCompile(`hx-get="(richieste/\d+/stagione/2/episodi)"`).FindStringSubmatch(page)
	eps := regexp.MustCompile(`(?s)<li.*?</li>`).FindAllString(body(h.get("/"+src[1])), -1)
	if len(eps) != 6 {
		t.Fatalf("%d episodes", len(eps))
	}
	must684(t, eps[2], `st-choose">da scegliere</span>`, "1 adatta")
	must684(t, hrefOf(t, eps[2], "Scegli…"), "episodio=3&stagione=2")
	if strings.Contains(eps[0], "Scegli…") {
		t.Error("an episode with nothing to choose has the button")
	}
	must684(t, body(h.get(hrefOf(t, eps[2], "Scegli…"))), "Stazione.Borea.S02E03.ITA", ">Usa questa</button>")
}

// Nothing that fits: «Nessuna release», and the list opens all the same with the
// reasons, to take one refused.
func TestNothingThatFitsOpensTheListAllTheSame(t *testing.T) {
	h := newHandSite(t, config.ChoiceManual, nil)
	h.offer(5, "Il.Faro.Spento.2024.1080p.WEB-DL.ENG.H264-PROVA", "Il.Faro.Spento.2024.2160p.WEB-DL.ENG.H265-PROVA")
	list := h.press(formTo(t, body(h.get("/titolo/movie/9003")), "titolo/movie/9003/richiedi"))
	h.idle()
	page := body(h.get("/titolo/movie/9003"))
	must684(t, page, "Nessuna release adatta", "2 release trovate, nessuna adatta: puoi sceglierne una lo stesso.")
	if to := hrefOf(t, page, "Vedi l'elenco…"); to != list {
		t.Errorf("it leads to %s", to)
	}
	l := body(h.get(list))
	must684(t, l, ">Accetta comunque</button>")
	if strings.Contains(body(h.get("/richieste")), "Da scegliere") {
		t.Error("«Da scegliere» with nothing that fits")
	}
	h.offers = h.offers[:1]
	h.press(formTo(t, page, "richieste/"+strings.Split(list, "/")[2]+"/cerca"))
	h.idle()
	must684(t, body(h.get("/titolo/movie/9003")), "1 release trovata, nessuna adatta: puoi sceglierla lo stesso.")
	must684(t, textOf(body(h.get("/titolo/movie/9003"))), "Nessuna release adatta: si ricerca da sola più avanti. Le scartate")
}

// Nothing at all: the page of the list says that the search is over.
func TestAnEmptySearchByHandIsSaid(t *testing.T) {
	h := newHandSite(t, config.ChoiceManual, nil)
	list := h.press(formTo(t, body(h.get("/titolo/movie/9003")), "titolo/movie/9003/richiedi"))
	h.idle()
	must684(t, body(h.get(list)), "La ricerca è finita e non ha trovato nessuna release.")
}

// «Cerca ora» promises nothing to be sent.
func TestSearchNowByHandDoesNotPromise(t *testing.T) {
	h := newHandSite(t, config.ChoiceManual, nil)
	h.offerFilm(2, 1)
	list := h.press(formTo(t, body(h.get("/titolo/movie/9001")), "titolo/movie/9001/richiedi"))
	h.idle()
	h.press(formTo(t, body(h.get("/titolo/movie/9001")), "richieste/"+strings.Split(list, "/")[2]+"/cerca"))
	h.idle()
	must684(t, body(h.get("/titolo/movie/9001")), "2 release adatte da scegliere, non è stato inviato niente.")
	h.press(formTo(t, body(h.get(list)), strings.TrimPrefix(strings.Split(list, "?")[0], "/")+"/rifai"))
	h.idle()
	must684(t, body(h.get(list)), "2 release adatte da scegliere, non è stato inviato niente.")
	if h.sent() != 0 {
		t.Error("sent by the program")
	}
}

// A download that stopped: the title says so and leads to the list, where the
// usual plan replaces it.
func TestABlockedDownloadByHandLeadsToTheList(t *testing.T) {
	h := newHandSite(t, config.ChoiceManual, nil)
	h.offerFilm(3, 1)
	list := h.press(formTo(t, body(h.get("/titolo/movie/9001")), "titolo/movie/9001/richiedi"))
	h.idle()
	path := strings.TrimPrefix(strings.Split(list, "?")[0], "/")
	use := formTo(t, body(h.get(list)), path+"/scegli")
	h.take(use)
	id := h.request(tmdb.KindMovie, handFilm).ID
	h.block(id)
	page := body(h.get("/titolo/movie/9001"))
	must684(t, page, "k-blocked", "Il download si è bloccato: resta dov&#39;è, e puoi scegliere un&#39;altra release.")
	to := hrefOf(t, page, "Scegli un'altra…")
	next := formTo(t, body(h.get(to)), path+"/scegli")
	if next.button == "" || next.fields.Get("release") == use.fields.Get("release") {
		t.Fatalf("the list does not offer another one: %+v", next)
	}
	w := h.do(http.MethodPost, "/"+next.action, next.fields, nil)
	if text := textOf(body(w)); w.Code >= 400 || !strings.Contains(text, "ostitu") {
		t.Errorf("no plan to replace it: %d %s", w.Code, text)
	}
	h.do(http.MethodPost, "/titolo/movie/9001/scelta", url.Values{"chisceglie": {config.ChoiceAuto}}, nil)
	if strings.Contains(body(h.get("/titolo/movie/9001")), "Scegli un'altra…") {
		t.Error("the automatic title asks to choose")
	}
}

// The sentence of the form of the seasons does not promise a download.
func TestTheSummaryOfTheSeasonsByHand(t *testing.T) {
	h := newHandSite(t, config.ChoiceManual, nil)
	const says = "La release la scegli tu: niente si scarica da solo."
	page := body(h.get("/titolo/tv/9002"))
	must684(t, page, says, `hx-include="#chisceglie"`, "change from:body target:#chisceglie")
	src := "/titolo/tv/9002/riepilogo?stagione=1&chisceglie="
	must684(t, body(h.get(src+config.ChoiceManual)), says)
	if strings.Contains(body(h.get(src+config.ChoiceAuto)), says) {
		t.Error("the sentence does not follow the menu")
	}
}

// The two menus of a title requested, changed one after the other: the answer to
// one brings back its own form, never the other's as it was before (message 687).
func TestAMenuOfATitleTakesOnlyItsOwnPartOfTheAnswer(t *testing.T) {
	h := newHandSite(t, config.ChoiceManual, nil)
	h.offerSeasons()
	first := formTo(t, body(h.get("/titolo/tv/9002")), "titolo/tv/9002/richiedi")
	first.fields["stagione"] = []string{"1"}
	h.press(first)
	h.idle()
	page := body(h.get("/titolo/tv/9002"))
	ids := map[string]string{"qualita-form": "scelta", "scelta-form": "qualita"}
	for id, other := range ids {
		tag := regexp.MustCompile(`<form class="qualform" id="` + id + `"[^>]*>`).FindString(page)
		if attrOf(tag, "hx-target") != "this" || attrOf(tag, "hx-select") != "#"+id || strings.Contains(attrOf(tag, "hx-select-oob"), other) || strings.Contains(attrOf(tag, "hx-select-oob"), "azioni-titolo") {
			t.Errorf("%s takes more than its own: %s", id, tag)
		}
		for _, part := range strings.Split(attrOf(tag, "hx-select-oob"), ",") {
			if strings.Count(page, `id="`+strings.TrimPrefix(part, "#")+`"`) != 1 {
				t.Errorf("%s takes %s, which the page does not have", id, part)
			}
		}
	}
}

// The script finds the menu, its form, its line and the buttons that the server
// writes.
func TestTheScriptFollowsTheMenuOfTheChoice(t *testing.T) {
	raw, err := fs.ReadFile(assets, "static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(raw)
	must684(t, js, `"chisceglie": "scelta-nota"`, `"scelta-form": "scelta-nota"`, `"data-ask-" + menu.value`, `document.getElementById("scelta-mostrata")`, `shown.value = menu.value`, `"#richiedi .primary, .primary[form=stagioni], .reqsend .primary"`,
		`window.htmx.trigger(seasons, "change")`) // a choice not saved: the sentence under the button goes back too (message 687)
	h := newHandSite(t, config.ChoiceAuto, nil)
	for at, button := range map[string]string{"/titolo/movie/9001": `id="richiedi" method="post" action="titolo/movie/9001/richiedi"><button class="btn act primary"`,
		"/titolo/tv/9004": `<button class="btn act primary" type="submit" form="stagioni">`, "/titolo/tv/9002": `<button class="btn primary big" type="submit">`} {
		must684(t, body(h.get(at)), button, `<article class="title" data-ask-auto="Richiedi" data-ask-manual="Cerca e scegli">`, `id="scelta-nota"`, `id="chisceglie"`)
	}
}
