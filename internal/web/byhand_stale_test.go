package web

import (
	"context"
	"io/fs"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// The pages that are old (message 684): who presses «Cerca e scegli» never gets
// a release sent by the program, and a title by hand never becomes automatic
// for a form of before. The forms are those of the pages.

func (h *handSite) listed() {
	h.t.Helper()
	if err := h.st.WatchlistAdd(context.Background(), store.WatchItem{Kind: "movie", TMDBID: handFilm, Title: "L'ultimo guardiano del ghiaccio"}); err != nil {
		h.t.Fatal(err)
	}
}

// The settings change after the page of a card, both ways: by hand every time.
func TestACardOfBeforeTheSettingsChanged(t *testing.T) {
	for _, c := range []struct{ shown, now, button string }{
		{config.ChoiceManual, config.ChoiceAuto, "Cerca e scegli"},
		{config.ChoiceAuto, config.ChoiceManual, "Richiedi"},
	} {
		t.Run(c.shown, func(t *testing.T) {
			h := newHandSite(t, c.shown, nil)
			h.offerFilm(3, 2)
			h.listed()
			f := formTo(t, body(h.get("/lista")), "titolo/movie/9001/richiedi")
			if f.button != c.button {
				t.Fatalf("the button: %+v", f)
			}
			h.settings.m[config.ReleaseChoiceKey] = c.now
			to := h.press(f)
			h.idle()
			if !h.request(tmdb.KindMovie, handFilm).ByHand || h.sent() != 0 || !strings.Contains(to, "/release") {
				t.Errorf("by hand %v, %d sent, leads to %s", h.request(tmdb.KindMovie, handFilm).ByHand, h.sent(), to)
			}
		})
	}
}

// The menu of the title says «automatica» and the settings change: it was chosen
// there, and it holds.
func TestTheMenuOfBeforeTheSettingsChanged(t *testing.T) {
	h := newHandSite(t, config.ChoiceAuto, nil)
	h.offerFilm(3, 2)
	f := formTo(t, body(h.get("/titolo/movie/9001")), "titolo/movie/9001/richiedi")
	h.settings.m[config.ReleaseChoiceKey] = config.ChoiceManual
	h.press(f)
	h.idle()
	if h.request(tmdb.KindMovie, handFilm).ByHand || h.sent() != 1 {
		t.Errorf("by hand %v, %d sent", h.request(tmdb.KindMovie, handFilm).ByHand, h.sent())
	}
}

// offerSeasons is a pack for each season of the show 9002.
func (h *handSite) offerSeasons() {
	h.offer(9, "Stazione.Borea.S01.ITA.1080p.WEB-DL.x265-ESEMPIO", "Stazione.Borea.S02.ITA.1080p.WEB-DL.x265-ESEMPIO")
}

// The page of a show not requested, with the menu by hand, while the show was
// requested automatic elsewhere: the request becomes by hand before its search;
// when it is busy nothing is asked at all.
func TestAPageByHandOfATitleRequestedMeanwhile(t *testing.T) {
	h := newHandSite(t, config.ChoiceManual, nil)
	h.offerSeasons()
	f := formTo(t, body(h.get("/titolo/tv/9002")), "titolo/tv/9002/richiedi")
	follow := formTo(t, body(h.get("/titolo/tv/9002")), "titolo/tv/9002/richiedi")
	h.settings.m[config.ReleaseChoiceKey] = config.ChoiceAuto
	auto := formTo(t, body(h.get("/titolo/tv/9002")), "titolo/tv/9002/richiedi")
	auto.fields["stagione"] = []string{"1"}
	h.press(auto)
	h.idle()
	req := h.request(tmdb.KindShow, handShow)
	if req.ByHand || h.sent() != 1 {
		t.Fatalf("the automatic request: by hand %v, %d sent", req.ByHand, h.sent())
	}

	h.srv.choiceWait = 20 * time.Millisecond
	unlock, err := h.st.RequestLocks().Lock(context.Background(), req.ID)
	if err != nil {
		t.Fatal(err)
	}
	f.fields["stagione"] = []string{"2"}
	w := h.do(http.MethodPost, "/"+f.action, f.fields, nil)
	running := h.srv.jobs.running(req.ID)
	unlock()
	items, err := h.st.Items(context.Background(), req.ID)
	if err != nil {
		t.Fatal(err)
	}
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "Il titolo è occupato") || running || len(items) != 1 || h.request(tmdb.KindShow, handShow).ByHand {
		t.Fatalf("busy: %d, searching %v, %d items", w.Code, running, len(items))
	}
	h.srv.choiceWait = choiceWait

	h.press(f)
	h.idle()
	if !h.request(tmdb.KindShow, handShow).ByHand || h.sent() != 1 {
		t.Errorf("by hand %v, %d sent, want 1", h.request(tmdb.KindShow, handShow).ByHand, h.sent())
	}

	// «Segui» of the same old page: the seasons to come are to be chosen too.
	if _, err := h.svc.SetByHand(context.Background(), req.ID, false); err != nil {
		t.Fatal(err)
	}
	if w := h.post("/titolo/tv/9002/segui", follow.fields); w.Code >= 400 {
		t.Fatalf("«Segui»: %d", w.Code)
	}
	if now := h.request(tmdb.KindShow, handShow); !now.ByHand || !now.Followed {
		t.Errorf("«Segui»: by hand %v, followed %v", now.ByHand, now.Followed)
	}
}

