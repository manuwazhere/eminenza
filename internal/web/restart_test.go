package web

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/upnp"
	"github.com/manuwazhere/eminenza/internal/view"
)

type fakeRestart struct {
	n   atomic.Int32
	err error
}

func (f *fakeRestart) Ready() error { return f.err }
func (f *fakeRestart) Restart()     { f.n.Add(1) }

// restartEnv is an interface with the restart and settings in memory: the
// environment and the configuration in use are the same.
func restartEnv(t *testing.T, mutate func(*Options)) (*env, *memSettings, *fakeRestart) {
	t.Helper()
	cfg, err := config.Load(func(k string) string {
		return map[string]string{"DOWNLOADER": "embedded", "DOWNLOAD_DIR": "/d", "DATA_DIR": t.TempDir()}[k]
	})
	if err != nil {
		t.Fatal(err)
	}
	db, f := &memSettings{env: cfg, m: map[string]string{}}, &fakeRestart{}
	e := newEnvWith(t, func(o *Options) {
		cfg.AllowedHosts = o.Config.AllowedHosts
		o.Config, o.Settings, o.Getenv, o.Restart = cfg, db, func(string) string { return "" }, f
		o.Boot = func() view.Boot {
			return view.Boot{Started: time.Now(), Off: 300 * time.Millisecond, OffKnown: true, Ready: 1100 * time.Millisecond}
		}
		if mutate != nil {
			mutate(o)
		}
	})
	return e, db, f
}

var reRestartBox = regexp.MustCompile(`(?s)<section class="setsec restartbox".*?</section>`)

// The settings page says what waits for the restart from what is saved now,
// whoever wrote it, and offers the restart after a save only when it is needed.
func TestSettingsSayWhatWaitsForTheRestart(t *testing.T) {
	e, db, f := restartEnv(t, nil)
	box := func() string { return reRestartBox.FindString(body(e.get("/impostazioni"))) }
	if b := box(); !strings.Contains(b, "Ultimo riavvio: 1,4\u00a0s. Il container resta acceso.") || !strings.Contains(b, `<a class="btn" href="impostazioni/riavvia">Riavvia…</a>`) || strings.Contains(b, "In attesa") {
		t.Errorf("nothing waits: %s", b)
	}
	mustContain(t, e.get("/impostazioni"), "non rilegge il file <code>.env</code>, che carica systemd.")

	db.m["TORRENT_DNS"] = "10.0.0.1" // as eminenza settings set does
	if b := box(); !strings.Contains(b, "In attesa del riavvio: server DNS.") {
		t.Errorf("written at the terminal: %s", b)
	}
	const now = `<a class="btn primary" href="impostazioni/riavvia">Riavvia ora</a>`
	w := e.post("/impostazioni", url.Values{"TORRENT_PORT": {"36001"}, "era.TORRENT_PORT": {"0"}})
	at := afterRedirect(t, w)
	mustContain(t, e.get(at), "Salvato; dal prossimo avvio: porta dei peer.", now, "In attesa del riavvio: server DNS, porta dei peer.")

	// Put back as they were, they wait no more, also on the page of that save.
	delete(db.m, "TORRENT_DNS")
	db.m["TORRENT_PORT"] = "0"
	w = e.get(at)
	mustContain(t, w, "Salvato; già in uso: porta dei peer.")
	mustNotContain(t, w, now, "In attesa del riavvio")

	// Settings the start would refuse are said.
	db.m["TORRENT_PORT"] = "x"
	if b := box(); !strings.Contains(b, "non riparte") {
		t.Errorf("settings not good: %s", b)
	}
	// A restart would close well and never start again: it cannot be asked,
	// not even with the form of a page of before.
	w = e.get("/impostazioni/riavvia")
	mustContain(t, w, "Attenzione: le impostazioni salvate non vanno bene", `href="impostazioni">Indietro</a>`)
	mustNotContain(t, w, `type="submit"`)
	action, form := formOf(t, body(w))
	w = e.post(action, form)
	mustStatus(t, w, http.StatusConflict)
	mustContain(t, w, "Niente è stato riavviato.")
	if e.srv.restarting.going() || f.n.Load() != 0 {
		t.Error("it restarts with settings that the start refuses")
	}
}

