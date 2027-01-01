package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/backup"
	"github.com/manuwazhere/eminenza/internal/firstrun"
	"github.com/manuwazhere/eminenza/internal/requests"
)

// fakeRefill is a Refiller that answers as *requests.Service does, without a disk.
type fakeRefill struct {
	mu      sync.Mutex
	plan    requests.RefillPlan
	disk    chan struct{} // not nil: both hang until it closes, whatever the context
	started int
	late    error // what the context said to a start that came back from the disk
}

func (f *fakeRefill) hang() {
	if f.disk != nil {
		<-f.disk
	}
}

func (f *fakeRefill) PlanRefill(context.Context) (requests.RefillPlan, error) {
	f.hang()
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.plan, nil
}

func (f *fakeRefill) StartRefill(ctx context.Context, token string, sure bool) (requests.RefillPlan, error) {
	f.hang()
	f.mu.Lock()
	defer f.mu.Unlock()
	p := f.plan
	switch {
	case ctx.Err() != nil:
		f.late = ctx.Err()
		return p, ctx.Err()
	case token != p.Token:
		return p, requests.ErrRefillChanged
	case p.Nothing():
		return p, requests.ErrRefillNothing
	case p.Blocked != "":
		return p, requests.ErrRefillBlocked
	case p.Ask != "" && !sure:
		return p, requests.ErrRefillSure
	}
	f.started++
	for _, x := range p.Titles {
		f.plan.Going = append(f.plan.Going, requests.RefillGoing{RequestID: x.RequestID, Title: x.Title, Kind: x.Kind})
	}
	f.plan.Titles, f.plan.Link, f.plan.Fetch, f.plan.Search, f.plan.Choose, f.plan.Token = nil, 0, 0, 0, 0, "dopo"
	return p, nil
}

func (f *fakeRefill) set(change func(*requests.RefillPlan)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change(&f.plan)
}

// missingPlan has one title for each case, one that the person chooses for and
// one that is left alone.
func missingPlan() requests.RefillPlan {
	return requests.RefillPlan{Token: "uno", Link: 1, Fetch: 1, Search: 2, Choose: 1, Files: 9, Bytes: 12 << 30, SearchBytes: 5 << 30, Free: 190 << 30, OnlyDownloads: 3,
		Titles: []requests.RefillTitle{
			{RequestID: 1, Title: "Alfa (2001)", Kind: requests.RefillLink, Files: 1},
			{RequestID: 2, Title: "Serie, stagione 1: le puntate 2 e 3", Kind: requests.RefillFetch, Files: 6, Bytes: 12 << 30},
			{RequestID: 3, Title: "Beta (2002)", Kind: requests.RefillSearch, Files: 1, Bytes: 2 << 30},
			{RequestID: 4, Title: "Gamma (2003)", Kind: requests.RefillSearch, Files: 1, Bytes: 3 << 30, Choose: true}},
		Left:     []requests.RefillLeft{{RequestID: 5, Title: "Delta (2004)", Why: "in libreria c'è un file diverso"}},
		Folders:  []requests.RefillFolder{{Key: requests.FolderDownloads, Files: 50, Missing: 8}, {Key: requests.FolderMovies, Files: 40, Missing: 3}, {Key: requests.FolderShows, Files: 60, Missing: 6}},
		Warnings: []string{"I dati riscaricati si sommano."}}
}

func plainly(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "\u00a0", " "), "&#39;", "'")
}

// confirmOf is what the browser sends with the button of the plan, and the words
// on it; the box of the question is ticked with tick.
func confirmOf(t *testing.T, page string, tick bool) pageForm {
	t.Helper()
	f := formTo(t, page, "impostazioni/copia/file")
	_, rest, _ := strings.Cut(page, `action="impostazioni/copia/file"`)
	rest, _, _ = strings.Cut(rest, "</form>")
	for _, tag := range reFieldTag.FindAllString(rest, -1) {
		if a := attrsOf(tag); a["type"] == "checkbox" && tick {
			f.fields.Set(a["name"], a["value"])
		}
	}
	return f
}

// linkNamed is the address of the link with these words, as the browser goes there.
func linkNamed(t *testing.T, page, words string) string {
	t.Helper()
	before, _, ok := strings.Cut(page, ">"+words+"</a>")
	if !ok {
		t.Fatalf("no link «%s» in %s", words, page)
	}
	return linkOf(attrsOf(before[strings.LastIndex(before, "<a "):] + ">")["href"])
}

func has(t *testing.T, page string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(plainly(page), w) {
			t.Errorf("no %q in %s", w, page)
		}
	}
}