// «Aggiungi altre stagioni» sends the choice that its button shows: by hand it
// holds for a request that became automatic, automatic it changes nothing.
func TestMoreSeasonsFromAnOldPage(t *testing.T) {
	for _, c := range []struct{ shown, button string }{{config.ChoiceManual, "Cerca e scegli"}, {config.ChoiceAuto, "Richiedi"}} {
		t.Run(c.shown, func(t *testing.T) {
			h := newHandSite(t, c.shown, nil)
			h.offerSeasons()
			first := formTo(t, body(h.get("/titolo/tv/9002")), "titolo/tv/9002/richiedi")
			first.fields["stagione"] = []string{"1"}
			h.press(first)
			h.idle()
			before := h.sent()
			more := formTo(t, body(h.get("/titolo/tv/9002")), "titolo/tv/9002/richiedi")
			if more.button != c.button || more.fields.Get("sceltamostrata") != c.shown || more.fields.Has("chisceglie") {
				t.Fatalf("the form: %+v", more)
			}
			// The other page, where the choice changes.
			if _, err := h.svc.SetByHand(context.Background(), h.request(tmdb.KindShow, handShow).ID, c.shown == config.ChoiceAuto); err != nil {
				t.Fatal(err)
			}
			more.fields["stagione"] = []string{"2"}
			h.press(more)
			h.idle()
			if !h.request(tmdb.KindShow, handShow).ByHand || h.sent() != before {
				t.Errorf("by hand %v, %d sent, want %d", h.request(tmdb.KindShow, handShow).ByHand, h.sent(), before)
			}
		})
	}
}

// The menu «automatica» of an old page on a title that is by hand now.
func TestAnAutomaticFormNeverChangesATitleByHand(t *testing.T) {
	h := newHandSite(t, config.ChoiceAuto, nil)
	h.offerFilm(3, 2)
	f := formTo(t, body(h.get("/titolo/movie/9001")), "titolo/movie/9001/richiedi")
	h.settings.m[config.ReleaseChoiceKey] = config.ChoiceManual
	h.press(formTo(t, body(h.get("/titolo/movie/9001")), "titolo/movie/9001/richiedi"))
	h.idle()
	h.press(f)
	h.idle()
	if !h.request(tmdb.KindMovie, handFilm).ByHand || h.sent() != 0 {
		t.Errorf("by hand %v, %d sent", h.request(tmdb.KindMovie, handFilm).ByHand, h.sent())
	}
}