// Without a program that can start itself again there is nothing of it.
func TestNoRestartNoButton(t *testing.T) {
	e, _, _ := restartEnv(t, func(o *Options) { o.Restart = nil })
	mustNotContain(t, e.get("/impostazioni"), "impostazioni/riavvia", ".env</code>")
	mustStatus(t, e.get("/impostazioni/riavvia"), http.StatusNotFound)
}

// The page of the restart is the one of the window too; it is confirmed once,
// whatever is sent again, and only by the start of the program that made it.
func TestTheRestartIsAskedOnce(t *testing.T) {
	e, db, f := restartEnv(t, func(o *Options) { o.Working = func() (int, int) { return 1, 0 } })
	db.m["TORRENT_DNS"] = "10.0.0.1"
	js := body(e.get("/static/app.js"))
	if links := scriptPattern(t, js, "LINKS"); !links.MatchString("impostazioni/riavvia") {
		t.Error("the script does not open the restart in the window")
	}
	w := e.get("/impostazioni/riavvia")
	mustContain(t, w, "<h1>Riavviare Eminenza?</h1>", "Entra in uso: server DNS.", "C&#39;è una ricerca in corso")
	if m := windowMark(t, body(w)); m != "plan" {
		t.Errorf("the plan says %q", m)
	}
	action, form := formOf(t, body(w))
	if action != "/impostazioni/riavvia" {
		t.Fatal(action)
	}
	// Nobody asked: the page that waits leads to the settings.
	wait := "/impostazioni/riavvia/attesa?da=" + e.srv.bootID
	if to := afterRedirect(t, e.get(wait)); to != "/impostazioni" {
		t.Errorf("waiting for nothing: %s", to)
	}

	// Another site, another name: as for every other action.
	mustStatus(t, e.do(http.MethodPost, action, form, map[string]string{"Origin": "http://altro.example"}), http.StatusForbidden)
	for _, c := range [][2]string{{http.MethodPost, action}, {http.MethodGet, "/impostazioni/riavvia/avvio"}} {
		r := httptest.NewRequest(c[0], c[1], strings.NewReader(form.Encode()))
		r.Host = "altro.example"
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		e.h.ServeHTTP(w, r)
		mustStatus(t, w, http.StatusMisdirectedRequest)
	}

	// The page of another start, and one that names other settings.
	old := url.Values{"avvio": {"X"}, "voci": form["voci"]}
	w = e.post(action, old)
	mustStatus(t, w, http.StatusConflict)
	mustContain(t, w, "è già ripartita da quando")
	db.m["TORRENT_DNS"] = "10.0.0.2"
	w = e.post(action, form)
	mustStatus(t, w, http.StatusConflict)
	mustContain(t, w, "Nel frattempo sono cambiate le impostazioni")
	if e.srv.restarting.going() {
		t.Fatal("a restart nobody confirmed")
	}

	_, form = formOf(t, body(w))
	for range 3 { // two clicks, and another tab
		w = e.post(action, form)
		mustStatus(t, w, http.StatusSeeOther)
		if to := afterRedirectFrom(t, action, w); to != wait {
			t.Fatalf("after the confirmation: %s", to)
		}
	}
	if e.srv.restarting.begin(f.Restart) { // two confirmations at the same moment
		t.Error("begun twice")
	}
	if to := afterRedirectFrom(t, action, e.get(action)); to != wait {
		t.Errorf("the plan while it restarts: %s", to)
	}
	if f.n.Load() != 0 {
		t.Error("the stop begins before the page that waits")
	}
	w = e.get(wait)
	mustContain(t, w, `<noscript><meta http-equiv="refresh" content="15"></noscript>`, `data-avvio="`+e.srv.bootID+`"`, `src="static/settings.js"`)
	if m := windowMark(t, body(w)); m != "wait" {
		t.Errorf("the page that waits says %q", m)
	}
	mustContain(t, e.get("/impostazioni/riavvia/avvio"), `{"avvio":"`+e.srv.bootID+`"}`)
	time.Sleep(restartAfterPage - 300*time.Millisecond)
	e.get(wait) // loaded again: it puts nothing off
	time.Sleep(600 * time.Millisecond)
	if n := f.n.Load(); n != 1 {
		t.Errorf("restarted %d times", n)
	}

	// The next start: the page that waited goes to the settings, which say it once for that start.
	next, _, _ := restartEnv(t, nil)
	to := afterRedirectFrom(t, action, next.get(wait))
	if to != "/impostazioni?ripartita="+next.srv.bootID {
		t.Fatalf("after the restart: %s", to)
	}
	mustContain(t, next.get(to), "Eminenza è ripartita in 1,4 s.")
	mustNotContain(t, e.get(to), "Eminenza è ripartita in")
}

