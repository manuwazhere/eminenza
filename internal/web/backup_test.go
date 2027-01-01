package web

import (
	"context"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/backup"
	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/firstrun"
)

// fakeCopies is a Backups without a disk.
type fakeCopies struct {
	mu     sync.Mutex
	st     backup.Status
	made   backup.Status // of the next copy
	waits  backup.Waits
	disk   chan struct{} // not nil: Make and Waits hang until it closes
	resume []int
}

func (f *fakeCopies) set(st backup.Status) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.st = st
}

func (f *fakeCopies) Status() backup.Status {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.st
}
func (f *fakeCopies) Wake() {}
func (f *fakeCopies) hang(ctx context.Context) {
	if f.disk != nil {
		select {
		case <-f.disk:
		case <-ctx.Done():
		}
	}
}
func (f *fakeCopies) Make(ctx context.Context) error {
	st := f.Status()
	st.Making = true
	f.set(st)
	f.hang(ctx)
	f.set(f.made)
	return nil
}
func (f *fakeCopies) Adopt(context.Context) error { return nil }
func (f *fakeCopies) Waits(ctx context.Context) (backup.Waits, error) {
	f.hang(ctx)
	return f.waits, ctx.Err()
}
func (f *fakeCopies) Resume(_ context.Context, missing int) error {
	f.resume = append(f.resume, missing)
	if missing != f.waits.Missing {
		return backup.ErrPlanChanged
	}
	return nil
}

func (f *fakeCopies) ResumeAnd(ctx context.Context, missing int, also func(context.Context) error) error {
	f.hang(ctx)
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := ctx.Err(); err != nil || !f.waits.Waiting {
		return err
	}
	if missing != f.waits.Missing {
		return backup.ErrPlanChanged
	}
	if err := also(ctx); err != nil {
		return err
	}
	f.resume = append(f.resume, missing)
	f.waits.Waiting = false
	return nil
}

func copyBlock(t *testing.T, page string) string {
	t.Helper()
	_, b, ok := strings.Cut(page, `id="copia-stato"`)
	if !ok {
		t.Fatalf("no block of the copies in %s", page)
	}
	b, _, _ = strings.Cut(b, `class="setdesc"`)
	return b
}

// The row of the settings says how the copies go, and its buttons answer.
func TestTheCopiesInTheSettings(t *testing.T) {
	f := &fakeCopies{}
	env := wholeConfig(t)
	env.BackupDir = "/copie"
	e, _, st := settingsEnv(t, env, nil, nil)
	e.srv.opt.Backup, e.srv.opt.FirstRun = f, &firstrun.Service{Env: env, Store: st}
	e.h = e.srv.Handler()
	at := time.Now().Truncate(time.Minute)
	good := backup.Status{Folder: "/copie", Last: at, Size: 1300 << 10, Next: at.AddDate(0, 0, 1)}
	for name, c := range map[string]struct {
		st        backup.Status
		want, not []string
	}{
		"good":        {good, []string{"alle " + at.Format("15:04"), "1,3", "domani", `type="submit" form="copia-adesso"`}, []string{"hx-get", "✓", "giusta"}},
		"not looked":  {backup.Status{}, []string{"Sto facendo la copia", `hx-get="impostazioni/copia/stato?da=impostazioni"`}, []string{"spente"}},
		"none":        {backup.Status{Folder: "/copie"}, []string{"ancora nessuna"}, nil},
		"gone":        {backup.Status{Folder: "/copie", Error: "Non c'è."}, []string{"non si sa", "Non c&#39;è."}, []string{"ancora nessuna", "giusta"}},
		"no sign":     {backup.Status{Folder: "/copie", Last: at, Error: "Manca.", NoSign: true}, []string{"alle ", `form="copia-riconosci"`}, []string{"non si sa"}},
		"being tried": {backup.Status{Folder: "/copie", Error: "Manca.", NoSign: true, Making: true}, []string{"Sto facendo"}, []string{"Manca.", "giusta"}},
	} {
		f.set(c.st)
		page := e.get("/impostazioni").Body.String()
		for _, id := range []string{`form id="copia-adesso" method="post"`, `form id="copia-riconosci" method="post"`} {
			if i := strings.Index(page, id); i < strings.Index(page, "</form>") {
				t.Errorf("%s: %s is not a form after the one of the settings", name, id)
			}
		}
		b := copyBlock(t, page)
		for _, w := range c.want {
			if !strings.Contains(b, w) {
				t.Errorf("%s: no %q in %s", name, w, b)
			}
		}
		for _, w := range c.not {
			if strings.Contains(b, w) {
				t.Errorf("%s: %q in %s", name, w, b)
			}
		}
	}
	f.set(good)
	f.made = good
	w := e.post("/impostazioni/copia/adesso", url.Values{"da": {"impostazioni"}})
	if got := w.Header().Get("Location"); w.Code != http.StatusSeeOther || !strings.HasSuffix(got, "impostazioni?chiesta=1#copia-stato") {
		t.Errorf("without scripts: %d %q", w.Code, got)
	}
	if b := copyBlock(t, e.get("/impostazioni?chiesta=1").Body.String()); !strings.Contains(b, "✓ Copia fatta") {
		t.Errorf("no answer: %s", b)
	}
	f.made.Error = "Il disco è in sola lettura."
	if page := e.get("/impostazioni/copia/stato?chiesta=1").Body.String(); strings.Contains(page, "<html") || !strings.Contains(page, "✓ Copia fatta") {
		t.Errorf("the block alone: %s", page)
	}
	e.post("/impostazioni/copia/adesso", nil)
	if b := e.get("/impostazioni/copia/stato?chiesta=1").Body.String(); strings.Contains(b, "✓") || !strings.Contains(b, "sola lettura") {
		t.Errorf("a copy not made: %s", b)
	}
}