func hasNot(t *testing.T, page string, not ...string) {
	t.Helper()
	for _, w := range not {
		if strings.Contains(plainly(page), w) {
			t.Errorf("%q in %s", w, page)
		}
	}
}

func refillSite(t *testing.T, f *fakeRefill, c *fakeCopies) *env {
	return newEnvWith(t, func(o *Options) {
		o.Backup, o.Refill, o.Restored = c, f, c.waits.Waiting
		o.Restart = &fakeAgain{c: make(chan struct{})}
	})
}

// goesTo is where the answer to the confirmation sends the browser.
func goesTo(w *httptest.ResponseRecorder) string {
	from, _ := url.Parse("/impostazioni/copia/file")
	to, _ := from.Parse(w.Header().Get("Location"))
	return to.RequestURI()
}

func (e *env) send(f pageForm) *httptest.ResponseRecorder {
	return e.post("/"+f.action, f.fields)
}

// The plan, from the button of the page of the copies, also with the copies off;
// the confirmation does what was shown once, also pressed twice.
func TestTheMissingFilesInThePages(t *testing.T) {
	f := &fakeRefill{plan: missingPlan()}
	e := refillSite(t, f, &fakeCopies{})
	home := e.get("/impostazioni/copia").Body.String()
	has(t, home, "Le copie sono spente")
	to := linkNamed(t, home, "Controlla i file della libreria")
	page := e.get(to).Body.String()
	has(t, page, "Mancano 9 file di 4 titoli.", "1 titolo: il file c'è ancora fra i download", "1 titolo: si riscarica lo stesso torrent", "2 titoli: il torrent non c'è più",
		"1 va in «Da scegliere»", "Gamma (2003) (da scegliere)", "12,0 GiB", "190,0 GiB", "circa 5,0 GiB", "I dati riscaricati si sommano.", "3 titoli sono in libreria",
		"<strong>Delta (2004)</strong>: in libreria c'è un file diverso", "1 resta com'è")
	hasNot(t, page, "Già confermati", `name="mancano"`, `type="checkbox"`)
	if f.started != 0 {
		t.Fatal("a page that is read starts something")
	}
	form := confirmOf(t, page, false)
	if form.method != http.MethodPost || form.button != "Riscarica quello che manca" {
		t.Errorf("%+v", form)
	}
	for range 2 {
		w := e.send(form)
		if w.Code != http.StatusSeeOther || f.started != 1 {
			t.Fatalf("%d, %d started: %s", w.Code, f.started, w.Body)
		}
		page = e.get(goesTo(w)).Body.String()
	}
	has(t, page, "Già confermati", "<strong>Gamma (2003)</strong>: si cerca di nuovo", "<strong>Alfa (2001)</strong>: torna in libreria", `href="download"`, `href="richieste"`, "Non c'è altro da confermare")
	hasNot(t, page, `action="impostazioni/copia/file"`)

	// Everything is back.
	f.set(func(p *requests.RefillPlan) {
		*p = requests.RefillPlan{Token: "tre", Folders: []requests.RefillFolder{{Key: requests.FolderMovies, Files: 40}}}
	})
	has(t, e.get(linkOf("impostazioni/copia/file?avviato=1")).Body.String(), "✓ Confermato", "✓ I 40 file della libreria ci sono tutti.")
	page = e.get(to).Body.String()
	hasNot(t, page, "Confermat", `action="impostazioni/copia/file"`)

	if w := e.post("/impostazioni/copia/file", nil); w.Code != http.StatusBadRequest {
		t.Errorf("without a plan: %d", w.Code)
	}
}

func TestOnlyLinksIsNotADownload(t *testing.T) {
	p := missingPlan()
	p.Titles, p.Fetch, p.Search, p.Choose, p.Files, p.Warnings = p.Titles[:1], 0, 0, 0, 1, nil
	e := refillSite(t, &fakeRefill{plan: p}, &fakeCopies{})
	page := e.get("/impostazioni/copia/file").Body.String()
	if b := confirmOf(t, page, false).button; b != "Rimetti in libreria" {
		t.Error(b)
	}
	hasNot(t, page, "Spazio libero")
}

// All the titles are by hand: nothing is sent, and the page says so.
func TestTheMissingFilesOfTitlesByHand(t *testing.T) {
	p := missingPlan()
	p.Titles, p.Link, p.Fetch, p.Search, p.Choose, p.Files = p.Titles[3:], 0, 0, 1, 1, 1
	e := refillSite(t, &fakeRefill{plan: p}, &fakeCopies{})
	page := e.get("/impostazioni/copia/file").Body.String()
	has(t, page, "1 titolo: il torrent non c'è più. Va in «Da scegliere»: la release la scegli tu.")
	hasNot(t, page, "Si cerca una release nuova")
}

