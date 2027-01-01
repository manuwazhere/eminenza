package web

import (
	"context"
	"errors"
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
	"sync"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// cancelClient is a downloader for the cancel of a replacement (D55): the
// torrents it holds, the removals and the resumes it was asked for. It never
// touches a file.
type cancelClient struct {
	mu       sync.Mutex
	torrents map[string]download.Torrent
	deletes  []string
	resumed  []string
	files    map[string][]download.File // the files of a torrent, by hash
}

func (c *cancelClient) Add(context.Context, download.AddOptions) error {
	return errors.New("cancelClient: nothing is sent in these tests")
}

func (c *cancelClient) List(context.Context) ([]download.Torrent, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []download.Torrent
	for _, t := range c.torrents {
		out = append(out, t)
	}
	return out, nil
}

func (c *cancelClient) Files(_ context.Context, hash string) ([]download.File, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.files[strings.ToLower(hash)], nil
}

func (c *cancelClient) Get(_ context.Context, hash string) (download.Torrent, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	t, ok := c.torrents[strings.ToLower(hash)]
	if !ok {
		return download.Torrent{}, download.ErrNoTorrent
	}
	return t, nil
}

func (c *cancelClient) Delete(_ context.Context, hash string, files bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.deletes = append(c.deletes, fmt.Sprintf("%s %v", hash, files))
	delete(c.torrents, strings.ToLower(hash))
	return nil
}

func (c *cancelClient) Resume(_ context.Context, hash string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.resumed = append(c.resumed, hash)
	t := c.torrents[strings.ToLower(hash)]
	t.State = download.StateActive
	c.torrents[strings.ToLower(hash)] = t
	return nil
}

func (c *cancelClient) put(hash, name string, state download.State, progress float64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.torrents[hash] = download.Torrent{Hash: hash, Name: name, State: state, Progress: progress, ContentPath: "/downloads/" + name}
}

func (c *cancelClient) deleted() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.deletes)
}