// «Release trovate» of a title by hand says that «Rifai la ricerca» sends
// nothing: pressed after the choice went back to the program, it sends nothing;
// the page after says that it does, and then it does (message 687).
func TestSearchAgainDoesWhatItsPageSaid(t *testing.T) {
	h := newHandSite(t, config.ChoiceManual, nil)
	h.offerFilm(3, 1)
	list := h.press(formTo(t, body(h.get("/titolo/movie/9001")), "titolo/movie/9001/richiedi"))
	h.idle()
	again := strings.TrimPrefix(strings.Split(list, "?")[0], "/") + "/rifai"
	page := body(h.get(list))
	if !strings.Contains(page, "non invia né sostituisce nulla") {
		t.Fatal("the page does not say that nothing is sent")
	}
	if _, err := h.svc.SetByHand(t.Context(), h.request(tmdb.KindMovie, handFilm).ID, false); err != nil {
		t.Fatal(err)
	}
	h.press(formTo(t, page, again))
	h.idle()
	if h.sent() != 0 {
		t.Fatal("sent by a page that said it would not")
	}
	page = body(h.get(list))
	if !strings.Contains(page, "e invia la migliore release") || !strings.Contains(page, "Non è stato inviato né sostituito nulla") {
		t.Error("the page after")
	}
	h.press(formTo(t, page, again))
	h.idle()
	if h.sent() != 1 {
		t.Errorf("%d sent by a page that said it would", h.sent())
	}
}

// The same when the choice goes back to the program while that search runs.
func TestSearchAgainDoesWhatItsPageSaidToItsEnd(t *testing.T) {
	h := newHandSite(t, config.ChoiceManual, nil)
	h.offerFilm(3, 1)
	list := h.press(formTo(t, body(h.get("/titolo/movie/9001")), "titolo/movie/9001/richiedi"))
	h.idle()
	page, gate := body(h.get(list)), make(chan struct{})
	h.mu.Lock()
	h.gate = gate
	h.mu.Unlock()
	h.press(formTo(t, page, strings.TrimPrefix(strings.Split(list, "?")[0], "/")+"/rifai"))
	req := h.request(tmdb.KindMovie, handFilm)
	time.Sleep(50 * time.Millisecond) // the search is at the gate, or takes its request after: both must hold
	if _, err := h.svc.SetByHand(t.Context(), req.ID, false); err != nil {
		t.Fatal(err)
	}
	close(gate)
	h.idle()
	if h.sent() != 0 {
		t.Error("sent by a page that said it would not")
	}
}

// «Hai già il torrent?» of a title not requested: the form has the menu «Scelta»
// as the page of the title had it (app.js writes it in the link), or as the
// settings say, and the request made by the confirmation has that choice.
func TestTheChoiceGoesWithTheTorrentOfANewTitle(t *testing.T) {
	raw, err := fs.ReadFile(assets, "static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(raw)
	if !strings.Contains(js, `a[href^="titolo/"][href*="/torrent"]`) || !strings.Contains(js, `"?chisceglie=" + encodeURIComponent(menu.value)`) {
		t.Error("app.js does not put the choice in the link")
	}
	for _, c := range []struct {
		settings, query, picked string
		want                    bool
	}{
		{config.ChoiceAuto, "?chisceglie=" + config.ChoiceManual, "", true},
		{config.ChoiceManual, "?chisceglie=" + config.ChoiceAuto, "", false},
		{config.ChoiceManual, "", "", true},
		{config.ChoiceAuto, "", config.ChoiceManual, true},
	} {
		h := newHandSite(t, c.settings, nil)
		mustContain(t, h.get("/titolo/movie/9001"), `<a href="titolo/movie/9001/torrent">`)
		f := formTo(t, body(h.get("/titolo/movie/9001/torrent"+c.query)), "titolo/movie/9001/torrent")
		if c.picked != "" {
			f.fields.Set(choiceField, c.picked)
		}
		f.fields.Set("sorgente", "magnet:?xt=urn:btih:"+hash40("c")+"&dn=L.Ultimo.Guardiano.Del.Ghiaccio.2024.ITA.1080p")
		h.take(f)
		if got := h.request(tmdb.KindMovie, handFilm).ByHand; got != c.want {
			t.Errorf("%+v: by hand %v", c, got)
		}
	}
}
