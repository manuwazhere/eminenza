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
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/library"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/view"
)

// The ways out of a failed import in the list of the releases (message 389,
// G1-4), with the real service over the fake downloader of the cancel.

var reFailedForm = regexp.MustCompile(`(?s)<form class="fallito"([^>]*)>(.*?)</form>`)

// failedFormsIn are the forms of the ways out in markup, as the browser
// sends them.
func failedFormsIn(markup, path, page string) []sentForm {
	at, _ := url.Parse("http://arr.lan" + path)
	if m := baseRe.FindStringSubmatch(page); m != nil {
		at, _ = at.Parse(m[1])
	}
	var out []sentForm
	for _, m := range reFailedForm.FindAllStringSubmatch(markup, -1) {
		f := sentForm{attrs: m[1], values: url.Values{}}
		if a := reAction.FindStringSubmatch(m[1]); a != nil {
			u, _ := at.Parse(html.UnescapeString(a[1]))
			f.action = u.Path
		}
		for _, in := range reInput.FindAllStringSubmatch(m[2], -1) {
			f.values.Add(in[1], html.UnescapeString(in[2]))
		}
		if b := reButton.FindStringSubmatch(m[2]); b != nil {
			f.label = html.UnescapeString(strings.TrimSpace(b[1]))
		}
		out = append(out, f)
	}
	return out
}

// resolveForm is the one form of a failed import on its row: «Risolvi…».
func resolveForm(t *testing.T, cell, path, page string, id, grab int64) sentForm {
	t.Helper()
	forms := failedFormsIn(cell, path, page)
	if len(forms) != 1 {
		t.Fatalf("forms of the row = %+v in %q: want only «Risolvi…»", forms, cell)
	}
	f := forms[0]
	if f.label != "Risolvi…" || f.action != fmt.Sprintf("/richieste/%d/import/risolvi", id) || f.values.Get("grab") != fmt.Sprint(grab) ||
		formAttr(f.attrs, "action") != formAttr(f.attrs, "hx-post") || formAttr(f.attrs, "hx-target") != "body" {
		t.Errorf("form %+v", f)
	}
	return f
}

// waysOut follows «Risolvi…» from the row of title in the list at listPath,
// as the browser does, and gives the forms of the page of the ways out.
func waysOut(t *testing.T, e *env, listPath, title string, id, grab int64) (forms []sentForm, page string) {
	t.Helper()
	list := body(e.get(listPath))
	f := resolveForm(t, releaseCell(t, list, title), listPath, list, id, grab)
	w := e.post(f.action, f.values)
	mustStatus(t, w, http.StatusOK)
	page = body(w)
	forms = failedFormsIn(page, f.action, page)
	for _, w := range forms {
		if w.action != fmt.Sprintf("/richieste/%d/import/piano", id) || w.values.Get("grab") != fmt.Sprint(grab) ||
			formAttr(w.attrs, "action") != formAttr(w.attrs, "hx-post") || formAttr(w.attrs, "hx-target") != "body" {
			t.Errorf("way out %+v", w)
		}
	}
	return forms, page
}

// wayOut is the form of the way out labelled label.
func wayOut(t *testing.T, forms []sentForm, label string) sentForm {
	t.Helper()
	i := slices.IndexFunc(forms, func(f sentForm) bool { return f.label == label })
	if i < 0 {
		t.Fatalf("no «%s» in %+v", label, forms)
	}
	return forms[i]
}