// newCancelEnv is the interface with the real service of the cancel over the
// fake downloader (the adoption stays the fake one).
func newCancelEnv(t *testing.T) (*env, *cancelClient) {
	t.Helper()
	client := &cancelClient{torrents: map[string]download.Torrent{}}
	e := newEnvWith(t, func(o *Options) {
		o.Canceller = &requests.Service{Store: o.Store, Torrents: client, SavePath: "/downloads", Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	})
	return e, client
}

// replacing is a film with the saved search of savedSearch and a replacement
// by hand under way: the old grab ("buona") replaced, its mark of removal on,
// its torrent stopped in the client (D38); the new one ("grande", the third
// release of the list) downloading.
type replacing struct {
	r        store.Request
	old, new store.Grab
}

const (
	oldTitle = "Il.Nome.Della.Rosa.1986.1080p.ITA-GRP"
	newTitle = "Il.Nome.Della.Rosa.2160p"
)

func (e *env) replacing(client *cancelClient) replacing {
	e.t.Helper()
	ctx := context.Background()
	r := e.addMovie()
	e.savedSearch(r)
	old, err := e.st.AddGrab(ctx, store.Grab{RequestID: r.ID, ReleaseID: "buona", InfoHash: hash40("b"), Title: oldTitle, Method: requests.MethodManual})
	if err != nil {
		e.t.Fatal(err)
	}
	if err := e.st.SetGrabState(ctx, old.ID, store.GrabReplaced); err != nil {
		e.t.Fatal(err)
	}
	if err := e.st.SetRemovePending(ctx, old.ID, true); err != nil {
		e.t.Fatal(err)
	}
	nw, err := e.st.AddGrab(ctx, store.Grab{RequestID: r.ID, ReleaseID: "grande", InfoHash: hash40("c"), Title: newTitle, Method: requests.MethodManual})
	if err != nil {
		e.t.Fatal(err)
	}
	if err := e.st.SetItem(ctx, r.ID, 0, 0, store.StateSent, ""); err != nil {
		e.t.Fatal(err)
	}
	client.put(hash40("b"), "Rosa.B", download.StatePaused, .5)
	client.put(hash40("c"), "Rosa.C", download.StateActive, .2)
	return replacing{r: r, old: old, new: nw}
}

func (e *env) grab(r store.Request, id int64) store.Grab {
	e.t.Helper()
	grabs, err := e.st.Grabs(context.Background(), r.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	i := slices.IndexFunc(grabs, func(g store.Grab) bool { return g.ID == id })
	if i < 0 {
		e.t.Fatalf("no grab %d", id)
	}
	return grabs[i]
}

var reCancelForm = regexp.MustCompile(`(?s)<form class="annulla"([^>]*)>(.*?)</form>`)

// cancelFormsIn are the forms «Annulla scelta» of markup, as the browser
// sends them (formsIn, for the forms of «Usa questa»).
func cancelFormsIn(markup, path, page string) []sentForm {
	at, _ := url.Parse("http://arr.lan" + path)
	if m := baseRe.FindStringSubmatch(page); m != nil {
		at, _ = at.Parse(m[1])
	}
	var out []sentForm
	for _, m := range reCancelForm.FindAllStringSubmatch(markup, -1) {
		f := sentForm{attrs: m[1], values: url.Values{}}
		if a := reAction.FindStringSubmatch(m[1]); a != nil {
			u, _ := at.Parse(html.UnescapeString(a[1]))
			f.action = u.Path
		}
		for _, in := range reInput.FindAllStringSubmatch(m[2], -1) {
			f.values.Add(in[1], html.UnescapeString(in[2]))
		}
		if b := reButton.FindStringSubmatch(m[2]); b != nil {
			f.label = strings.TrimSpace(b[1])
		}
		out = append(out, f)
	}
	return out
}

// confirmButton is the label of the button of the confirmation form of a page.
func confirmButton(t *testing.T, page string) string {
	t.Helper()
	m := reConfirmForm.FindStringSubmatch(page)
	if m == nil {
		t.Fatalf("no confirmation form in:\n%s", page)
	}
	b := reButton.FindStringSubmatch(m[2])
	if b == nil {
		t.Fatalf("no button in the confirmation form:\n%s", m[0])
	}
	return strings.TrimSpace(b[1])
}

// rowOrder is the order of the titles of the rows of the list.
func rowOrder(page string) []string {
	var out []string
	for _, m := range regexp.MustCompile(`<span class="reltitle">([^<]*)</span>`).FindAllStringSubmatch(page, -1) {
		out = append(out, html.UnescapeString(m[1]))
	}
	return out
}

// The words of the row of the old release of a replacement under way: with
// «Annulla scelta» on the release at the top, and without it (the cancel is
// refused: only the state).
const (
	oldInLibraryText        = "Sostituita dalla release in cima: resta in libreria finché quella non è importata. Per tenere questa, usa «Annulla scelta» sulla release in cima."
	oldWhileDownloadingText = "Sostituita dalla release in cima: resta finché quella non è importata. Per tenere questa, usa «Annulla scelta» sulla release in cima."
	replacedRefusedText     = "Sostituita dalla release in cima: resta finché quella non è importata."
)

// D55: while a replacement is under way, the new choice is at the top of the
// list with «Annulla scelta» (red, sent by htmx as «Usa questa») in the place
// of «Usa questa», once; the old one shows only its state, with no button:
// it comes back by cancelling the new one.
func TestReleasesPageCancelChoiceDuringAReplacement(t *testing.T) {
	e, client := newCancelEnv(t)
	rp := e.replacing(client)
	listPath := fmt.Sprintf("/richieste/%d/release", rp.r.ID)
	w := e.get(listPath)
	mustStatus(t, w, http.StatusOK)
	page := body(w)

	if order := rowOrder(page); len(order) != 3 || order[0] != newTitle {
		t.Errorf("rows = %q: want the new choice first, once", order)
	}
	cell := releaseCell(t, page, newTitle)
	if f := formsIn(cell, listPath, page); len(f) != 0 {
		t.Errorf("the new choice offers «Usa questa»: %+v", f)
	}
	forms := cancelFormsIn(cell, listPath, page)
	if len(forms) != 1 || forms[0].label != "Annulla scelta" || forms[0].values.Get("grab") != fmt.Sprint(rp.new.ID) ||
		forms[0].action != fmt.Sprintf("/richieste/%d/release/annulla", rp.r.ID) {
		t.Fatalf("the cell of the new choice = %q, forms %+v", cell, forms)
	}
	if !strings.Contains(cell, `class="btn small danger"`) || !saysInUse(cell, "in download") {
		t.Errorf("the cell of the new choice = %q: want the red button and its state", cell)
	}
	f := forms[0]
	if formAttr(f.attrs, "method") != "post" || formAttr(f.attrs, "action") != formAttr(f.attrs, "hx-post") || formAttr(f.attrs, "hx-target") != "body" ||
		!strings.HasPrefix(formAttr(f.attrs, "hx-swap"), "innerHTML") || formAttr(f.attrs, "hx-sync") != "body:replace" || strings.Contains(f.attrs, "hx-push-url") {
		t.Errorf("«Annulla scelta» is not sent as «Usa questa»: %q", f.attrs)
	}

	cell = releaseCell(t, page, oldTitle)
	if len(formsIn(cell, listPath, page)) != 0 || len(cancelFormsIn(cell, listPath, page)) != 0 || !strings.Contains(cell, html.EscapeString(oldWhileDownloadingText)) {
		t.Errorf("the cell of the old one = %q: want only its state", cell)
	}
	// The other releases as before.
	if f := formsIn(releaseCell(t, page, "The.Name.Of.The.Rose.1986.1080p-ENG"), listPath, page); len(f) != 1 || f[0].label != "Accetta comunque" {
		t.Errorf("the refused release = %+v", f)
	}
}

// When the replacement is closed (the new one imported, the old one with its
// mark off), the old one offers «Usa questa» again (D40, D54) and the new one
// has no «Annulla scelta» (it is done).
func TestReleasesPageOldOneBackWhenTheReplacementIsClosed(t *testing.T) {
	e, client := newCancelEnv(t)
	rp := e.replacing(client)
	ctx := context.Background()
	listPath := fmt.Sprintf("/richieste/%d/release", rp.r.ID)
	page := body(e.get(listPath))
	if f := formsIn(releaseCell(t, page, oldTitle), listPath, page); len(f) != 0 {
		t.Fatalf("under way, the old one offers %+v", f)
	}

	if err := e.st.SetGrabState(ctx, rp.new.ID, store.GrabImported); err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetRemovePending(ctx, rp.old.ID, false); err != nil {
		t.Fatal(err)
	}
	delete(client.torrents, hash40("b"))
	page = body(e.get(listPath))
	cell := releaseCell(t, page, oldTitle)
	if f := formsIn(cell, listPath, page); len(f) != 1 || f[0].label != "Usa questa" || !strings.Contains(cell, "già inviata: sostituito") {
		t.Errorf("closed, the cell of the old one = %q, forms %+v: want «Usa questa»", cell, f)
	}
	cell = releaseCell(t, page, newTitle)
	if len(cancelFormsIn(cell, listPath, page)) != 0 || len(formsIn(cell, listPath, page)) != 0 {
		t.Errorf("closed, the cell of the new one = %q: want no button", cell)
	}
	if order := rowOrder(page); order[0] != oldTitle {
		t.Errorf("rows = %q: want the order of the search", order)
	}
}

// A revival brought back over the one in the library (D54) whose swap
// failed: A import_failed, B (the one that had replaced it) back in the
// library already, no library replacement saved and no mark of removal (as
// TestCancelARevivalWhoseSwapFailed in internal/requests). A has «Annulla
// scelta» all the same: the cancel takes its torrent away.
func TestCancelChoiceOfARevivalWhoseSwapFailed(t *testing.T) {
	e, client := newCancelEnv(t)
	ctx := context.Background()
	r := e.addMovie()
	e.savedSearch(r)
	a, err := e.st.AddGrab(ctx, store.Grab{RequestID: r.ID, ReleaseID: "buona", InfoHash: hash40("a"), Title: oldTitle, Method: requests.MethodManual})
	if err != nil {
		t.Fatal(err)
	}
	b, err := e.st.AddGrab(ctx, store.Grab{RequestID: r.ID, ReleaseID: "grande", InfoHash: hash40("d"), Title: newTitle, Method: requests.MethodManual})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetGrabState(ctx, a.ID, store.GrabImportFailed); err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetGrabState(ctx, b.ID, store.GrabImported); err != nil {
		t.Fatal(err)
	}
	if err := e.st.AddImport(ctx, store.Import{RequestID: r.ID, GrabID: b.ID, Source: "/downloads/Rosa.D/d.mkv", Dest: "/movies/Rosa (1986)/Rosa (1986).mkv", Method: "hardlink", Size: 1}); err != nil {
		t.Fatal(err)
	}
	client.put(hash40("a"), "Rosa.A", download.StateActive, 1)
	if saved, _ := e.st.Replacements(ctx, a.ID); len(saved) != 0 {
		t.Fatalf("saved replacements of A = %v, want none", saved)
	}
	if saved, _ := e.st.Replacements(ctx, b.ID); len(saved) != 0 {
		t.Fatalf("saved replacements of B = %v, want none", saved)
	}
	if g := e.grab(r, b.ID); g.RemovePending {
		t.Fatalf("B = %+v, want no mark", g)
	}

	listPath := fmt.Sprintf("/richieste/%d/release", r.ID)
	page := body(e.get(listPath))
	forms := cancelFormsIn(releaseCell(t, page, oldTitle), listPath, page)
	if len(forms) != 1 || forms[0].values.Get("grab") != fmt.Sprint(a.ID) {
		t.Fatalf("the cell of A = %q, forms %+v: want «Annulla scelta»", releaseCell(t, page, oldTitle), forms)
	}
	if f := cancelFormsIn(releaseCell(t, page, newTitle), listPath, page); len(f) != 0 {
		t.Errorf("B, in the library, has «Annulla scelta»: %+v", f)
	}

	w := e.do(http.MethodPost, forms[0].action, forms[0].values, htmx)
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Annullare questa scelta?", html.EscapeString("«"+newTitle+"»: è già in libreria"))
	action, form := formOf(t, body(w))
	w = e.post(action, form)
	mustStatus(t, w, http.StatusOK)
	if g := e.grab(r, a.ID); g.State != store.GrabReplaced {
		t.Errorf("A = %+v, want replaced", g)
	}
	if g := e.grab(r, b.ID); g.State != store.GrabImported {
		t.Errorf("B = %+v, want it still in the library", g)
	}
	if d := client.deleted(); len(d) != 1 || d[0] != hash40("a")+" true" {
		t.Errorf("deletes = %v, want A's torrent with its files", d)
	}
}

// «Annulla scelta» as the browser does it: the form of the list (htmx), the
// plan (nothing done yet), its confirmation from the markup, the outcome;
// the new choice replaced and its release discarded, the old one back to
// downloading with its torrent started. The plan counts once, and only for
// the cancel.
func TestCancelChoiceFromTheBrowser(t *testing.T) {
	e, client := newCancelEnv(t)
	rp := e.replacing(client)
	listPath := fmt.Sprintf("/richieste/%d/release", rp.r.ID)
	list := body(e.get(listPath))
	forms := cancelFormsIn(releaseCell(t, list, newTitle), listPath, list)
	if len(forms) != 1 {
		t.Fatalf("forms = %+v", forms)
	}

	w := e.do(http.MethodPost, forms[0].action, forms[0].values, htmx)
	mustStatus(t, w, http.StatusOK)
	plan := body(w)
	mustContain(t, w, "Annullare questa scelta?", "Annulla la sostituzione", html.EscapeString("«"+newTitle+"» (in download)"),
		"si toglie con i file (/downloads/Rosa.C)", html.EscapeString("«"+oldTitle+"»: il suo torrent è ancora fra i download e si riprende"), "resta valido per 20 minuti")
	at, _ := url.Parse("http://arr.lan" + listPath)
	if m := baseRe.FindStringSubmatch(list); m != nil {
		at, _ = at.Parse(m[1])
	}
	if u, err := at.Parse(w.Header().Get("HX-Push-Url")); err != nil || u.RequestURI() != listPath+"?episodio=0&stagione=0" {
		t.Errorf("the plan goes in the history at %q", w.Header().Get("HX-Push-Url"))
	}
	if got := confirmButton(t, plan); got != "Annulla scelta" {
		t.Errorf("the button of the confirmation = %q", got)
	}
	if got := linkOfButton(forms[0].action, plan, "Indietro"); got != listPath {
		t.Errorf("«Indietro» of the plan leads to %q, want %q", got, listPath)
	}
	if len(client.deleted()) != 0 || e.grab(rp.r, rp.new.ID).State != store.GrabDownloading {
		t.Fatal("the plan did something")
	}

	action, form := formOf(t, plan)
	// A token of a cancel is no plan of a link.
	mustStatus(t, e.post(fmt.Sprintf("/richieste/%d/collega/conferma", rp.r.ID), form), http.StatusGone)
	w = e.post(action, form)
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Scelta annullata", html.EscapeString("«"+newTitle+"»: sostituzione annullata a mano: torrent tolto con i file."),
		html.EscapeString("«"+oldTitle+"» torna: in download."))
	if got := linkOfButton(action, body(w), "Torna alle release"); got != listPath {
		t.Errorf("«Torna alle release» leads to %q", got)
	}
	nw, old := e.grab(rp.r, rp.new.ID), e.grab(rp.r, rp.old.ID)
	if nw.State != store.GrabReplaced || !strings.HasPrefix(nw.Note, "sostituzione annullata a mano") {
		t.Errorf("new = %+v", nw)
	}
	if old.State != store.GrabDownloading || old.RemovePending {
		t.Errorf("old = %+v", old)
	}
	if d := client.deleted(); len(d) != 1 || d[0] != hash40("c")+" true" {
		t.Errorf("deletes = %v", d)
	}
	if !slices.Contains(client.resumed, hash40("b")) {
		t.Errorf("resumed = %v", client.resumed)
	}
	if disc, _ := e.st.Discarded(context.Background(), rp.r.ID); !disc["grande"] {
		t.Errorf("discarded = %v", disc)
	}

	// Once only.
	mustStatus(t, e.post(action, form), http.StatusGone)
	if len(client.deleted()) != 1 {
		t.Errorf("deletes = %v", client.deleted())
	}

	// The list now: the cancelled one offers «Usa questa» again, the old one
	// says its state.
	list = body(e.get(listPath))
	if f := cancelFormsIn(list, listPath, list); len(f) != 0 {
		t.Errorf("after the cancel the list has %+v", f)
	}
	if !saysInUse(releaseCell(t, list, oldTitle), "in download") {
		t.Errorf("the old one = %q", releaseCell(t, list, oldTitle))
	}
}

// The plan changed between the page and the confirmation (the new choice
// stalled meanwhile): nothing is done, the new plan is shown with the notice,
// and the old token is gone.
func TestCancelChoicePlanChanged(t *testing.T) {
	e, client := newCancelEnv(t)
	rp := e.replacing(client)
	listPath := fmt.Sprintf("/richieste/%d/release", rp.r.ID)
	list := body(e.get(listPath))
	forms := cancelFormsIn(list, listPath, list)
	if len(forms) != 1 {
		t.Fatalf("forms = %+v", forms)
	}
	w := e.post(forms[0].action, forms[0].values)
	mustStatus(t, w, http.StatusOK)
	action, form := formOf(t, body(w))

	if err := e.st.SetGrabState(context.Background(), rp.new.ID, store.GrabStalled); err != nil {
		t.Fatal(err)
	}
	w = e.post(action, form)
	mustStatus(t, w, http.StatusConflict)
	mustContain(t, w, "Nel frattempo qualcosa è cambiato", "Annullare questa scelta?", html.EscapeString("«"+newTitle+"» (bloccato"))
	if len(client.deleted()) != 0 {
		t.Errorf("deletes = %v", client.deleted())
	}
	if nw, old := e.grab(rp.r, rp.new.ID), e.grab(rp.r, rp.old.ID); nw.State != store.GrabStalled || old.State != store.GrabReplaced || !old.RemovePending {
		t.Errorf("new = %+v, old = %+v: want them as they were", nw, old)
	}
	action2, form2 := formOf(t, body(w))
	if form2.Get("piano") == form.Get("piano") {
		t.Error("the same token for the new plan")
	}
	mustStatus(t, e.post(action, form), http.StatusGone)

	// The new plan is carried out.
	mustStatus(t, e.post(action2, form2), http.StatusOK)
	if nw := e.grab(rp.r, rp.new.ID); nw.State != store.GrabReplaced {
		t.Errorf("new = %+v", nw)
	}
}

// A choice that cannot be cancelled (its swap into the library under way, or
// in the library in part) has no button; the form sent all the same is
// refused as a conflict, with its words, and nothing is done.
func TestCancelChoiceRefused(t *testing.T) {
	for _, c := range []struct {
		name string
		make func(e *env, rp replacing)
		want string
	}{
		{"swap", func(e *env, rp replacing) {
			if _, err := e.st.BeginSwap(context.Background(), rp.r.ID, rp.new.ID, nil, nil); err != nil {
				e.t.Fatal(err)
			}
		}, "scambio in corso"},
		{"partial", func(e *env, rp replacing) {
			if err := e.st.SetGrabState(context.Background(), rp.new.ID, store.GrabPartial); err != nil {
				e.t.Fatal(err)
			}
		}, "ha già messo in libreria una parte dei suoi file: non si annulla"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, client := newCancelEnv(t)
			rp := e.replacing(client)
			listPath := fmt.Sprintf("/richieste/%d/release", rp.r.ID)
			list := body(e.get(listPath))
			forms := cancelFormsIn(list, listPath, list)
			if len(forms) != 1 {
				t.Fatalf("forms = %+v", forms)
			}
			c.make(e, rp)
			list = body(e.get(listPath))
			if f := cancelFormsIn(list, listPath, list); len(f) != 0 {
				t.Errorf("refused, the list has %+v", f)
			}
			if cell := releaseCell(t, list, oldTitle); len(formsIn(cell, listPath, list)) != 0 || strings.Contains(cell, "Annulla scelta") ||
				!strings.Contains(cell, html.EscapeString(replacedRefusedText)) {
				t.Errorf("refused, the cell of the old one = %q: want only its state", cell)
			}
			w := e.post(forms[0].action, forms[0].values)
			mustStatus(t, w, http.StatusConflict)
			mustContain(t, w, html.EscapeString(c.want))
			mustNotContain(t, w, "Errore imprevisto", "Annullare questa scelta?")
			if len(client.deleted()) != 0 {
				t.Errorf("deletes = %v", client.deleted())
			}
		})
	}
}

