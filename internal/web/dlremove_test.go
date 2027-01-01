package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/view"
)

var planHashRe = regexp.MustCompile(`name="piano" value="([0-9a-f]+)"`)

// planOf shows the plan of a removal and returns its page and its hash.
func planOf(t *testing.T, e *env, hashes ...string) (string, string) {
	t.Helper()
	q := url.Values{"h": hashes}
	w := e.get("/download/elimina?" + q.Encode())
	mustStatus(t, w, http.StatusOK)
	page := body(w)
	m := planHashRe.FindStringSubmatch(page)
	if m == nil {
		return page, ""
	}
	return page, m[1]
}

func confirmRemoval(e *env, plan string, files, below bool, hashes ...string) *httptest.ResponseRecorder {
	form := url.Values{"h": hashes, "piano": {plan}}
	if files {
		form.Set("file", "si")
	}
	if below {
		form.Set("sotto", "si")
	}
	return e.post("/download/elimina", form)
}

// manual is a complete torrent added by hand, at its minimum ratio.
func manual(c byte, name, content string, ratio float64) view.DownloadItem {
	return view.DownloadItem{T: download.Torrent{Hash: hashOf(c), Name: name, Size: 1e9, Progress: 1, State: download.StateActive,
		Role: download.RoleManual, ContentPath: content, Ratio: ratio}}
}

// "Torrent and files": only the files inside the folder of the downloads
// go (download.FilesRemovable), those of a torrent whose content is
// elsewhere (an old backup) stay, and the plan says so before the yes.
func TestRemoveByHandWithFilesOnlyInsideTheFolder(t *testing.T) {
	f := &fakeDownloads{items: []view.DownloadItem{
		manual('a', "Film", "/dl/Film", 1.2),
		manual('b', "vecchio-backup", "/mnt/backup/vecchio-backup", 1.5),
	}}
	e := dlEnv(t, f)
	page, plan := planOf(t, e, hashOf('a'), hashOf('b'))
	if plan == "" || !strings.Contains(page, "file: /dl/Film") || !strings.Contains(page, "i file stanno fuori dalla cartella dei download (/mnt/backup/vecchio-backup): restano in ogni caso") {
		t.Fatalf("plan:\n%s", page)
	}
	w := confirmRemoval(e, plan, true, false, hashOf('a'), hashOf('b'))
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "«Film»: tolto con i file", "«vecchio-backup»: tolto, i file restano")
	if got, want := f.ran(), []string{"rimuovi " + hashOf('a') + " file", "rimuovi " + hashOf('b')}; !slices.Equal(got, want) {
		t.Errorf("removals = %v, want %v", got, want)
	}

	// "Only the torrent": the files stay inside the folder too.
	f.done = nil
	_, plan = planOf(t, e, hashOf('a'))
	confirmRemoval(e, plan, false, false, hashOf('a'))
	if got := f.ran(); !slices.Equal(got, []string{"rimuovi " + hashOf('a')}) {
		t.Errorf("only the torrent: %v", got)
	}
}

// Below the minimum ratio nothing goes without the explicit yes; with it,
// the torrent goes.
func TestRemoveBelowTheMinimumNeedsTheYes(t *testing.T) {
	f := &fakeDownloads{items: []view.DownloadItem{manual('a', "Film", "/dl/Film", 0.3)}}
	e := dlEnv(t, f)
	page, plan := planOf(t, e, hashOf('a'))
	if !strings.Contains(page, "sotto il minimo: rapporto attuale 0,3, minimo 1") || !strings.Contains(page, `name="sotto"`) {
		t.Fatalf("plan without the warning or the check:\n%s", page)
	}
	w := confirmRemoval(e, plan, true, false, hashOf('a'))
	mustStatus(t, w, http.StatusUnprocessableEntity)
	mustContain(t, w, "sotto il minimo di rapporto: per toglierli lo stesso spunta la conferma")
	if got := f.ran(); len(got) != 0 {
		t.Fatalf("removed without the yes: %v", got)
	}
	w = confirmRemoval(e, plan, true, true, hashOf('a'))
	mustStatus(t, w, http.StatusOK)
	if got := f.ran(); !slices.Equal(got, []string{"rimuovi " + hashOf('a') + " file"}) {
		t.Errorf("with the yes: %v", got)
	}
}