func TestStatoSaysTheCopy(t *testing.T) {
	now := time.Now()
	at := now.AddDate(0, 0, -3)
	day := "il " + at.Format("02/01")
	for want, st := range map[string]backup.Status{
		"<dt>Copia di sicurezza</dt><dd>spenta</dd>":         {},
		"<dt>Copia di sicurezza</dt><dd>" + day:              {Folder: "/c", Last: at},
		"<dt>Copia di sicurezza</dt><dd>ancora nessuna</dd>": {Folder: "/c"},
		"<dt>Copia di sicurezza</dt><dd>in corso</dd>":       {Folder: "/c", Making: true},
		"<dt>Copia di sicurezza</dt><dd>non si fa</dd>":      {Folder: "/c", Error: "Mancano i permessi."},
		"<dt>Ultima copia riuscita</dt><dd>" + day:           {Folder: "/c", Error: "Mancano i permessi.", Last: at},
	} {
		e := newEnvWith(t, func(o *Options) { o.Backup = &fakeCopies{st: st} })
		page := e.get("/stato").Body.String()
		if !strings.Contains(strings.ReplaceAll(page, "\u00a0", " "), want) {
			t.Errorf("no %q", want)
		}
		if told := strings.Contains(page, "<strong>Copia di sicurezza</strong>: Mancano i permessi."); told != (st.Error != "") {
			t.Errorf("%q: why at the top: %v", want, told)
		}
	}
}