// The two addresses of the cancel answer only at the names of the app (421)
// and only to its own pages (403), as every form; a refused request uses no
// plan.
func TestCancelChoiceRoutesGuarded(t *testing.T) {
	e, client := newCancelEnv(t)
	rp := e.replacing(client)
	listPath := fmt.Sprintf("/richieste/%d/release", rp.r.ID)
	list := body(e.get(listPath))
	forms := cancelFormsIn(list, listPath, list)
	if len(forms) != 1 {
		t.Fatalf("forms = %+v", forms)
	}
	w := e.post(forms[0].action, forms[0].values)
	mustStatus(t, w, http.StatusOK)
	action, form := formOf(t, body(w))

	for _, target := range []string{forms[0].action, action + "?" + form.Encode()} {
		if w := hostReq(e, http.MethodPost, target, "evil.example", map[string]string{"Origin": "http://evil.example"}); w.Code != http.StatusMisdirectedRequest {
			t.Errorf("%s from another host: %d, want 421", target, w.Code)
		}
		if w := hostReq(e, http.MethodPost, target, "arr.lan:8787", map[string]string{"Origin": "http://evil.example"}); w.Code != http.StatusForbidden {
			t.Errorf("%s from another site: %d, want 403", target, w.Code)
		}
	}
	if len(client.deleted()) != 0 || e.grab(rp.r, rp.new.ID).State != store.GrabDownloading {
		t.Fatal("a refused request did something")
	}
	mustStatus(t, e.post(action, form), http.StatusOK)
}