// Another plan than the one shown, a disk that may be away, no room: nothing
// starts, and the page says why.
func TestTheMissingFilesRefused(t *testing.T) {
	f := &fakeRefill{plan: missingPlan()}
	e := refillSite(t, f, &fakeCopies{})
	old := confirmOf(t, e.get("/impostazioni/copia/file").Body.String(), true)
	f.set(func(p *requests.RefillPlan) { p.Token, p.Titles, p.Link = "due", p.Titles[1:], 0 })
	w := e.send(old)
	if w.Code != http.StatusConflict || f.started != 0 {
		t.Fatalf("changed: %d, %d started", w.Code, f.started)
	}
	has(t, w.Body.String(), "è cambiato qualcosa, e niente è partito", "di 3 titoli")
	if got := confirmOf(t, w.Body.String(), false).fields.Get("piano"); got != "due" {
		t.Errorf("the plan shown is %q", got)
	}

	const ask = "Nella cartella dei film (/dati/film) non c'è nessuno dei file: sei sicuro che il disco sia quello giusto?"
	f.set(func(p *requests.RefillPlan) { p.Ask = ask })
	page := e.get("/impostazioni/copia/file").Body.String()
	has(t, page, ask)
	w = e.send(confirmOf(t, page, false))
	if w.Code != http.StatusConflict || f.started != 0 {
		t.Fatalf("without the yes: %d, %d started", w.Code, f.started)
	}
	has(t, w.Body.String(), "prima rispondi alla domanda", ask)
	yes := confirmOf(t, w.Body.String(), true)

	const room = "Non c'è abbastanza spazio sul disco dei download: servono 12,0 GiB e ce ne sono 3,0 GiB."
	f.set(func(p *requests.RefillPlan) { p.Blocked = room })
	w = e.send(yes)
	if w.Code != http.StatusConflict || f.started != 0 {
		t.Fatalf("no room: %d, %d started", w.Code, f.started)
	}
	has(t, w.Body.String(), "Niente è partito.", room)
	hasNot(t, w.Body.String(), `action="impostazioni/copia/file"`, `type="checkbox"`, "se confermi")
	linkNamed(t, w.Body.String(), "Ricontrolla")

	f.set(func(p *requests.RefillPlan) { p.Blocked = "" })
	if w := e.send(yes); w.Code != http.StatusSeeOther || f.started != 1 {
		t.Errorf("with the yes: %d, %d started", w.Code, f.started)
	}
}

// A disk that hangs: the page answers, nobody else is sent to the disk, and a
// confirmation that was told «niente è partito» does not start later.
func TestTheMissingFilesWithADiskThatHangs(t *testing.T) {
	f := &fakeRefill{plan: missingPlan()}
	e := refillSite(t, f, &fakeCopies{})
	form := confirmOf(t, e.get("/impostazioni/copia/file").Body.String(), true)
	e.srv.lookWait = 50 * time.Millisecond
	f.disk = make(chan struct{})
	begun := time.Now()
	for i, w := range []*httptest.ResponseRecorder{e.send(form), e.get("/impostazioni/copia/file"), e.send(form)} {
		if w.Code != http.StatusServiceUnavailable {
			t.Errorf("%d: %d", i, w.Code)
		}
		has(t, w.Body.String(), "Nessuna risposta in tempo", "Niente è partito")
		linkNamed(t, w.Body.String(), "Riprova")
	}
	if d := time.Since(begun); d > 5*time.Second {
		t.Errorf("the pages took %s", d)
	}
	close(f.disk)
	e.srv.lookWait = lookWait
	page := e.get("/impostazioni/copia/file").Body.String() // after the one left behind
	f.mu.Lock()
	if f.started != 0 || !errors.Is(f.late, context.DeadlineExceeded) {
		t.Errorf("%d started later, %v", f.started, f.late)
	}
	f.mu.Unlock()
	if w := e.send(confirmOf(t, page, false)); w.Code != http.StatusSeeOther || f.started != 1 {
		t.Errorf("once the disk is back: %d, %d started", w.Code, f.started)
	}
}

