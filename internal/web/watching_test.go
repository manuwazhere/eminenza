package web

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/view"
)

// watcher is a player with the files of the test; off, it has none.
type watcher struct {
	http.Handler
	files     []view.WatchFile
	searching bool // it gets ready still, and has no file
}

func (p *watcher) Status() view.PlayerStatus {
	return view.PlayerStatus{On: true, Searching: p.searching}
}
func (p *watcher) Files(_ context.Context, req store.Request) ([]view.WatchFile, error) {
	var out []view.WatchFile
	if p.searching {
		return nil, nil
	}
	for _, f := range p.files {
		f.Ref = fmt.Sprintf("%d-%d-%d", req.ID, f.Season, f.First)
		out = append(out, f)
	}
	return out, nil
}

func TestTheButtonsOfThePlayer(t *testing.T) {
	p := &watcher{Handler: http.NotFoundHandler()}
	e := newEnvWith(t, func(o *Options) { o.TorrentBrowser, o.Player = newFakeBrowser(t), p })
	r := e.seasonsShow(25)
	page := func() string { return body(e.do(http.MethodGet, fmt.Sprintf("/titolo/tv/%d", r.TMDBID), nil, nil)) }
	list := func() string {
		return body(e.do(http.MethodGet, fmt.Sprintf("/richieste/%d/stagione/1/episodi", r.ID), nil, htmx))
	}
	if strings.Contains(page()+list(), "data-guarda") {
		t.Error("a button with a player that does not work")
	}

	p.files = []view.WatchFile{{Season: 1, First: 2, Last: 3}, {Season: 1, First: 1, Last: 1}}
	button := func(episode int, code string) string {
		return fmt.Sprintf(`data-guarda="%d-1-%d"`, r.ID, episode) + "|" + code
	}
	html := page()
	actions := html[strings.Index(html, `id="azioni-titolo"`):]
	actions = actions[:strings.Index(actions, "</button>")]
	want := strings.Split(button(1, "Guarda S01E01"), "|")
	if !strings.Contains(actions, want[0]) || !strings.HasSuffix(actions, want[1]) {
		t.Errorf("the first button of the actions: %s", actions)
	}
	l := list()
	if n := strings.Count(l, fmt.Sprintf(`data-guarda="%d-1-2"`, r.ID)); n != 2 || strings.Count(l, "data-guarda") != 3 {
		t.Errorf("the file of two episodes has %d buttons:\n%s", n, l)
	}
	// Seen the first, the button is of the next one.
	if err := e.st.MarkSeen(context.Background(), store.WatchedKey{Kind: "tv", TMDBID: r.TMDBID, Season: 1, Episode: 1}, time.Hour, time.Now()); err != nil {
		t.Fatal(err)
	}
	if html = page(); !strings.Contains(html, "Guarda S01E02</button>") {
		t.Error("the button is not of the next episode")
	}

	// The window is once in the page, after everything that refreshes itself,
	// and no part of the page brings another one.
	if strings.Count(html, `id="player"`) != 1 || strings.Index(html, `id="player"`) < strings.Index(html, "</main>") {
		t.Error("the window is not once, outside of the content")
	}
	for _, part := range []string{"", "?parte=stato", "?parte=tabella"} {
		if strings.Contains(body(e.do(http.MethodGet, fmt.Sprintf("/richieste/%d/stato%s", r.ID, part), nil, htmx)), `id="player"`) {
			t.Errorf("the window is in the part %q", part)
		}
	}
	for _, f := range []string{"player.js", "player.css"} {
		if w := e.do(http.MethodGet, "/static/player/"+f, nil, nil); w.Code != http.StatusOK || !strings.Contains(html, "static/player/"+f) {
			t.Errorf("%s: %d", f, w.Code)
		}
	}
}