// In production the service that links torrents cancels too
// (*requests.Service): with no Canceller of its own, the interface takes the
// Adopter, and the list has «Annulla scelta».
func TestCancelChoiceByTheAdopter(t *testing.T) {
	client := &cancelClient{torrents: map[string]download.Torrent{}}
	e := newEnvWith(t, func(o *Options) {
		o.Adopter = &requests.Service{Store: o.Store, Torrents: client, SavePath: "/downloads", Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
		o.Canceller = nil
	})
	rp := e.replacing(client)
	listPath := fmt.Sprintf("/richieste/%d/release", rp.r.ID)
	page := body(e.get(listPath))
	if f := cancelFormsIn(releaseCell(t, page, newTitle), listPath, page); len(f) != 1 || f[0].values.Get("grab") != fmt.Sprint(rp.new.ID) {
		t.Fatalf("forms of the new choice = %+v", f)
	}
}

// stuckClient is a downloader that never answers: every reading waits until
// its context is cancelled.
type stuckClient struct{ cancelClient }

func (c *stuckClient) List(ctx context.Context) ([]download.Torrent, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func (c *stuckClient) ListAll(ctx context.Context) ([]download.Torrent, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func (c *stuckClient) Get(ctx context.Context, _ string) (download.Torrent, error) {
	<-ctx.Done()
	return download.Torrent{}, ctx.Err()
}

// The list of the releases reads the downloader to tell which choices can be
// cancelled: one that does not answer costs at most the limit of that
// reading (the context of each call carries it), and the list comes as
// today, without «Annulla scelta» and without an error.
func TestReleasesPageWithADownloaderThatDoesNotAnswer(t *testing.T) {
	limit := cancelProbeLimit
	cancelProbeLimit = 200 * time.Millisecond
	t.Cleanup(func() { cancelProbeLimit = limit })
	client := &stuckClient{cancelClient{torrents: map[string]download.Torrent{}}}
	e := newEnvWith(t, func(o *Options) {
		o.Canceller = &requests.Service{Store: o.Store, Torrents: client, SavePath: "/downloads", Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	})
	rp := e.replacing(&client.cancelClient)
	listPath := fmt.Sprintf("/richieste/%d/release", rp.r.ID)

	done := make(chan *httptest.ResponseRecorder, 1)
	started := time.Now()
	go func() { done <- e.get(listPath) }()
	var w *httptest.ResponseRecorder
	select {
	case w = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the list of the releases waits for a downloader that does not answer")
	}
	if took := time.Since(started); took > 2*time.Second {
		t.Errorf("the list took %v, past the limit of the reading", took)
	}
	mustStatus(t, w, http.StatusOK)
	page := body(w)
	if f := cancelFormsIn(page, listPath, page); len(f) != 0 {
		t.Errorf("«Annulla scelta» without an answer of the downloader: %+v", f)
	}
	mustNotContain(t, w, "Errore imprevisto")
	if !saysInUse(releaseCell(t, page, newTitle), "in download") || rowOrder(page)[0] != oldTitle {
		t.Errorf("the list is not the one of today: %q", rowOrder(page))
	}
}

// The old release of a replacement says where it stays: still downloading
// (its torrent stopped), then, once it is in the library, «in libreria».
func TestOldReleaseRowSaysWhereItStays(t *testing.T) {
	e, client := newCancelEnv(t)
	rp := e.replacing(client)
	listPath := fmt.Sprintf("/richieste/%d/release", rp.r.ID)
	cell := releaseCell(t, body(e.get(listPath)), oldTitle)
	if !strings.Contains(cell, oldWhileDownloadingText) || strings.Contains(cell, "in libreria") {
		t.Errorf("old one downloading: cell = %q, want %q", cell, oldWhileDownloadingText)
	}
	if err := e.st.AddImport(context.Background(), store.Import{RequestID: rp.r.ID, GrabID: rp.old.ID, Source: "/downloads/Rosa.B/b.mkv", Dest: "/movies/Rosa (1986)/Rosa (1986).mkv", Method: "hardlink", Size: 1}); err != nil {
		t.Fatal(err)
	}
	cell = releaseCell(t, body(e.get(listPath)), oldTitle)
	if !strings.Contains(cell, oldInLibraryText) {
		t.Errorf("old one in the library: cell = %q, want %q", cell, oldInLibraryText)
	}
}
