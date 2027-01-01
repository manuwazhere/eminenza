package web

import (
	"encoding/json"
	"html"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/firstrun"
	"github.com/manuwazhere/eminenza/internal/store"
)

const firstKey = "chiave-di-prova-789"

type firstEnv struct {
	*testing.T
	h     http.Handler
	first *firstrun.Service
	st    *store.Store
	dir   string
	again chan struct{}
}

type fakeAgain struct {
	c   chan struct{}
	err error
}

func (f *fakeAgain) Ready() error { return f.err }
func (f *fakeAgain) Restart()     { close(f.c) }

// firstSite is the page of the first start with the true service, a database
// and folders of its own, and a TMDB that takes firstKey only.
func firstSite(t *testing.T) (*firstEnv, *fakeAgain) {
	t.Helper()
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+firstKey {
			w.WriteHeader(http.StatusUnauthorized)
		}
		w.Write([]byte("{}"))
	}))
	t.Cleanup(fake.Close)
	e := &firstEnv{T: t, dir: t.TempDir(), again: make(chan struct{})}
	getenv := func(k string) string { return map[string]string{"DATA_DIR": filepath.Join(e.dir, "data")}[k] }
	env, err := config.LoadEnv(getenv, true)
	if err != nil {
		t.Fatal(err)
	}
	if e.st, err = store.Open(filepath.Join(e.dir, "data", store.DBFile)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.st.Close() })
	e.first = &firstrun.Service{Env: env, Getenv: getenv, Store: e.st, New: true, Drafts: true, TMDBURL: fake.URL}
	again := &fakeAgain{c: e.again}
	s, err := NewFirstRun(Options{Config: env, FirstRun: e.first, Restart: again, Hostname: "casa"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	e.h = s.FirstRunHandler()
	return e, again
}

func (e *firstEnv) do(method, path string, form url.Values, head ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://192.168.50.50:8787"+path, strings.NewReader(form.Encode()))
	if form != nil {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Origin", "http://192.168.50.50:8787")
	}
	for i := 0; i+1 < len(head); i += 2 {
		if head[i] == "Host" {
			r.Host = head[i+1]
			continue
		}
		r.Header.Set(head[i], head[i+1])
	}
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	return w
}

var (
	reFirstInput  = regexp.MustCompile(`<input [^>]*name="([^"]+)" value="([^"]*)"`)
	reFirstChosen = regexp.MustCompile(`<select [^>]*name="([^"]+)">.*?<option value="([^"]*)" selected>`)
	reFirstPress  = regexp.MustCompile(`<button [^>]*name="azione" value="([^"]+)"[^>]*>`)
)

// form is the form of a page, as a browser without scripts sends it.
func (e *firstEnv) form(page string) (url.Values, map[string]bool) {
	f, buttons := url.Values{}, map[string]bool{}
	for _, re := range []*regexp.Regexp{reFirstInput, reFirstChosen} {
		for _, m := range re.FindAllStringSubmatch(page, -1) {
			f.Set(m[1], html.UnescapeString(m[2]))
		}
	}
	for _, m := range reFirstPress.FindAllStringSubmatch(page, -1) {
		buttons[m[1]] = !strings.HasSuffix(m[0], " hidden>")
	}
	return f, buttons
}

// press sends the form of the page with one of its buttons, and follows where it goes.
func (e *firstEnv) press(page, button string, typed map[string]string) (int, string) {
	e.Helper()
	f, buttons := e.form(page)
	if !buttons[button] {
		e.Fatalf("no button %q among %v", button, buttons)
	}
	for k, v := range typed {
		if !f.Has(k) {
			e.Fatalf("no field %q", k)
		}
		f.Set(k, v)
	}
	f.Set("azione", button)
	w := e.do("POST", "/benvenuto", f)
	if w.Code == http.StatusSeeOther {
		to, err := url.Parse(w.Header().Get("Location"))
		if err != nil {
			e.Fatal(err)
		}
		w = e.do("GET", (&url.URL{Path: "/benvenuto"}).ResolveReference(to).RequestURI(), nil)
	}
	return w.Code, w.Body.String()
}

// Until it is over every address leads to the page, but for the files of the
// pages; nothing changes anything, and no page has the menu.
func TestEveryAddressLeadsToTheFirstStart(t *testing.T) {
	e, _ := firstSite(t)
	for path, want := range map[string]string{"/": "./benvenuto", "/richieste/3": "../benvenuto", "/impostazioni": "./benvenuto", "/titolo/tv/1/speciali": "../../../benvenuto", "/player/x": "../benvenuto"} {
		if w := e.do("GET", path, nil); w.Code != http.StatusSeeOther || w.Header().Get("Location") != want {
			t.Errorf("%s: %d to %q, want %q", path, w.Code, w.Header().Get("Location"), want)
		}
	}
	if w := e.do("GET", "/home/mie", nil, "HX-Request", "true"); w.Header().Get("HX-Refresh") != "true" || w.Body.Len() != 0 {
		t.Errorf("a piece of a page left open: %v %s", w.Header(), w.Body)
	}
	if w := e.do("POST", "/impostazioni", url.Values{"x": {"1"}}); w.Code != http.StatusServiceUnavailable {
		t.Errorf("another action: %d", w.Code)
	}
	for _, p := range []string{"/static/app.css", "/icona.svg", "/impostazioni/riavvia/avvio"} {
		if w := e.do("GET", p, nil); w.Code != http.StatusOK {
			t.Errorf("%s: %d", p, w.Code)
		}
	}
	if w := e.do("POST", "/benvenuto", url.Values{"azione": {"altro"}}); w.Code != http.StatusBadRequest || strings.Contains(w.Body.String(), `class="menu"`) {
		t.Errorf("an action it does not know: %d, or with the menu", w.Code)
	}
	page := e.do("GET", "/benvenuto", nil).Body.String()
	for _, want := range []string{"Benvenuto in Eminenza", "I dati di Eminenza stanno in " + filepath.Join(e.dir, "data"), `value="true" selected`} {
		if !strings.Contains(page, want) {
			t.Errorf("no %q in the page", want)
		}
	}
	if strings.Contains(page, `class="menu"`) || strings.Contains(page, `id="gear-btn"`) || strings.Contains(page, `action="cerca"`) {
		t.Error("the page has the menu")
	}
}

// The actions are refused from another site and at another name, as every other.
func TestTheFirstStartIsOfThisSiteOnly(t *testing.T) {
	e, _ := firstSite(t)
	made := filepath.Join(e.dir, "fatta")
	for _, p := range []string{"/benvenuto", "/benvenuto/chiave", "/benvenuto/cartelle", "/benvenuto/crea"} {
		f := url.Values{"percorso": {made}, "azione": {"inizia"}}
		if w := e.do("POST", p, f, "Origin", "http://male.example"); w.Code != http.StatusForbidden {
			t.Errorf("%s from another site: %d", p, w.Code)
		}
		if w := e.do("POST", p, f, "Host", "male.example"); w.Code != http.StatusMisdirectedRequest {
			t.Errorf("%s at another name: %d", p, w.Code)
		}
	}
	for _, p := range []string{"/benvenuto", "/benvenuto/sfoglia?percorso=/", "/benvenuto/cartella?campo=TV_DIR"} {
		if w := e.do("GET", p, nil, "Host", "male.example"); w.Code != http.StatusMisdirectedRequest {
			t.Errorf("%s at another name: %d", p, w.Code)
		}
	}
	if _, err := os.Stat(made); err == nil {
		t.Error("a folder was made")
	}
}

// The whole of it without a script: the buttons and the fields are those of the
// pages, the key is never in one of them, nor in an address.
func TestTheFirstStartWithoutScripts(t *testing.T) {
	e, _ := firstSite(t)
	for _, d := range []string{"film", "serie"} {
		os.Mkdir(filepath.Join(e.dir, d), 0o755)
	}
	seen := ""
	step := func(page, button string, typed map[string]string, code int, want string) string {
		t.Helper()
		c, next := e.press(page, button, typed)
		if c != code || !strings.Contains(html.UnescapeString(next), want) {
			t.Fatalf("%s: %d, want %d with %q\n%s", button, c, code, want, next)
		}
		seen += next
		return next
	}
	page := e.do("GET", "/benvenuto", nil).Body.String()
	page = step(page, "inizia", nil, http.StatusUnprocessableEntity, "Serve la chiave")
	page = step(page, "prova", map[string]string{"TMDB_READ_TOKEN": "sbagliata", "MOVIES_DIR": filepath.Join(e.dir, "film")}, http.StatusOK, "TMDB non accetta questa chiave")
	page = step(page, "prova", map[string]string{"TMDB_READ_TOKEN": firstKey}, http.StatusOK, "✓ La chiave funziona")
	if f, _ := e.form(page); f.Get("TMDB_READ_TOKEN") != "" || f.Get("MOVIES_DIR") != filepath.Join(e.dir, "film") || !strings.Contains(page, "Già scritta") {
		t.Fatalf("after the try: %v", f)
	}
	// «Sfoglia…»: from the folder above, through a link, and back with it.
	list := step(page, "sfoglia:TV_DIR", map[string]string{"TV_DIR": e.dir}, http.StatusOK, "Scegli questa")
	m := regexp.MustCompile(`<a href="(benvenuto/cartella\?[^"]+)">serie</a>`).FindStringSubmatch(list)
	if m == nil {
		t.Fatalf("no link to the folder: %s", list)
	}
	list = e.do("GET", "/"+html.UnescapeString(m[1]), nil).Body.String()
	page = step(list, "scegli:TV_DIR", nil, http.StatusOK, `value="`+filepath.Join(e.dir, "serie")+`"`)
	page = step(page, "controlla", map[string]string{"DOWNLOAD_DIR": filepath.Join(e.dir, "scarica")}, http.StatusOK, "Questa cartella non c'è")
	page = step(page, "crea:DOWNLOAD_DIR", nil, http.StatusOK, "✓ Stesso disco, si può scrivere")
	page = step(page, "inizia", map[string]string{"TORRENT_UPNP": "false"}, http.StatusOK, `data-back="?avviata="`)
	if !strings.Contains(page, "si torna da soli alla pagina iniziale") {
		t.Error("the page that waits")
	}
	if strings.Contains(seen, firstKey) {
		t.Error("the key is in a page")
	}
	v, _ := e.st.Settings(t.Context())
	if v["TMDB_READ_TOKEN"] != firstKey || v["MOVIES_DIR"] != filepath.Join(e.dir, "film") || v["DOWNLOADER"] != "embedded" || v["INDEXERS"] != "embedded" || v[config.NewInstallMark] != "" {
		t.Errorf("saved %v", v)
	}
	select {
	case <-e.again:
	case <-time.After(10 * time.Second):
		t.Fatal("it does not restart")
	}
	// Pressed again meanwhile: the same page, no second restart.
	if w := e.do("GET", "/benvenuto", nil); w.Code != http.StatusSeeOther || !strings.HasPrefix(w.Header().Get("Location"), "./benvenuto/attesa?da=") {
		t.Errorf("while it restarts: %d %q", w.Code, w.Header().Get("Location"))
	}
}

// Without its program it does not restart, and says that it is saved.
func TestTheFirstStartThatCannotRestart(t *testing.T) {
	e, again := firstSite(t)
	again.err = fs.ErrNotExist
	for _, d := range []string{"film", "serie", "scarica"} {
		os.Mkdir(filepath.Join(e.dir, d), 0o755)
	}
	code, page := e.press(e.do("GET", "/benvenuto", nil).Body.String(), "inizia", map[string]string{"TMDB_READ_TOKEN": firstKey,
		"DOWNLOAD_DIR": filepath.Join(e.dir, "scarica"), "MOVIES_DIR": filepath.Join(e.dir, "film"), "TV_DIR": filepath.Join(e.dir, "serie")})
	if code != http.StatusInternalServerError || !strings.Contains(page, "riavvia Eminenza a mano") {
		t.Errorf("%d\n%s", code, page)
	}
}

// The answers for the script, the same in the Settings page.
func TestTheTriesInJSON(t *testing.T) {
	e, _ := firstSite(t)
	conf, _, _ := settingsEnv(t, wholeConfig(t), nil, nil)

	e.first.Drafts = false
	conf.srv.opt.FirstRun = e.first
	h := conf.srv.Handler()
	for prefix, h := range map[string]http.Handler{"/benvenuto": e.h, "/impostazioni": h} {
		e.h = h
		ask := func(method, path string, form url.Values) map[string]any {
			t.Helper()
			w := e.do(method, prefix+path, form)
			var out map[string]any
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("%s%s: %d %v %s", prefix, path, w.Code, err, w.Body)
			}
			return out
		}
		if a := ask("POST", "/chiave", url.Values{"TMDB_READ_TOKEN": {firstKey}}); a["ok"] != true || a["testo"] != "La chiave funziona" {
			t.Errorf("%v", a)
		}
		if a := ask("POST", "/chiave", url.Values{"TMDB_READ_TOKEN": {"no"}}); a["ok"] != false || a["rifiutata"] != true {
			t.Errorf("%v", a)
		}
		d := filepath.Join(e.dir, "nuova"+strings.ReplaceAll(prefix, "/", "-"))
		sent := url.Values{"MOVIES_DIR": {d}}
		if a := ask("POST", "/cartelle", sent); a["ok"] != false || a["campi"].(map[string]any)["MOVIES_DIR"] == nil || len(a["mancano"].([]any)) != 1 {
			t.Errorf("%v", a)
		}
		if a := ask("POST", "/crea", url.Values{"percorso": {d}}); a["ok"] != true {
			t.Errorf("%v", a)
		}
		if a := ask("POST", "/cartelle", sent); a["ok"] != true || !strings.HasPrefix(a["testo"].(string), "Si può scrivere, ") {
			t.Errorf("%v", a)
		}
		if a := ask("GET", "/sfoglia?percorso="+url.QueryEscape(e.dir), nil); a["percorso"] != e.dir || len(a["cartelle"].([]any)) == 0 || a["su"] != filepath.Dir(e.dir) {
			t.Errorf("%v", a)
		}
	}
}

