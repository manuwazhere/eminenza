package web

import (
	"context"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/view"
)

// failedShow is the show of addShow (season 1 only) whose grabs of season 1
// failed to import, the first of the pack S01-S02:
// complete in the fake downloader.
func failedShow(t *testing.T, titles ...string) (*env, store.Request, []store.Grab) {
	t.Helper()
	client := &cancelClient{torrents: map[string]download.Torrent{}}
	e := newEnvWith(t, func(o *Options) {
		o.Failed = &requests.Service{Store: o.Store, TMDB: o.TMDB, Torrents: client, SavePath: "/downloads", Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	})
	r := e.addShow()
	ctx := context.Background()
	var gs []store.Grab
	for i, title := range titles {
		h := hash40(fmt.Sprint(i))
		g, err := e.st.AddGrab(ctx, store.Grab{RequestID: r.ID, Season: 1, Episode: i, ReleaseID: fmt.Sprint("r", i), InfoHash: h, Title: title, Method: "magnet"})
		if err != nil {
			t.Fatal(err)
		}
		g.State, g.Progress = store.GrabImportFailed, 1
		if err := e.st.UpdateGrab(ctx, g); err != nil {
			t.Fatal(err)
		}
		client.put(h, title, download.StateActive, 1)
		gs = append(gs, g)
	}
	if err := e.st.SetItem(ctx, r.ID, 1, 0, store.StateSent, ""); err != nil {
		t.Fatal(err)
	}
	return e, r, gs
}

var (
	reResolveStatus = regexp.MustCompile(`<a class="pstate pframe k-import_fail resolve" href="([^"]+)">([^<]*)</a>`)
	reSeasonRow     = regexp.MustCompile(`(?s)<tr class="seasonrow"[^>]*><th scope="row">1</th>(.*?)</tr>`)
)

// at is the address href leads to from the page at path, as the browser
// reads it (the <base> of the page).
func at(path, page, href string) string {
	u, _ := url.Parse("http://arr.lan" + path)
	if m := baseRe.FindStringSubmatch(page); m != nil {
		u, _ = u.Parse(m[1])
	}
	v, _ := u.Parse(html.UnescapeString(href))
	return v.RequestURI()
}

// On the page of the title a failed import (message 420, U2): the status is
// a button «Import non riuscito · Risolvi…» in the colour of the notices,
// and the row of the season says «import non riuscito» with «Risolvi…» where
// «Elimina» goes; both lead, as the browser follows them, to the page of the
// ways out of the grab.
func TestFailedImportResolvedFromTheTitlePage(t *testing.T) {
	e, r, gs := failedShow(t, "Chernobyl S01-S02 ITA")
	path := "/titolo/tv/87108"
	w := e.get(path)
	mustStatus(t, w, http.StatusOK)
	page := body(w)
	m := reResolveStatus.FindStringSubmatch(page)
	if m == nil || m[2] != "Import non riuscito · Risolvi…" {
		t.Fatalf("status = %v in %q", m, page)
	}
	row := reSeasonRow.FindStringSubmatch(page)
	if row == nil || !strings.Contains(row[1], "<td>import non riuscito</td>") || strings.Contains(row[1], "Elimina") || strings.Contains(row[1], "inviata") {
		t.Fatalf("row of season 1 = %v", row)
	}
	hrefs := reHref.FindAllStringSubmatch(row[1], -1)
	if len(hrefs) != 1 || !strings.Contains(row[1], ">Risolvi…<") {
		t.Fatalf("links of the row = %v", hrefs)
	}
	want := fmt.Sprintf("/richieste/%d/import/risolvi?grab=%d", r.ID, gs[0].ID)
	for _, href := range []string{m[1], hrefs[0][1]} {
		target := at(path, page, href)
		if target != want {
			t.Errorf("leads to %s, want %s", target, want)
		}
		w := e.get(target)
		mustStatus(t, w, http.StatusOK)
		mustContainStr(t, body(w), "<h1>Risolvi l'import</h1>", "Chernobyl S01-S02 ITA")
	}
	css := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(body(e.get("/static/app.css")), "")
	// The frame of the status as before (message 422): words and border
	// --bad, no fill; under a mouse a tint of its own colour, never amber.
	for _, prop := range []string{"background", "color", "border-color", "border", "min-height", "padding", "filter"} {
		if v := lastDecl(css, ".pframe.resolve", prop); v != "" {
			t.Errorf(".pframe.resolve: %s %q, want the one of the frame of the status", prop, v)
		}
	}
	if v := lastDecl(css, ".pframe.k-import_fail", "color"); v != "var(--bad)" {
		t.Errorf(".pframe.k-import_fail: color %q, want var(--bad)", v)
	}
	if v := lastDecl(css, ".pframe", "background"); v != "transparent" {
		t.Errorf(".pframe: background %q, want transparent", v)
	}
	if v := lastDecl(css, ".pframe.resolve:hover", "background"); !strings.Contains(v, "currentColor") || strings.Contains(v, "warn") || strings.Contains(v, "accent") {
		t.Errorf(".pframe.resolve:hover: background %q, want a tint of its own colour", v)
	}
}

// Two grabs of the request whose import failed: the status leads to the
// oldest, each row to its own.
func TestFailedImportStatusLeadsToTheOldest(t *testing.T) {
	e, r, gs := failedShow(t, "Chernobyl S01 ITA", "Chernobyl S01E01 ITA")
	panel := e.panelOf(r)
	m := reResolveStatus.FindStringSubmatch(panel)
	if m == nil || !strings.HasSuffix(html.UnescapeString(m[1]), fmt.Sprintf("/import/risolvi?grab=%d", gs[0].ID)) {
		t.Fatalf("status = %v", m)
	}
}

// Any other status stays a frame with no link.
func TestStatusWithNoFailedImportIsNoButton(t *testing.T) {
	e := newEnv(t)
	r := e.addShow()
	if panel := e.panelOf(r); strings.Contains(panel, "resolve") || strings.Contains(panel, "Risolvi") {
		t.Errorf("panel = %q", panel)
	}
}

// «Risolvi…» (message 420, U1): the way recommended is a button as the
// others, the amber is on its badge «consigliata» (words and frame, no
// fill); under a mouse only, every way turns amber. (The page as the view
// gives it: the reasons for a way recommended are in TestResolveWaysRecommended.)
func TestResolveAmberOnTheBadge(t *testing.T) {
	e := newEnv(t)
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/richieste/1/import/risolvi?grab=2", nil)
	e.srv.render(w, http.StatusOK, "resolve", "", resolvePage{base: base{Title: "Risolvi l'import", Root: root(r)}, ID: 1, Grab: 2, Ways: []view.ResolveWay{
		{Action: requests.FailedRetry, Label: "Importa solo la stagione 1"},
		{Action: requests.FailedSeries, Label: "Prendi la serie completa", Recommended: true, Why: "il torrent ha anche la 2"},
		{Action: requests.FailedDiscard, Label: "Scarta e cerca un'altra", Danger: true},
	}})
	page := body(w)
	if !strings.Contains(page, `<button class="btn" type="submit">Prendi la serie completa</button> <span class="badge rec">consigliata</span>`) {
		t.Fatalf("the way recommended in %q", page)
	}
	if strings.Contains(page, "primary") {
		t.Errorf("a way is the main button: %q", page)
	}
	css := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(body(e.get("/static/app.css")), "")
	for prop, want := range map[string]string{"color": "var(--accent-warm)", "border-color": "var(--accent-warm)", "background": "transparent"} {
		if v := lastDecl(css, ".ways .badge.rec", prop); v != want {
			t.Errorf(".ways .badge.rec: %s %q, want %q", prop, v, want)
		}
	}
	hover := regexp.MustCompile(`(?s)@media \(hover: hover\) \{\s*\.ways li:hover \{ border-color: var\(--accent-warm\); \}\s*\.ways li:hover \.btn:not\(\.danger\):not\(\[disabled\]\) \{ color: var\(--accent-warm\); border-color: var\(--accent-warm\); \}`)
	if !hover.MatchString(css) {
		t.Error("the ways do not turn amber under a mouse only")
	}
	if strings.Count(css, ".ways li:hover") != 2 {
		t.Error("a :hover of the ways outside (hover: hover)")
	}
}