// newFailedEnv is a movie whose grab of the release "buona" of the saved
// search failed to import; its torrent is complete in the fake downloader.
func newFailedEnv(t *testing.T) (*env, *cancelClient, store.Request, store.Grab) {
	t.Helper()
	client := &cancelClient{torrents: map[string]download.Torrent{}}
	e := newEnvWith(t, func(o *Options) {
		o.Failed = &requests.Service{Store: o.Store, Torrents: client, SavePath: "/downloads", Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	})
	r := e.addMovie()
	e.savedSearch(r)
	ctx := context.Background()
	g, err := e.st.AddGrab(ctx, store.Grab{RequestID: r.ID, ReleaseID: "buona", InfoHash: hash40("b"), Title: oldTitle, Method: requests.MethodManual})
	if err != nil {
		t.Fatal(err)
	}
	g.State, g.Note, g.Progress = store.GrabImportFailed, "import non riuscito: nessun file video", 1
	if err := e.st.UpdateGrab(ctx, g); err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetItem(ctx, r.ID, 0, 0, store.StateSent, ""); err != nil {
		t.Fatal(err)
	}
	client.put(hash40("b"), "Rosa.B", download.StateActive, 1)
	return e, client, r, g
}

func TestFailedImportOffersItsWaysOut(t *testing.T) {
	e, _, r, g := newFailedEnv(t)
	listPath := fmt.Sprintf("/richieste/%d/release", r.ID)
	w := e.get(listPath)
	mustStatus(t, w, http.StatusOK)
	page := body(w)
	cell := releaseCell(t, page, oldTitle)
	resolveForm(t, cell, listPath, page, r.ID, g.ID)
	if len(formsIn(cell, listPath, page)) != 0 || !strings.Contains(cell, "già inviata: import non riuscito") {
		t.Errorf("cell = %q: want «Risolvi…» and the state, no «Usa questa»", cell)
	}
	// The button comes before the note (message 389, 3).
	if strings.Index(cell, `class="fallito"`) > strings.Index(cell, "già inviata") {
		t.Errorf("cell = %q: the button goes above the note", cell)
	}
	// Other rows have none.
	if f := failedFormsIn(releaseCell(t, page, "Il.Nome.Della.Rosa.2160p"), listPath, page); len(f) != 0 {
		t.Errorf("another row = %+v", f)
	}
	// The page of the ways out: a movie has no «Importa così com'è» and no
	// «Abbina con TMDB».
	forms, rp := waysOut(t, e, listPath, oldTitle, r.ID, g.ID)
	var labels []string
	for _, f := range forms {
		labels = append(labels, f.label)
	}
	if !slices.Equal(labels, []string{"Riprova l'import", "Scarta e cerca un'altra"}) {
		t.Fatalf("buttons = %q in %q", labels, rp)
	}
	mustContainStr(t, rp, "<h1>Risolvi l'import</h1>", "import non riuscito: nessun file video", "il monitor riprova con i file come sono adesso", "cerca un&#39;altra release")
	if strings.Contains(rp, "disabled") {
		t.Errorf("a movie's ways out are all open: %q", rp)
	}
}

func TestFailedImportDiscardFromTheList(t *testing.T) {
	e, client, r, g := newFailedEnv(t)
	listPath := fmt.Sprintf("/richieste/%d/release", r.ID)
	forms, _ := waysOut(t, e, listPath, oldTitle, r.ID, g.ID)
	f := wayOut(t, forms, "Scarta e cerca un'altra")
	w := e.post(f.action, f.values)
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Scartare e cercare un&#39;altra release?", "si toglie con i file (/downloads/Rosa.B)")
	if len(client.deleted()) != 0 {
		t.Fatal("the plan removed something")
	}
	if got := html.UnescapeString(confirmButton(t, body(w))); got != "Scarta e cerca un'altra" {
		t.Errorf("confirm button = %q", got)
	}
	action, form := formOf(t, body(w))
	w = e.post(action, form)
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "la voce torna da cercare")
	if got := client.deleted(); !slices.Equal(got, []string{hash40("b") + " true"}) {
		t.Errorf("deletes = %v", got)
	}
	if got := e.grab(r, g.ID); got.State != store.GrabReplaced {
		t.Errorf("grab = %+v", got)
	}
	items, _ := e.st.Items(context.Background(), r.ID)
	if len(items) != 1 || items[0].State != store.StateRequested {
		t.Errorf("items = %+v", items)
	}
	// The plan is good for one confirmation.
	mustStatus(t, e.post(action, form), http.StatusGone)
}