// A plan that changed between the page and the yes (here the torrent fell
// below the minimum, and in another case its files went outside the folder)
// does nothing: a 409 with the plan of now, as ErrDeleteChanged.
func TestRemovePlanChangedDoesNothing(t *testing.T) {
	for name, change := range map[string]func(*view.DownloadItem){
		"below the minimum":       func(it *view.DownloadItem) { it.T.Ratio = 0.2 },
		"files out of the folder": func(it *view.DownloadItem) { it.T.ContentPath = "/elsewhere/Film" },
		"now of a request":        func(it *view.DownloadItem) { it.T.Role, it.RequestID = download.RoleManaged, 7 },
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeDownloads{items: []view.DownloadItem{manual('a', "Film", "/dl/Film", 1.2)}}
			e := dlEnv(t, f)
			_, plan := planOf(t, e, hashOf('a'))
			f.mu.Lock()
			change(&f.items[0])
			f.mu.Unlock()
			w := confirmRemoval(e, plan, true, true, hashOf('a'))
			mustStatus(t, w, http.StatusConflict)
			mustContain(t, w, "Nel frattempo qualcosa è cambiato: niente è stato tolto. Ecco il piano di adesso.")
			if got := f.ran(); len(got) != 0 {
				t.Errorf("removed with a plan changed: %v", got)
			}
			if m := planHashRe.FindStringSubmatch(body(w)); m != nil && m[1] == plan {
				t.Error("the new page carries the old plan")
			}
		})
	}
}

// A torrent of a request is never removed from here: the plan sends to the
// deletion of its request, and a confirmation with it removes nothing.
func TestRemoveNeverATorrentOfARequest(t *testing.T) {
	f := &fakeDownloads{items: []view.DownloadItem{
		{T: download.Torrent{Hash: hashOf('a'), Name: "Rosa", Progress: 1, State: download.StateActive, Role: download.RoleManaged, ContentPath: "/dl/Rosa"},
			RequestID: 7, RequestTitle: "Il nome della rosa (1986)"},
	}}
	e := dlEnv(t, f)
	page, plan := planOf(t, e, hashOf('a'))
	if !strings.Contains(page, `href="richieste/7/elimina?ritorno=download%2felimina%3fh%3d`+hashOf('a')+`"`) || !strings.Contains(page, "Non si tolgono da qui") || plan != "" {
		t.Fatalf("plan of a torrent of a request:\n%s", page)
	}
	// A form made by hand with the hash: nothing goes.
	full := view.BuildRemovePlan(view.RemoveInput{Hashes: []string{hashOf('a')}, Items: f.items, SaveRoot: "/dl", MinRatio: 1})
	w := confirmRemoval(e, full.Hash, true, true, hashOf('a'))
	mustStatus(t, w, http.StatusOK)
	if got := f.ran(); len(got) != 0 {
		t.Errorf("a torrent of a request removed from the Download section: %v", got)
	}
}

// A retiring torrent goes at once, by force, its files decided by
// FilesRemovable whatever the choice of the form; files another torrent
// has too always stay, and the plan names it.
func TestRemoveRetiring(t *testing.T) {
	retiring := func(c byte, name, content string) view.DownloadItem {
		return view.DownloadItem{T: download.Torrent{Hash: hashOf(c), Name: name, Progress: 1, State: download.StateActive, Role: download.RoleRetiring, ContentPath: content, Ratio: 0.4}}
	}
	f := &fakeDownloads{items: []view.DownloadItem{
		retiring('a', "Solo", "/dl/Solo"),
		retiring('b', "Fuori", "/mnt/backup/Fuori"),
		retiring('c', "Doppio", "/dl/Doppio"),
		manual('d', "Doppio bis", "/dl/Doppio", 2), // the same files, kept
		retiring('e', "Contenitore", "/dl/Raccolta"),
		manual('f', "Un film della raccolta", "/dl/Raccolta/Film", 2), // inside the other
	}}
	e := dlEnv(t, f)
	page, plan := planOf(t, e, hashOf('a'), hashOf('b'), hashOf('c'), hashOf('e'))
	for _, want := range []string{"si toglie subito, con i file: /dl/Solo", "i file stanno fuori dalla cartella dei download (/mnt/backup/Fuori) e restano",
		"i file restano: li usa anche «Doppio bis» (/dl/Doppio)", "i file restano: li usa anche «Un film della raccolta» (/dl/Raccolta)"} {
		if !strings.Contains(page, want) {
			t.Errorf("plan lacks %q:\n%s", want, page)
		}
	}
	if strings.Contains(page, `name="sotto"`) {
		t.Error("a retiring torrent asks the yes of the minimum: it is removed by force")
	}
	w := confirmRemoval(e, plan, false, false, hashOf('a'), hashOf('b'), hashOf('c'), hashOf('e'))
	mustStatus(t, w, http.StatusOK)
	want := []string{"rimuovi " + hashOf('a') + " file", "rimuovi " + hashOf('b'), "rimuovi " + hashOf('c'), "rimuovi " + hashOf('e')}
	if got := f.ran(); !slices.Equal(got, want) {
		t.Errorf("removals = %v, want %v", got, want)
	}

	// The same files by hand too: neither takes them.
	f.done = nil
	_, plan = planOf(t, e, hashOf('d'))
	confirmRemoval(e, plan, true, false, hashOf('d'))
	if got := f.ran(); !slices.Equal(got, []string{"rimuovi " + hashOf('d')}) {
		t.Errorf("a torrent by hand whose files another has: %v", got)
	}
}