// From the Settings page the key and the folders are saved with the rest of the
// form, for the next start: all of it or nothing, the fields come back as they
// were written but for the key, which is in no page; and the page of the first
// start is no more there.
func TestTheFoldersFromTheSettings(t *testing.T) {
	e, _ := firstSite(t)
	env := wholeConfig(t)
	environ := map[string]string{"DOWNLOAD_DIR": env.DownloadDir, "TMDB_READ_TOKEN": "chiave-dell-ambiente"}
	env.TMDBReadToken = environ["TMDB_READ_TOKEN"]
	conf, _, st := settingsEnv(t, env, nil, environ)
	conf.srv.opt.FirstRun = &firstrun.Service{Env: env, Getenv: func(k string) string { return environ[k] }, Store: st, TMDBURL: e.first.TMDBURL}
	e.h = conf.srv.Handler()
	page := e.do("GET", "/impostazioni", nil).Body.String()
	for _, want := range []string{`value="` + env.DownloadDir + `"`, `placeholder="Impostata"`, "Origine: <strong>ambiente</strong>", `src="static/setup.js"`, `data-setup="impostazioni/"`} {
		if !strings.Contains(page, want) {
			t.Errorf("no %q in the page", want)
		}
	}
	if env := page[strings.Index(page, `id="h-env"`):]; strings.Contains(env, "DOWNLOAD_DIR") {
		t.Error("the folder is still said to be of the environment alone")
	}
	form := settingsForm(t, page)
	for _, k := range []string{"DOWNLOAD_DIR", "MOVIES_DIR", "TV_DIR"} {
		if !form.Has(k) || form.Get(k) != form.Get("era."+k) {
			t.Errorf("%s: %q, loaded with %q", k, form.Get(k), form.Get("era."+k))
		}
	}
	film, serie := filepath.Join(e.dir, "film"), filepath.Join(e.dir, "serie")
	form.Set("MOVIES_DIR", film)
	form.Set("TORRENT_MAX_CONNS", "200")
	form.Set("TMDB_READ_TOKEN", firstKey)
	w := e.do("POST", "/impostazioni", form) // the folder is not there
	page = w.Body.String()
	if again := settingsForm(t, page); w.Code != http.StatusUnprocessableEntity || !strings.Contains(html.UnescapeString(page), "Questa cartella non c'è") || !strings.Contains(page, "va riscritta") || again.Get("MOVIES_DIR") != film || again.Get("era.MOVIES_DIR") != "" || again.Get("TORRENT_MAX_CONNS") != "200" {
		t.Fatalf("%d %v\n%s", w.Code, again, page)
	}
	if v := settingsSaved(t, st); len(v) != 0 || strings.Contains(page, firstKey) {
		t.Errorf("saved %v, or the key in the page", v)
	}
	os.Mkdir(film, 0o755)
	os.Mkdir(serie, 0o755)
	form.Set("TORRENT_MAX_CONNS", "tanti") // now the folder is good and the rest is not
	if w = e.do("POST", "/impostazioni", form); w.Code != http.StatusUnprocessableEntity || len(settingsSaved(t, st)) != 0 {
		t.Errorf("%d, saved %v", w.Code, settingsSaved(t, st))
	}
	form.Set("TORRENT_MAX_CONNS", "200")
	if err := st.SetSetting(t.Context(), "TV_DIR", serie); err != nil { // elsewhere, meanwhile
		t.Fatal(err)
	}
	w = e.do("POST", "/impostazioni", form)
	to, _ := url.QueryUnescape(w.Header().Get("Location"))
	if w.Code != http.StatusSeeOther || to != "./impostazioni?salvato=TMDB_READ_TOKEN,MOVIES_DIR,TORRENT_MAX_CONNS" {
		t.Fatalf("%d %q\n%s", w.Code, to, w.Body)
	}
	if v := settingsSaved(t, st); len(v) != 4 || v["MOVIES_DIR"] != film || v["TV_DIR"] != serie || v["TMDB_READ_TOKEN"] != firstKey {
		t.Errorf("saved %v", v)
	}
	page = html.UnescapeString(e.do("GET", "/impostazioni"+to[strings.Index(to, "?"):], nil).Body.String())
	if !strings.Contains(page, "chiave di TMDB, cartella dei film") || !strings.Contains(page, "(nell'ambiente: ce n'è una)") || strings.Contains(page, firstKey) || strings.Contains(page, environ["TMDB_READ_TOKEN"]) {
		t.Error("the page after the save")
	}
	// What the start found of a folder is said until another is saved.
	conf.srv.opt.Kept = []firstrun.Kept{{Key: "MOVIES_DIR", Saved: film, Text: "Ci sono file fuori"}, {Key: "TV_DIR", Saved: film, Text: "Detto di prima"}}
	if page = body(conf.get("/impostazioni")); !strings.Contains(page, `<p class="warnchk">Ci sono file fuori</p>`) || strings.Contains(page, "Detto di prima") {
		t.Error("what the start found of the folders")
	}
	for p, want := range map[string]string{"/benvenuto": "./", "/benvenuto/attesa?da=x": "../", "/benvenuto/sfoglia?percorso=/": "../"} {
		if w := e.do("GET", p, nil); w.Code != http.StatusSeeOther || w.Header().Get("Location") != want {
			t.Errorf("%s: %d %q", p, w.Code, w.Header().Get("Location"))
		}
	}
	old := url.Values{"azione": {"inizia"}, "MOVIES_DIR": {serie}, "TV_DIR": {film}} // «Inizia» of a page left open
	was := settingsSaved(t, st)
	if w := e.do("POST", "/benvenuto", old); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "./" || !maps.Equal(settingsSaved(t, st), was) {
		t.Errorf("an old page: %d %q, saved %v", w.Code, w.Header().Get("Location"), settingsSaved(t, st))
	}
	for _, p := range []string{"/benvenuto/chiave", "/benvenuto/cartelle", "/benvenuto/crea"} {
		if w := e.do("POST", p, url.Values{"percorso": {filepath.Join(e.dir, "x")}}); w.Code < 400 {
			t.Errorf("%s after the first start: %d", p, w.Code)
		}
	}
	for _, p := range []string{"", "/chiave", "/cartelle", "/crea"} {
		if w := e.do("POST", "/impostazioni"+p, form, "Origin", "http://male.example"); w.Code != http.StatusForbidden {
			t.Errorf("%s from another site: %d", p, w.Code)
		}
		if w := e.do("POST", "/impostazioni"+p, form, "Host", "male.example"); w.Code != http.StatusMisdirectedRequest {
			t.Errorf("%s at another name: %d", p, w.Code)
		}
	}
}

