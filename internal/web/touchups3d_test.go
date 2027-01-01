package web

import (
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

// Block 3d: touch-ups of the interface (filmography, panel of a request that only
// follows, button «Segui», sentence of the summary, bar of «Download»).

func cssWithoutComments(e *env) string {
	return regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(body(e.get("/static/app.css")), "")
}

// Filmography: the card is a column, the card takes the free height of its row of the
// grid and the button is at the bottom with the whole width, the same for a film
// (a form with a button) and for a show (a form too, GET: the same element); the words stay different.
func TestFilmographyButtonsAreAlignedAndEqual(t *testing.T) {
	e := newEnv(t)
	e.connery()
	w := e.get("/persone/738")
	mustStatus(t, w, http.StatusOK)
	page := body(w)
	film := regexp.MustCompile(`<form method="post" action="titolo/movie/500/richiedi">.*?</form>`).FindString(page)
	show := regexp.MustCompile(`<form method="get" action="titolo/tv/600">.*?</form>`).FindString(page)
	if film == "" || show == "" {
		t.Fatalf("no button of a film (%q) or of a show (%q) in the page", film, show)
	}
	if !strings.Contains(film, `<button class="btn small" type="submit">Richiedi</button>`) || !strings.Contains(show, `<button class="btn small" type="submit">Richiedi…</button>`) {
		t.Errorf("the words changed:\n%s\n%s", film, show)
	}
	// Both are inside the card of the credit, after the link of the title.
	if n := strings.Count(page, `class="credit"`); n < 3 {
		t.Fatalf("%d credits", n)
	}
	css := cssWithoutComments(e)
	for _, want := range []string{
		`.credit { display: flex; flex-direction: column;`,
		`.credit > .card, .credit > .cardwrap { flex: 1 1 auto; }`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("the CSS lacks %q", want)
		}
	}
	// A card without a button (title already requested) has no empty place that would move the others.
	for _, c := range regexp.MustCompile(`(?s)<div class="credit">.*?</div>\n?`).FindAllString(page, -1) {
		if strings.Contains(c, "b-requested") && strings.Contains(c, "Richiedi") {
			t.Errorf("a card of a requested title has a button:\n%s", c)
		}
	}
}

// A request that only follows has no row of actions in its panel, a request with
// seasons has it (even when it has nothing in the library); the link to add a torrent
// by hand is still on the page.
func TestPanelOfARequestThatOnlyFollowsHasNoActions(t *testing.T) {
	e := newEnv(t)
	e.oneSeasonShow()
	if w, _ := e.followRequest(store.Request{TMDBID: 1399}, followOff); w.Code != http.StatusOK {
		t.Fatalf("follow: %d", w.Code)
	}
	page := body(e.get("/titolo/tv/1399"))
	panel := rePanelOrPlace.FindString(page)
	if !strings.Contains(panel, `class="panel"`) {
		t.Fatalf("no panel:\n%s", page)
	}
	for _, gone := range []string{`class="actions"`, "Cerca ora", "Release trovate", "Aggiungi un torrent…", "Elimina tutto…", ">Elimina…<"} {
		if strings.Contains(panel, gone) {
			t.Errorf("the panel of a request that only follows has %q:\n%s", gone, panel)
		}
	}
	if !strings.Contains(page, "Hai già il torrent? Aggiungilo a mano") {
		t.Errorf("the page of a request that only follows has no link «Hai già il torrent?»:\n%s", page)
	}

	// With a season asked for, still nothing in the library: the row is as it was.
	e2 := newEnv(t)
	e2.oneSeasonShow()
	if _, _, err := e2.st.AddRequest(t.Context(), store.Request{Kind: "tv", TMDBID: 1399, Title: "Serie in corso", Year: 2024, Followed: true}, []store.Item{{Season: 1}}); err != nil {
		t.Fatal(err)
	}
	panel2 := rePanelOrPlace.FindString(body(e2.get("/titolo/tv/1399")))
	for _, want := range []string{`class="actions"`, "Cerca ora", "Release trovate", "Aggiungi un torrent…", "Elimina tutto…"} {
		if !strings.Contains(panel2, want) {
			t.Errorf("the panel of a request with a season lacks %q", want)
		}
	}
}