// The posts of the Download section go through the guard of the app: an
// Origin of another site, or a browser that says cross-site without one, is
// a 403 and nothing runs; a request with neither (not a browser form) is
// let in, as everywhere in the app.
func TestDownloadPostsBehindTheGuard(t *testing.T) {
	f := &fakeDownloads{items: []view.DownloadItem{manual('a', "Film", "/dl/Film", 1.2)}}
	e := dlEnv(t, f)
	_, plan := planOf(t, e, hashOf('a'))
	posts := []struct {
		path string
		form url.Values
	}{
		{"/download/elimina", url.Values{"h": {hashOf('a')}, "piano": {plan}, "file": {"si"}}},
		{"/download/azione", url.Values{"h": {hashOf('a')}, "azione": {"pausa"}}},
		{"/download/aggiungi", url.Values{"link": {"magnet:?xt=urn:btih:" + hashOf('e')}}},
	}
	for _, p := range posts {
		for name, header := range map[string]map[string]string{
			"another site":            {"Origin": "http://evil.example"},
			"cross-site, no Origin":   {"Origin": "", "Sec-Fetch-Site": "cross-site"},
			"the app on another port": {"Origin": "http://arr.lan:9999"},
		} {
			w := e.do(http.MethodPost, p.path, p.form, header)
			if w.Code != http.StatusForbidden {
				t.Errorf("%s from %s = %d, want 403", p.path, name, w.Code)
			}
		}
	}
	if got := f.ran(); len(got) != 0 {
		t.Fatalf("something ran behind the guard: %v", got)
	}
	// Neither Origin nor Sec-Fetch-Site: not a browser form, let in.
	w := e.do(http.MethodPost, "/download/azione", url.Values{"h": {hashOf('a')}, "azione": {"pausa"}}, map[string]string{"Origin": ""})
	mustStatus(t, w, http.StatusOK)
	if got := f.ran(); !slices.Equal(got, []string{"pausa " + hashOf('a')}) {
		t.Errorf("without Origin: %v", got)
	}
}

// A torrent whose path is the folder of the downloads itself (with
// qBittorrent: several files added with no folder of their own): its files
// cannot be told from those of every other torrent, so none is taken, even
// with «torrent e file», and the plan says so. The folder never goes.
func TestRemoveATorrentAtTheFolderItself(t *testing.T) {
	f := &fakeDownloads{items: []view.DownloadItem{manual('a', "Sparsi", "/dl", 1.2), manual('b', "Film", "/dl/Film", 1.2)}}
	e := dlEnv(t, f)
	page, plan := planOf(t, e, hashOf('a'))
	if !strings.Contains(page, "il percorso è la cartella dei download stessa (/dl): i suoi file non si distinguono da quelli degli altri, quindi nessun file viene tolto: restano in ogni caso") {
		t.Fatalf("plan:\n%s", page)
	}
	confirmRemoval(e, plan, true, false, hashOf('a'))
	if got := f.ran(); !slices.Equal(got, []string{"rimuovi " + hashOf('a')}) {
		t.Errorf("removals = %v, want the torrent only, no files", got)
	}
	// The torrent at the folder does not hold the files of the others.
	f.done = nil
	_, plan = planOf(t, e, hashOf('b'))
	confirmRemoval(e, plan, true, false, hashOf('b'))
	if got := f.ran(); !slices.Equal(got, []string{"rimuovi " + hashOf('b') + " file"}) {
		t.Errorf("removals of another = %v, want it with its files", got)
	}
}