// The row «Continua a guardare», pressed as a browser does: what is sent is in
// the markup.
func TestTheRowOfWhatIsBeingWatched(t *testing.T) {
	ctx := context.Background()
	p := &watcher{Handler: http.NotFoundHandler()}
	e := newEnvWith(t, func(o *Options) { o.Player = p })
	film, show := e.addMovie(), e.seasonsShow(3)
	film0 := store.WatchedKey{Kind: "movie", TMDBID: film.TMDBID}
	ep := func(n int) store.WatchedKey {
		return store.WatchedKey{Kind: "tv", TMDBID: show.TMDBID, Season: 1, Episode: n}
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	row := func() string { return body(e.do(http.MethodGet, "/home/continua", nil, htmx)) }
	empty := func(when string) {
		t.Helper()
		if h := row(); !strings.Contains(h, `id="continua"`) || !strings.Contains(h, " hidden>") || strings.Contains(h, "Continua a guardare") {
			t.Errorf("%s: the row is not empty:\n%s", when, h)
		}
	}
	p.files = []view.WatchFile{{}, {Season: 1, First: 1, Last: 1}, {Season: 1, First: 2, Last: 2}}
	empty("nothing watched")

	t0 := e.now.Add(-time.Hour)
	must(e.st.SavePosition(ctx, film0, 48*time.Minute, 2*time.Hour, t0))
	must(e.st.MarkSeen(ctx, ep(1), time.Hour, t0.Add(time.Minute)))
	home := e.get("/").Body.String()
	at := strings.Index(home, `id="continua"`)
	if at < strings.Index(home, `id="hero"`) || at > strings.Index(home, `id="mie"`) || at < 0 {
		t.Error("the row is not the first one under the picture")
	}
	refs := regexp.MustCompile(`data-guarda="([^"]+)" data-titolo="[^"]+" data-subito`).FindAllStringSubmatch(home, -1)
	if len(refs) != 2 || refs[0][1] != fmt.Sprintf("%d-1-2", show.ID) || refs[1][1] != fmt.Sprintf("%d-0-0", film.ID) {
		t.Fatalf("the titles, the last watched first: %v", refs)
	}
	mustContain(t, e.get("/"), "S01E02 · prossima", "mancano 1 h 12 min", `width="40"`, "/rosa.jpg", `href="titolo/movie/192"`)
	if len(e.tmdb.calls) > 0 || e.tmdb.searchCalls > 0 {
		t.Errorf("TMDB was asked: %v", e.tmdb.calls)
	}

	// The button of the page of the show goes along.
	button := regexp.MustCompile(`hx-get="(richieste/\d+/guarda\?stato=[^"]+)" hx-trigger="player:left from:document, player:renew from:document"`).FindStringSubmatch(e.get(fmt.Sprintf("/titolo/tv/%d", show.TMDBID)).Body.String())
	if button == nil {
		t.Fatal("the button does not ask for itself again")
	}
	// Nothing new: no content, and the page is left alone.
	asks := regexp.MustCompile(`id="continua" hx-get="([^"]+)" hx-trigger="player:left from:document, player:renew from:document"`).FindStringSubmatch(home)
	if asks == nil {
		t.Fatal("the row does not ask for itself again")
	}
	for _, path := range []string{asks[1], button[1]} {
		if w := e.do(http.MethodGet, "/"+path, nil, htmx); w.Code != http.StatusNoContent || w.Body.Len() > 0 {
			t.Errorf("%s with nothing new: %d %q", path, w.Code, w.Body)
		}
	}
	must(e.st.MarkSeen(ctx, ep(2), time.Hour, t0.Add(2*time.Minute)))
	p.files = append(p.files, view.WatchFile{Season: 1, First: 3, Last: 3})
	if h := body(e.do(http.MethodGet, "/"+button[1], nil, htmx)); !strings.Contains(h, "Guarda S01E03</button>") || strings.Contains(h, "<main") {
		t.Errorf("the button alone: %s", h)
	}

	// The ▶ of the page of before opens what is to be watched now, and says so when
	// there is nothing.
	title := regexp.MustCompile(`data-guarda="[^"]+-1-2" data-titolo="([^"]+)"`).FindStringSubmatch(home)
	if title == nil {
		t.Fatal("the ▶ does not say its title")
	}
	now := func() (a struct{ Ref, Text string }) {
		t.Helper()
		w := e.get("/home/continua/adesso?" + html.UnescapeString(title[1]))
		if err := json.Unmarshal(w.Body.Bytes(), &a); err != nil || w.Code != http.StatusOK {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		return a
	}
	if w := e.do(http.MethodGet, "/"+asks[1], nil, htmx); !strings.Contains(w.Body.String(), "S01E03 · prossima") {
		t.Errorf("the row has changed: %d %s", w.Code, w.Body)
	}
	if a := now(); a.Ref != fmt.Sprintf("%d-1-3", show.ID) || a.Text != "" {
		t.Errorf("the old ▶ opens %+v", a)
	}
	three := p.files
	p.files = three[:3]
	if a := now(); a.Ref != "" || a.Text != nothingLeft {
		t.Errorf("nothing left: %+v", a)
	}
	p.files = three

	// The × of the show: of all its episodes, and of nothing else.
	form := regexp.MustCompile(`(?s)hx-post="([^"]+)" hx-target="#continua".*?name="tipo" value="([^"]+)"><input type="hidden" name="id" value="([^"]+)"`).FindStringSubmatch(row())
	if form == nil || form[2] != "tv" {
		t.Fatalf("the ×: %v", form)
	}
	if w := e.do(http.MethodPost, "/"+form[1], url.Values{"tipo": {form[2]}, "id": {form[3]}}, map[string]string{"HX-Request": "true", "Origin": "http://altrove.example"}); w.Code != http.StatusForbidden {
		t.Errorf("another site: %d", w.Code)
	}
	h := body(e.do(http.MethodPost, "/"+form[1], url.Values{"tipo": {form[2]}, "id": {form[3]}}, htmx))
	if strings.Contains(h, "Chernobyl") || !strings.Contains(h, "Il nome della rosa") {
		t.Errorf("after the ×: %s", h)
	}
	if w, _, err := e.st.Watched(ctx, ep(2)); err != nil || w.HiddenAt.IsZero() || w.SeenAt.IsZero() {
		t.Errorf("the row of the database: %+v %v", w, err)
	}
	if r, err := e.st.Request(ctx, show.ID); err != nil || r.ID != show.ID {
		t.Errorf("the request: %v", err)
	}
	// Watched again, it is back.
	must(e.st.SavePosition(ctx, ep(1), 10*time.Minute, time.Hour, t0.Add(3*time.Minute)))
	mustContain(t, e.do(http.MethodGet, "/home/continua", nil, htmx), "Chernobyl", "S01E01 · −50 min")

	// Eliminated, a title is not there, and what was watched stays.
	must(e.st.DeleteRequest(ctx, show.ID))
	if h := row(); strings.Contains(h, "Chernobyl") {
		t.Error("a title that was eliminated")
	}
	if w, ok, err := e.st.Watched(ctx, ep(1)); !ok || err != nil || w.Position != 10*time.Minute {
		t.Errorf("what was watched went with the request: %+v %v", w, err)
	}
	// No file, nothing.
	p.files = nil
	empty("no files")
	for _, bad := range []url.Values{{}, {"tipo": {"x"}, "id": {"1"}}, {"tipo": {"tv"}, "id": {"-1"}}} {
		if w := e.do(http.MethodPost, "/home/continua/togli", bad, htmx); w.Code != http.StatusBadRequest {
			t.Errorf("%v: %d", bad, w.Code)
		}
	}
}

// Opened while the player gets ready, the home and the page of a title ask for
// the row and for «Guarda» by themselves, as their markup says: until they are
// there, or a few times and no more.
func TestThePageAsksAgainWhileThePlayerGetsReady(t *testing.T) {
	ctx := context.Background()
	p := &watcher{Handler: http.NotFoundHandler(), files: []view.WatchFile{{}}, searching: true}
	e := newEnvWith(t, func(o *Options) { o.Player = p })
	film := e.addMovie()
	if err := e.st.SavePosition(ctx, store.WatchedKey{Kind: "movie", TMDBID: film.TMDBID}, 10*time.Minute, 100*time.Minute, time.Now()); err != nil {
		t.Fatal(err)
	}
	next := regexp.MustCompile(`<div id="(?:continua|guarda)" hx-get="([^"]+)" hx-trigger="load delay:\d+s" hx-swap="outerHTML" hidden></div>`)
	for page, want := range map[string]string{"/": "Continua a guardare", fmt.Sprintf("/titolo/movie/%d", film.TMDBID): "data-guarda="} {
		p.searching = true
		m := next.FindStringSubmatch(body(e.do(http.MethodGet, page, nil, nil)))
		if m == nil {
			t.Fatalf("%s: it does not ask again", page)
		}
		first, asked := m[1], 0
		for ; m != nil; asked++ {
			if asked > 20 {
				t.Fatalf("%s: it never stops", page)
			}
			m = next.FindStringSubmatch(body(e.do(http.MethodGet, "/"+m[1], nil, htmx)))
		}
		if asked != len(watchWaits) {
			t.Errorf("%s: asked %d times", page, asked)
		}
		p.searching = false
		if h := body(e.do(http.MethodGet, "/"+first, nil, htmx)); !strings.Contains(h, want) || next.MatchString(h) {
			t.Errorf("%s: ready, it answers\n%s", page, h)
		}
		if h := body(e.do(http.MethodGet, page, nil, nil)); next.MatchString(h) {
			t.Errorf("%s: it asks again with the player ready", page)
		}
	}
}