// «Segui le future stagioni» is transparent like «Nella tua lista»: on, the check mark
// (the drawing) before the text, amber; off, no icon.
func TestFollowButtonLooksLikeTheListButton(t *testing.T) {
	e := newEnv(t)
	e.oneSeasonShow()
	off := buttonWith(followOff).FindString(body(e.get("/titolo/tv/1399")))
	if off == "" || strings.Contains(off, "<svg") || strings.Contains(off, "✓") {
		t.Errorf("the button off: %q", off)
	}
	if w, _ := e.followRequest(store.Request{TMDBID: 1399}, followOff); w.Code != http.StatusOK {
		t.Fatalf("follow: %d", w.Code)
	}
	on := buttonWith(followOn).FindString(body(e.get("/titolo/tv/1399")))
	if on == "" || !strings.Contains(on, `aria-pressed="true"`) || strings.Contains(on, "✓") {
		t.Errorf("the button on: %q", on)
	}
	css := cssWithoutComments(e)
	for _, want := range []string{
		`.btn.followtoggle { background: var(--ghost-bg); border-color: var(--ghost-line); }`,
		`.btn.followtoggle.on, .btn.followtoggle.on:hover { color: var(--accent-warm); border-color: var(--accent-warm); }`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("the CSS lacks %q", want)
		}
	}
}

// The summary of a form with «Segui» on and nothing chosen: «Scegli le stagioni da
// aggiungere.» when there are seasons out to add (the page and the sentence the form
// asks for at each change), the old sentence when there are none.
func TestSummaryWithFollowAndNothingChosen(t *testing.T) {
	e := newEnv(t)
	e.oneSeasonShow()
	// Followed, the request has no season: the one season that is out can be added.
	if w, _ := e.followRequest(store.Request{TMDBID: 1399}, followOff); w.Code != http.StatusOK {
		t.Fatalf("follow: %d", w.Code)
	}
	r, err := e.st.RequestByTMDB(t.Context(), "tv", 1399)
	if err != nil {
		t.Fatal(err)
	}
	if !r.Followed {
		t.Fatal("not followed")
	}
	w := e.get("/titolo/tv/1399/riepilogo")
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Scegli le stagioni da aggiungere.")
	mustNotContain(t, w, "Per ora non c&#39;è niente da chiedere")
}

// The load of the wide bar of «Download» wraps between its pieces, never inside one.
func TestDownloadBarLoadWrapsBetweenPieces(t *testing.T) {
	e := newEnv(t)
	if !strings.Contains(cssWithoutComments(e), ".dlload .piece { white-space: nowrap; }") {
		t.Error("a piece of the load wraps inside")
	}
	f := &fakeDownloads{}
	d := dlEnv(t, f)
	f.items = someTorrents(d.now)
	if m := regexp.MustCompile(`data-t="active">(<span class="piece">[^<·]+</span> ?){2}</span>`).FindString(body(d.get("/download"))); m == "" {
		t.Error("the load is not in pieces")
	}
	js := body(e.get("/static/downloads.js"))
	if !strings.Contains(js, `if (k === "active")`) {
		t.Error("the script does not keep the pieces of the load whole when it refreshes it")
	}
}

// The button «Richiedi» has one style for both models of card (the filmography's
// .card and the list's .cardwrap), for the form's button and for the link.
func TestRequestButtonOneStyleInEveryGrid(t *testing.T) {
	e := newEnv(t)
	css := cssWithoutComments(e)
	for _, want := range []string{
		`.credit > .card, .credit > .cardwrap { flex: 1 1 auto; }`,
		`.credit > form { display: flex; width: 100%; }`,
		`.credit .btn { flex: 1 1 auto; width: 100%; box-sizing: border-box; height: var(--ctl-h); background: var(--surface-2); border: 1px solid var(--line);`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("the CSS lacks %q", want)
		}
	}
}