// The program that is not there any more stops nothing.
func TestTheRestartThatCannotBe(t *testing.T) {
	e, _, f := restartEnv(t, nil)
	f.err = errors.New("no such file")
	action, form := formOf(t, body(e.get("/impostazioni/riavvia")))
	w := e.post(action, form)
	mustStatus(t, w, http.StatusInternalServerError)
	mustContain(t, w, "Non si è fermato niente.")
	if e.srv.restarting.going() {
		t.Error("it restarts")
	}
}

// settings.js reads what the page that waits has.
func TestTheScriptOfTheRestartMatchesTheMarkup(t *testing.T) {
	src, err := os.ReadFile("static/settings.js")
	if err != nil {
		t.Fatal(err)
	}
	page, err := os.ReadFile("templates/restart.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range [][2]string{{"[data-avvio]", "data-avvio="}, {"dataset.url", "data-url="}, {"dataset.back", "data-back="}, {".restartsaid", `class="restartsaid"`}, {"got.avvio", "impostazioni/riavvia/avvio"}} {
		if !strings.Contains(string(src), c[0]) || !strings.Contains(string(page), c[1]) {
			t.Errorf("%s in the script, %s in the page", c[0], c[1])
		}
	}
}

// The port found on the router while the engine runs waits for the restart, as
// the line under UPnP says.
func TestThePortFoundWaitsOnThePage(t *testing.T) {
	e, _ := portEnv(t, upnp.SearchResult{})
	e.srv.opt.Restart = &fakeRestart{}
	if b := reRestartBox.FindString(body(e.get("/impostazioni"))); !strings.Contains(b, "In attesa del riavvio: la porta 40055 trovata sul router.") {
		t.Errorf("the box: %s", b)
	}
}

// Message 684, 3: the plan says what was written and not saved, with the names
// of the settings alone; the script puts them in the links to it.
func TestTheRestartSaysWhatIsNotSaved(t *testing.T) {
	e, _, _ := restartEnv(t, nil)
	w := e.get("/impostazioni/riavvia?scritti=TORRENT_PORT,PIPPO,TORRENT_DNS")
	mustContain(t, w, "<li>Valori scritti e non salvati: server DNS, porta dei peer. Il riavvio li perde: per tenerli torna indietro e premi «Salva».</li>", `href="impostazioni" data-typed>Indietro</a>`)
	mustNotContain(t, w, "PIPPO")
	for _, at := range []string{"/impostazioni/riavvia", "/impostazioni/riavvia?scritti=", "/impostazioni/riavvia?scritti=PIPPO"} {
		mustNotContain(t, e.get(at), "non salvati", "data-typed")
	}
	src, err := os.ReadFile("static/settings.js")
	if err != nil {
		t.Fatal(err)
	}
	page := body(e.get("/impostazioni"))
	for _, c := range [][2]string{{`"form.settings"`, `<form class="settings"`}, {`input[name^="era."]`, `name="era.TORRENT_PORT"`}, {`getElementById("f-" + key)`, `id="f-TORRENT_PORT"`},
		{`a[href^="impostazioni/riavvia"]`, `href="impostazioni/riavvia"`}, {`?` + typedParam + `=`, ""}, {"a[data-typed]", ""}, {`window.addEventListener("pageshow", noteTyped)`, ""}} {
		if !strings.Contains(string(src), c[0]) || !strings.Contains(page, c[1]) {
			t.Errorf("settings.js has not %q, or the page has not %q", c[0], c[1])
		}
	}
	// the page as it is loaded has nothing written: every field is as it was
	for _, m := range regexp.MustCompile(`name="era\.([A-Z_]+)" value="([^"]*)"`).FindAllStringSubmatch(page, -1) {
		in := regexp.MustCompile(`<input id="f-` + m[1] + `"[^>]* value="([^"]*)"`).FindStringSubmatch(page)
		if in != nil && in[1] != m[2] {
			t.Errorf("%s: the field has %q, loaded with %q", m[1], in[1], m[2])
		}
	}
}