// After a restore: «Riprendi» stays as it is, and beside it there is the way to
// the plan, whose button says to go on too and restarts.
func TestTheMissingFilesAfterARestore(t *testing.T) {
	waits := backup.Waits{Waiting: true, Files: 340, Missing: 12}
	f, c := &fakeRefill{plan: missingPlan()}, &fakeCopies{waits: waits}
	e := refillSite(t, f, c)
	home := e.get("/impostazioni/copia").Body.String()
	if r := formTo(t, home, "impostazioni/copia/riprendi"); r.button != "Riprendi" || r.fields.Get("mancano") != "12" {
		t.Errorf("%+v", r)
	}
	hasNot(t, home, "Controlla i file della libreria", "non si riscaricano da soli")
	to := linkNamed(t, home, "Riprendi e riscarica quello che manca")
	page := e.get(to).Body.String()
	form := confirmOf(t, page, false)
	if form.button != "Riprendi e riscarica quello che manca" || form.fields.Get("mancano") != "12" {
		t.Errorf("%+v", form)
	}
	has(t, page, "si riavvia, poi comincia")

	// The number of «Riprendi» is another: nothing at all.
	c.waits.Missing = 13
	if w := e.send(form); w.Code != http.StatusConflict || f.started != 0 || !c.waits.Waiting || e.srv.restarting.going() {
		t.Errorf("another number: %d, %d started, %+v", w.Code, f.started, c.waits)
	} else {
		form = confirmOf(t, w.Body.String(), false)
	}
	// Refused by the plan: it waits still.
	f.set(func(p *requests.RefillPlan) { p.Ask = "È il disco giusto?" })
	w := e.send(form)
	if w.Code != http.StatusConflict || !c.waits.Waiting || e.srv.restarting.going() {
		t.Errorf("without the yes: %d, %+v", w.Code, c.waits)
	}
	form = confirmOf(t, w.Body.String(), true)
	for range 2 {
		w = e.send(form)
		if w.Code != http.StatusSeeOther || f.started != 1 || c.waits.Waiting || !e.srv.restarting.going() {
			t.Fatalf("%d, %d started, %+v: %s", w.Code, f.started, c.waits, w.Body)
		}
	}
	at := goesTo(w)
	if !strings.HasPrefix(at, "/impostazioni/riavvia/attesa?") {
		t.Fatalf("at %s", at)
	}
	wait := e.get(at).Body.String()
	hasNot(t, wait, "aspetta te", "impostazioni/copia/riprendi")
	has(t, wait, `data-back="impostazioni/copia/file?ripartita="`, "ai file della libreria")
	if w := e.get("/impostazioni/copia/file"); w.Code != http.StatusSeeOther {
		t.Errorf("the plan while it restarts: %d", w.Code)
	}
}

// A start that ended after the yes and before the wait went: the same button
// finishes it, with nothing new to confirm.
func TestTheMissingFilesConfirmedHalfway(t *testing.T) {
	p := missingPlan()
	p.Going = []requests.RefillGoing{{RequestID: 1, Title: "Alfa (2001)", Kind: requests.RefillFetch}}
	p.Titles, p.Link, p.Fetch, p.Search, p.Choose = nil, 0, 0, 0, 0
	f, c := &fakeRefill{plan: p}, &fakeCopies{waits: backup.Waits{Waiting: true, Files: 3, Missing: 1}}
	e := refillSite(t, f, c)
	page := e.get("/impostazioni/copia/file").Body.String()
	has(t, page, "Aspettano te: cominciano quando riprendi.")
	if w := e.send(confirmOf(t, page, false)); w.Code != http.StatusSeeOther || c.waits.Waiting || !e.srv.restarting.going() {
		t.Errorf("%d, %+v: %s", w.Code, c.waits, w.Body)
	}
}

// The settings lead to the page of the copies, which has the button.
func TestTheSettingsLeadToTheMissingFiles(t *testing.T) {
	env := wholeConfig(t)
	e, _, st := settingsEnv(t, env, nil, nil)
	e.srv.opt.Backup, e.srv.opt.Refill, e.srv.opt.FirstRun = &fakeCopies{}, &fakeRefill{plan: missingPlan()}, &firstrun.Service{Env: env, Store: st}
	e.h = e.srv.Handler()
	to := linkNamed(t, e.get("/impostazioni").Body.String(), "Copie e file della libreria")
	linkNamed(t, e.get(to).Body.String(), "Controlla i file della libreria")
}

// Without the service there is no button and no page.
func TestNoButtonForTheMissingFiles(t *testing.T) {
	for _, waits := range []backup.Waits{{}, {Waiting: true, Files: 340, Missing: 12}} {
		e := newEnvWith(t, func(o *Options) { o.Backup, o.Restored = &fakeCopies{waits: waits}, waits.Waiting })
		page := e.get("/impostazioni/copia").Body.String()
		hasNot(t, page, "impostazioni/copia/file", "Controlla i file", "riscarica quello")
		if waits.Waiting {
			has(t, page, "non si riscaricano da soli")
		}
		if w := e.get("/impostazioni/copia/file"); w.Code != http.StatusNotFound {
			t.Errorf("%d", w.Code)
		}
	}
}