// After a restore every page says what waits; none waits for the disk.
func TestTheNoticeAfterARestore(t *testing.T) {
	f := &fakeCopies{waits: backup.Waits{Waiting: true, Files: 340, Missing: 12}, disk: make(chan struct{})}
	e := newEnvWith(t, func(o *Options) { o.Backup, o.Restored = f, true })
	begun := time.Now()
	page := e.get("/stato").Body.String()
	if !strings.Contains(page, "<strong>Dopo il ripristino</strong>") {
		t.Error("Stato does not say that everything waits")
	}
	if !strings.Contains(page, "vengono da una copia") || !strings.Contains(page, "Guarda e riprendi") || strings.Contains(page, `name="mancano"`) || time.Since(begun) > 3*time.Second {
		t.Errorf("with a disk that does not answer: after %s\n%s", time.Since(begun), page)
	}
	close(f.disk)
	for end := time.Now().Add(5 * time.Second); !strings.Contains(page, `name="mancano" value="12"`); page = e.get("/richieste").Body.String() {
		if time.Now().After(end) {
			t.Fatalf("no number: %s", page)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(page, "12 file su 340") || !strings.Contains(page, `action="impostazioni/copia/riprendi"`) {
		t.Errorf("%s", page)
	}
	f.waits.Missing = 13
	if w := e.post("/impostazioni/copia/riprendi", url.Values{"mancano": {"12"}}); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "Mancano 13 file su 340") {
		t.Errorf("another number: %d %s", w.Code, w.Body)
	}
	if page := e.get("/stato").Body.String(); !strings.Contains(page, `name="mancano" value="13"`) {
		t.Error("the notice keeps the old number")
	}
}

// fakeRestorer has a copy in /copie.
type fakeRestorer struct {
	film    string // the folder of the movies of the copy
	open    *backup.Opened
	confirm error
}

func (f *fakeRestorer) Sources(_ context.Context, folder string) ([]backup.Source, error) {
	if folder != "/copie" {
		return nil, backup.ErrLost
	}
	return []backup.Source{{Copy: backup.Copy{Name: "a.tar.gz", Size: 5 << 20, At: time.Now()}, Path: "/copie/a.tar.gz", Sheet: backup.Sheet{Version: "1.0"}},
		{Copy: backup.Copy{Name: "b.tar.gz"}, Path: "/copie/b.tar.gz", Error: "Questa copia è rovinata: scegline un'altra."}}, nil
}
func (f *fakeRestorer) Take(_ context.Context, path string) (backup.Opened, error) {
	if path != "/copie/a.tar.gz" {
		return backup.Opened{}, fs.ErrNotExist
	}
	f.open = &backup.Opened{Sheet: backup.Sheet{Version: "1.0", Taken: time.Now(), Downloader: "embedded", Folders: map[string]string{config.MoviesDirKey: f.film}}}
	return *f.open, nil
}
func (f *fakeRestorer) Open(ctx context.Context, src io.Reader) (backup.Opened, error) {
	return f.Take(ctx, "")
}
func (f *fakeRestorer) Opened() (backup.Opened, bool) {
	if f.open == nil {
		return backup.Opened{}, false
	}
	return *f.open, true
}
func (f *fakeRestorer) Plan(_ context.Context, folders map[string]string) (backup.Plan, error) {
	return backup.Plan{Found: 3, Missing: 1, Example: "/film/Manca.mkv", Token: "piano-1"}, nil
}
func (f *fakeRestorer) Confirm(context.Context, map[string]string, string, string) error {
	return f.confirm
}
func (f *fakeRestorer) Failure() string { return "" }

// The restore up to its plan, with the links and the buttons of the pages alone.
func TestTheRestoreWithoutScripts(t *testing.T) {
	e, again := firstSite(t)
	film := filepath.Join(e.dir, "film")
	if err := os.Mkdir(film, 0o755); err != nil {
		t.Fatal(err)
	}
	r := &fakeRestorer{film: film}
	s, err := NewFirstRun(Options{Config: e.first.Env, FirstRun: e.first, Restart: again, Restore: r, Hostname: "casa"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	e.h = s.FirstRunHandler()
	has := func(page string, want ...string) {
		t.Helper()
		for _, w := range want {
			if !strings.Contains(page, w) {
				t.Errorf("no %q in %s", w, page)
			}
		}
	}
	page := e.do("GET", "/benvenuto", nil).Body.String()
	has(page, `href="benvenuto/ripristina">Ho già una copia: ripristina<`, `name="BACKUP_DIR"`, "gli accessi degli indexer")
	page = e.do("GET", "/benvenuto/ripristina", nil).Body.String()
	has(page, `formaction="benvenuto/cartella" name="campo" value="ripristina"`)
	page = e.do("GET", "/benvenuto/cartella?campo=ripristina&cartella="+url.QueryEscape(e.dir), nil).Body.String()
	has(page, `method="get" action="benvenuto/ripristina"`, `name="cartella" value="`+e.dir+`"`, "campo=ripristina&amp;percorso=")
	page = e.do("GET", "/benvenuto/ripristina?cartella=/altrove", nil).Body.String()
	has(page, "Questa cartella non c&#39;è.")
	page = e.do("GET", "/benvenuto/ripristina?cartella=/copie", nil).Body.String()
	has(page, `name="percorso" value="/copie/a.tar.gz"`, "è rovinata")
	if strings.Contains(page, "/copie/b.tar.gz") {
		t.Error("a ruined copy can be opened")
	}
	if w := e.do("POST", "/benvenuto/ripristina", url.Values{"azione": {"apri"}, "percorso": {"/copie/c.tar.gz"}}); !strings.Contains(w.Body.String(), "non c&#39;è più") {
		t.Errorf("a file gone: %s", w.Body)
	}
	if w := e.do("POST", "/benvenuto/ripristina", url.Values{"azione": {"apri"}, "percorso": {"/copie/a.tar.gz"}}); w.Code != http.StatusSeeOther {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	page = e.do("GET", "/benvenuto/ripristina/controllo", nil).Body.String()
	has(page, "Trovati 3, ne manca 1", "/film/Manca.mkv", `name="piano" value="piano-1"`)
	js, err := fs.ReadFile(s.static, "setup.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"piano-file", "piano-fine"} { // what the script takes from the page again
		has(page, `id="`+id+`"`)
		has(string(js), id)
	}
	has(page, `data-plan="benvenuto/ripristina/controllo"`)

	// Confirmed twice: the second waits for the restart as the first.
	r.confirm = backup.ErrPending
	w := e.do("POST", "/benvenuto/ripristina/conferma", url.Values{"azione": {"conferma"}, "piano": {"piano-1"}, "MOVIES_DIR": {film}, "TV_DIR": {""}, "DOWNLOAD_DIR": {""}})
	if w.Code != http.StatusSeeOther || !strings.Contains(w.Header().Get("Location"), "benvenuto/attesa") {
		t.Errorf("pressed twice: %d %q %s", w.Code, w.Header().Get("Location"), w.Body)
	}
}