// setup.js finds what it looks for in both pages, and «Riavvia…» says a folder
// written and not saved.
func TestTheScriptOfTheFoldersFindsThem(t *testing.T) {
	e, _ := firstSite(t)
	conf, _, _ := settingsEnv(t, wholeConfig(t), nil, nil)
	conf.srv.opt.FirstRun = e.first
	src, err := os.ReadFile("static/setup.js")
	if err != nil {
		t.Fatal(err)
	}
	pages := map[string]string{"first": e.do("GET", "/benvenuto", nil).Body.String(), "settings": body(conf.get("/impostazioni"))}
	for _, a := range []string{"data-setup", "data-key", "data-try", "data-dir", "data-dirs", "data-browse", "data-make"} {
		if !strings.Contains(string(src), "["+a) {
			t.Errorf("setup.js does not look for %s", a)
		}
		for name, page := range pages {
			if !strings.Contains(page, " "+a) {
				t.Errorf("%s: no %s", name, a)
			}
		}
	}
	for name, page := range pages {
		for _, k := range []string{"DOWNLOAD_DIR", "MOVIES_DIR", "TV_DIR"} {
			for _, want := range []string{`label for="f-` + k + `"`, `id="e-` + k + `"`, `data-browse="f-` + k + `"`, `data-make="f-` + k + `"`} {
				if !strings.Contains(page, want) {
					t.Errorf("%s: no %s", name, want)
				}
			}
		}
	}
	mustContain(t, conf.get("/impostazioni"), `name="era.TMDB_READ_TOKEN" value=""`)
}