// A plan that changed before the confirmation does nothing and shows the new
// one.
func TestFailedImportChangedPlan(t *testing.T) {
	e, client, r, g := newFailedEnv(t)
	listPath := fmt.Sprintf("/richieste/%d/release", r.ID)
	forms, _ := waysOut(t, e, listPath, oldTitle, r.ID, g.ID)
	f := wayOut(t, forms, "Scarta e cerca un'altra")
	w := e.post(f.action, f.values)
	action, form := formOf(t, body(w))
	// Meanwhile the torrent goes from the client.
	client.mu.Lock()
	delete(client.torrents, hash40("b"))
	client.mu.Unlock()
	w = e.post(action, form)
	mustStatus(t, w, http.StatusConflict)
	mustContain(t, w, "Nel frattempo qualcosa è cambiato", "non è più fra i download")
	if got := e.grab(r, g.ID); got.State != store.GrabImportFailed {
		t.Errorf("grab = %+v: the changed plan did something", got)
	}
}

// A failed import of a show whose release is not in the saved search any
// more has a row of its own, with the ways out (four for a show since G2-5, and «Prendi la serie completa» for a title of several seasons since G2-6b).
func TestFailedImportOfAShowWithoutItsRelease(t *testing.T) {
	client := &cancelClient{torrents: map[string]download.Torrent{}}
	e := newEnvWith(t, func(o *Options) {
		o.Failed = &requests.Service{Store: o.Store, Torrents: client, SavePath: "/downloads", Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	})
	r := e.addShow()
	ctx := context.Background()
	g, err := e.st.AddGrab(ctx, store.Grab{RequestID: r.ID, Season: 1, ReleaseID: "sparita", InfoHash: hash40("d"), Title: "DuckTales S01-04e001-100 ITA", Method: "magnet"})
	if err != nil {
		t.Fatal(err)
	}
	g.State = store.GrabImportFailed
	if err := e.st.UpdateGrab(ctx, g); err != nil {
		t.Fatal(err)
	}
	if err := e.st.ReplaceFound(ctx, r.ID, 1, 0, []store.FoundRelease{{ReleaseID: "altra", Status: store.FoundAccepted, Title: "Chernobyl.S01.ITA.1080p-GRP", Score: 100, FoundAt: e.now}}); err != nil {
		t.Fatal(err)
	}
	listPath := fmt.Sprintf("/richieste/%d/release?stagione=1&episodio=0", r.ID)
	forms, page := waysOut(t, e, listPath, g.Title, r.ID, g.ID)
	var labels []string
	for _, f := range forms {
		labels = append(labels, f.label)
	}
	if !slices.Equal(labels, []string{"Riprova l'import", "Prendi la serie completa", "Riconosci le puntate con TMDB", "Importa così com'è", "Scarta e cerca un'altra"}) {
		t.Errorf("buttons = %q", labels)
	}
	// No library folders: «Riconosci le puntate con TMDB» is greyed, with the reason.
	if !disabledButton(page, "Riconosci le puntate con TMDB") {
		t.Errorf("«Abbina con TMDB» not disabled in %q", page)
	}
	mustContainStr(t, page, "Non disponibile: MOVIES_DIR e TV_DIR non sono impostate.")
}

// disabledButton reports whether the button labelled label is disabled.
func disabledButton(page, label string) bool {
	return regexp.MustCompile(`<button[^>]*disabled>` + regexp.QuoteMeta(html.EscapeString(label)) + `</button>`).MatchString(page)
}

// «Abbina con TMDB» is open only for a torrent whose videos are numbered as
// a pack in absolute numbering; otherwise it is greyed with the reason. Open,
// it sends what the button sends and shows its plan.
func TestFailedMatchButton(t *testing.T) {
	client := &cancelClient{torrents: map[string]download.Torrent{}, files: map[string][]download.File{}}
	e := newEnvWith(t, func(o *Options) {
		o.Failed = &requests.Service{Store: o.Store, Torrents: client, SavePath: "/downloads", Library: &library.Importer{TVDir: t.TempDir()},
			Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	})
	r := e.addShow()
	ctx := context.Background()
	g, err := e.st.AddGrab(ctx, store.Grab{RequestID: r.ID, Season: 1, ReleaseID: "sparita", InfoHash: hash40("d"), Title: "DuckTales S01-04e001-100 ITA", Method: "magnet"})
	if err != nil {
		t.Fatal(err)
	}
	g.State, g.Note = store.GrabImportFailed, "import non riuscito: numerazione assoluta: abbinamento da confermare con «Abbina con TMDB»"
	if err := e.st.UpdateGrab(ctx, g); err != nil {
		t.Fatal(err)
	}
	if err := e.st.ReplaceFound(ctx, r.ID, 1, 0, []store.FoundRelease{{ReleaseID: "altra", Status: store.FoundAccepted, Title: "Chernobyl.S01.ITA.1080p-GRP", Score: 100, FoundAt: e.now}}); err != nil {
		t.Fatal(err)
	}
	listPath := fmt.Sprintf("/richieste/%d/release?stagione=1&episodio=0", r.ID)

	// The torrent is not in the client.
	_, page := waysOut(t, e, listPath, g.Title, r.ID, g.ID)
	if !disabledButton(page, "Riconosci le puntate con TMDB") {
		t.Errorf("«Abbina con TMDB» not disabled in %q", page)
	}
	mustContainStr(t, page, "Non disponibile: il torrent non è più fra i download.")

	// Files that are episodes by season, not a pack in absolute numbering.
	client.put(hash40("d"), "DuckTales", download.StateActive, 1)
	client.mu.Lock()
	client.files[hash40("d")] = []download.File{
		{Name: "DuckTales/DuckTales S01E01.mkv", Size: 1 << 20, Wanted: true},
		{Name: "DuckTales/DuckTales S01E02.mkv", Size: 1 << 20, Wanted: true},
	}
	client.mu.Unlock()
	_, page = waysOut(t, e, listPath, g.Title, r.ID, g.ID)
	if !disabledButton(page, "Riconosci le puntate con TMDB") {
		t.Errorf("«Abbina con TMDB» not disabled in %q", page)
	}
	mustContainStr(t, page, "Non disponibile: i file del torrent non sono numerati di seguito")

	// Numbered files: the button is open and leads to the plan.
	client.mu.Lock()
	client.files[hash40("d")] = []download.File{
		{Name: "DuckTales/DuckTales 001 - Il tesoro.mkv", Size: 1 << 20, Wanted: true},
		{Name: "DuckTales/DuckTales 002 - La corsa.mkv", Size: 1 << 20, Wanted: true},
	}
	client.mu.Unlock()
	forms, page := waysOut(t, e, listPath, g.Title, r.ID, g.ID)
	if disabledButton(page, "Riconosci le puntate con TMDB") || strings.Contains(page, "Non disponibile") {
		t.Errorf("«Abbina con TMDB» disabled in %q", page)
	}
	f := wayOut(t, forms, "Importa la stagione 1")
	w := e.post(f.action, f.values)
	mustStatus(t, w, http.StatusOK)
	// No TMDB in this server: the plan says so and has nothing to confirm.
	mustContain(t, w, "Riconoscere le puntate con TMDB", "Non si può abbinare: TMDB non è configurato per leggere i gruppi di puntate")
	if strings.Contains(body(w), "Conferma l'abbinamento") {
		t.Error("a plan with nothing to confirm has the confirmation")
	}
}

// The page of a plan of a failed import shows the folded groups of a
// section: «L'abbinamento:» of «Abbina con TMDB» has the files by season
// under it (message 403: the title stood alone).
func TestFailedPlanShowsTheGroups(t *testing.T) {
	e := newEnv(t)
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/richieste/1/import/piano", nil)
	pg := failedPage{base: base{Title: "Abbinare con TMDB", Root: root(r)}, ID: 1, Stage: "piano", Return: "richieste/1/import/risolvi?grab=2",
		Plan: view.PlanText{Heading: "Abbina", Sections: []view.Section{{Title: "L'abbinamento:", Groups: []view.PlanGroup{
			{Summary: "Stagione 1: 2 file", Lines: []string{"DuckTales 001 - Il tesoro.mkv → S01E01", "DuckTales 002 - La corsa.mkv → S01E02"}},
			{Summary: "Stagione 2: 1 file", Lines: []string{"DuckTales 003 - Il ritorno.mkv → S02E01"}},
		}}}}}
	e.srv.render(w, http.StatusOK, "failed", "", pg)
	page := body(w)
	for _, want := range []string{"<h2>L&#39;abbinamento:</h2>", "<summary>Stagione 1: 2 file</summary>", "S01E02", "<summary>Stagione 2: 1 file</summary>", "S02E01"} {
		if !strings.Contains(page, want) {
			t.Errorf("the plan lacks %q:\n%s", want, page)
		}
	}
}

// «Indietro» of a plan opened from «Risolvi…» leads back to «Risolvi…»
// (message 403), through an address the page writes and the server checks;
// the plan is not touched. The page of «Risolvi…» answers at that address.
func TestFailedPlanBackToResolve(t *testing.T) {
	e, _, r, g := newFailedEnv(t)
	listPath := fmt.Sprintf("/richieste/%d/release", r.ID)
	forms, _ := waysOut(t, e, listPath, oldTitle, r.ID, g.ID)
	f := wayOut(t, forms, "Riprova l'import")
	w := e.post(f.action, f.values)
	mustStatus(t, w, http.StatusOK)
	plan := body(w)
	back := regexp.MustCompile(`<a [^>]*href="([^"]*)"[^>]*>\s*Indietro\s*</a>`).FindStringSubmatch(plan)
	if back == nil {
		t.Fatalf("no «Indietro» in the plan:\n%s", plan)
	}
	want := fmt.Sprintf("/richieste/%d/import/risolvi?grab=%d", r.ID, g.ID)
	u, _ := url.Parse("http://arr.lan" + f.action)
	if m := baseRe.FindStringSubmatch(plan); m != nil {
		u, _ = u.Parse(m[1])
	}
	u, _ = u.Parse(html.UnescapeString(back[1]))
	if u.RequestURI() != want {
		t.Fatalf("«Indietro» leads to %q, want %q", u.RequestURI(), want)
	}
	page := body(e.get(u.RequestURI()))
	mustContainStr(t, page, "<h1>Risolvi l'import</h1>", "Riprova l&#39;import")
	// The confirmation carries the address, for a plan shown again.
	_, form := formOf(t, plan)
	if form.Get("ritorno") != strings.TrimPrefix(want, "/") {
		t.Errorf("the confirmation carries ritorno=%q", form.Get("ritorno"))
	}
	if e.grab(r, g.ID).State != store.GrabImportFailed {
		t.Error("going back changed the grab")
	}

	// An address from elsewhere is not followed: «Indietro» goes to the list.
	vals := url.Values{}
	for k, v := range f.values {
		vals[k] = v
	}
	for _, bad := range []string{"https://evil.example/", "//evil.example/x", "/richieste/1/release", "richieste/../../x", "javascript:alert(1)", "home", "titolo\\x"} {
		vals.Set("ritorno", bad)
		page := body(e.post(f.action, vals))
		if m := regexp.MustCompile(`<a [^>]*href="([^"]*)"[^>]*>\s*Indietro\s*</a>`).FindStringSubmatch(page); m == nil ||
			!strings.HasPrefix(html.UnescapeString(m[1]), fmt.Sprintf("richieste/%d/release?", r.ID)) {
			t.Errorf("ritorno=%q: «Indietro» = %v", bad, m)
		}
	}
}

func TestSafeReturn(t *testing.T) {
	for p, want := range map[string]bool{
		"richieste/1/import/risolvi?grab=2": true, "richieste?filtro=tutte": true, "titolo/tv/720": true,
		"download/elimina?h=abc": true, "orfani": true, "download": true,
		"": false, "/richieste/1": false, "//evil/x": false, "https://evil/": false, "richieste/../x": false,
		"richieste/%2e%2e/x": false, "javascript:alert(1)": false, "home": false, "richiestex/1": false,
		"titolo\\x": false, "richieste/1#x": false, "richieste//x": false, "titolo/a:b": false,
	} {
		if got := safeReturn(p); got != want {
			t.Errorf("safeReturn(%q) = %v, want %v", p, got, want)
		}
	}
}