func TestAddToListSaysAggiungiAllaLista(t *testing.T) {
	e := newEnv(t)
	for _, path := range []string{"/titolo/movie/192", "/esplora/tendenza"} {
		page := body(e.get(path))
		mustNotContain(t, e.get(path), "Aggiungi alla tua lista")
		if !strings.Contains(page, "Aggiungi alla lista") {
			t.Errorf("%s: no «Aggiungi alla lista»", path)
		}
	}
}

// Block 3f: «Richiedi» is the same element everywhere (a <button> in a form), for a
// film (POST) and for a show (GET to the page of the show), in both grids.
func TestRequestIsAlwaysAButton(t *testing.T) {
	e := newEnv(t)
	e.connery()
	page := body(e.get("/persone/738"))
	if strings.Contains(page, `<a class="btn small"`) {
		t.Error("a «Richiedi» of the filmography is a link")
	}
	if !strings.Contains(page, `<form method="get" action="titolo/tv/600"><button class="btn small" type="submit">Richiedi…</button></form>`) {
		t.Error("the show of the filmography has no button in a GET form")
	}
	for _, name := range []string{"list.html", "cards.html"} {
		src, err := os.ReadFile("templates/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(src), `<a class="btn small" href="titolo/tv/`) {
			t.Errorf("%s: «Richiedi…» is a link", name)
		}
	}
}

// Message 684, 3: the list button of the page of a title is one, among the buttons.
// On a phone it is «Lista», read aloud whole, and the menus after it take what
// is left of its line, also from inside their form: it is never alone on one.
func TestTheListButtonOfATitleIsShortOnAPhone(t *testing.T) {
	e := newEnv(t)
	page := body(e.get("/titolo/movie/192"))
	acts := page[strings.Index(page, `<div class="titleactions"`):]
	acts = acts[:strings.Index(acts, "</div>")]
	at := strings.Index(acts, `id="lb-actions"`)
	if at < 0 || strings.Count(page, `class="listbtn"`) != 1 || at > strings.Index(acts, `<select class="qual"`) {
		t.Errorf("the list button is not one, before the menus:\n%s", acts)
	}
	words := regexp.MustCompile(`(?s)<span class="longname">.*</svg> (.*?)</span><span class="shortname" aria-hidden="true">.*</svg> Lista</span></button>`)
	if m := words.FindStringSubmatch(acts); m == nil || m[1] != "Aggiungi alla lista" {
		t.Errorf("the words of the list button:\n%s", acts)
	}
	css := cssWithoutComments(e)
	i := strings.Index(css, ".listbtn .btn > .shortname { display: none; }")
	if i < 0 {
		t.Fatal("the short name is seen on a wide screen")
	}
	phone := css[i:]
	phone = phone[:strings.Index(phone, "\n}\n")]
	for _, want := range []string{"@media (max-width: 700px) {", ".listbtn .btn > .longname { position: absolute;", ".listbtn .btn > .shortname { display: inline-flex; }",
		".titleactions > .qualform { display: contents; }", ".titleactions .qual { flex: 1 1 11.5rem; min-width: 0; }"} {
		if !strings.Contains(phone, want) {
			t.Errorf("a phone lacks %q", want)
		}
	}
	// The answer of htmx holds the button as an out-of-band swap, in the new state.
	req := e.do(http.MethodPost, "/titolo/movie/192/lista/aggiungi", url.Values{"forma": {"bottone"}, "titolo": {"Il nome della rosa"}}, htmx)
	b := body(req)
	if m := words.FindStringSubmatch(b); strings.Count(b, `hx-swap-oob="true"`) != 1 || !strings.Contains(b, `id="lb-actions"`) || m == nil || m[1] != "Nella tua lista" {
		t.Errorf("the answer does not replace the button:\n%s", b)
	}
}
