package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/view"
)

// What the page does is read from the page itself: the buttons and their
// actions from the markup the server renders, the address, the type and the
// fields of the requests from downloads.js. A change to one that the
// other does not follow fails here, as it would in the browser.

// scriptActions is how downloads.js sends an action and an elimination.
type scriptActions struct {
	actionURL   string // POSTed to, relative to the <base> of the page
	contentType string
	actionField string // the name of the action
	hashField   string // the name of each hash, repeated
	removeURL   string // navigated to with the hashes, for "Elimina…"
	removeField string
}

func readScript(t *testing.T) scriptActions {
	t.Helper()
	src, err := os.ReadFile("static/downloads.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(src)
	find := func(what, re string) []string {
		t.Helper()
		m := regexp.MustCompile(re).FindStringSubmatch(js)
		if m == nil {
			t.Fatalf("downloads.js: %s not found (%s)", what, re)
		}
		return m
	}
	var s scriptActions
	find("the body of an action", `var body = new URLSearchParams\(\);`)
	// fetch with a URLSearchParams body sends this type (the Fetch
	// standard), charset included.
	s.contentType = "application/x-www-form-urlencoded;charset=UTF-8"
	s.actionURL = find("the post of an action", `withTimeout\("([^"]+)", \{ method: "POST", body: body \}\)`)[1]
	s.actionField = find("the field of the action", `body\.set\("([a-z]+)", action\)`)[1]
	s.hashField = find("the field of a hash", `body\.append\("([a-z]+)", h\)`)[1]
	if run := find("the action of a button of the panel", `act\(one\.dataset\.([a-zA-Z]+),`)[1]; run != "run" {
		t.Fatalf("the panel reads data-%s, the test data-run", run)
	}
	m := find("the elimination", `q\.append\("([a-z]+)", h\); \}\);\s*location\.href = "([^"?]+)\?" \+ q\.toString\(\)`)
	s.removeField, s.removeURL = m[1], m[2]
	return s
}

// browserPage is a page as the browser has it: its address and its <base>.
type browserPage struct {
	url  *url.URL
	body string
}

var baseRe = regexp.MustCompile(`<base href="([^"]*)">`)

func openPage(t *testing.T, e *env, path string, header map[string]string) browserPage {
	t.Helper()
	w := e.do(http.MethodGet, path, nil, header)
	mustStatus(t, w, http.StatusOK)
	u, _ := url.Parse("http://arr.lan:8787" + path)
	return browserPage{url: u, body: body(w)}
}

// resolve is the address a relative link of the page leads to, through its
// <base> when it has one (a fragment of htmx has none: the page it is in
// gives it).
func (p browserPage) resolve(t *testing.T, ref string, base *url.URL) *url.URL {
	t.Helper()
	if base == nil {
		base = p.url
		if m := baseRe.FindStringSubmatch(p.body); m != nil {
			b, err := p.url.Parse(m[1])
			if err != nil {
				t.Fatal(err)
			}
			base = b
		}
	}
	u, err := base.Parse(ref)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func (p browserPage) base(t *testing.T) *url.URL { return p.resolve(t, "./", nil) }

// post sends what fetch sends: the body as the script makes it, its type,
// the Origin of the page and a same-origin fetch.
func (s scriptActions) post(t *testing.T, e *env, to *url.URL, action string, hashes []string) (int, []string) {
	t.Helper()
	body := s.actionField + "=" + url.QueryEscape(action)
	for _, h := range hashes {
		body += "&" + s.hashField + "=" + url.QueryEscape(h)
	}
	r := httptest.NewRequest(http.MethodPost, to.RequestURI(), strings.NewReader(body))
	r.Host = to.Host
	r.Header.Set("Content-Type", s.contentType)
	r.Header.Set("Origin", "http://"+to.Host)
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	r.Header.Set("Sec-Fetch-Mode", "cors")
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	var res struct {
		Done   int      `json:"done"`
		Errors []string `json:"errors"`
	}
	json.Unmarshal(w.Body.Bytes(), &res)
	if w.Code == http.StatusOK && res.Done != len(hashes) {
		t.Errorf("%s on %d torrents: done %d, errors %v", action, len(hashes), res.Done, res.Errors)
	}
	return w.Code, res.Errors
}

var (
	barActRe   = regexp.MustCompile(`data-act="([a-z]+)"`)
	rowRe      = regexp.MustCompile(`<tr data-h="([0-9a-f]{40})" data-acts="([a-z ]*)"`)
	panelActRe = regexp.MustCompile(`<div class="dlpanelacts" data-h="([0-9a-f]{40})">`)
	oneRe      = regexp.MustCompile(`data-run="([a-z]+)"`)
	removeRe   = regexp.MustCompile(`<a class="btn small danger-outline" href="([^"]+)">Elimina…</a>`)
	forceRe    = regexp.MustCompile(`<a class="btn small danger-outline" href="([^"]+)">Rimuovi subito…</a>`)
)

func browserTorrents() []view.DownloadItem {
	return []view.DownloadItem{
		{T: download.Torrent{Hash: hashOf('a'), Name: "Scarica", Size: 1e9, Progress: .4, State: download.StateActive, Role: download.RoleManual, ContentPath: "/dl/Scarica"}},
		{T: download.Torrent{Hash: hashOf('b'), Name: "Ferma", Size: 1e9, Progress: .4, State: download.StatePaused, Role: download.RoleManual, ContentPath: "/dl/Ferma"}},
		{T: download.Torrent{Hash: hashOf('c'), Name: "Mancante", Size: 1e9, Progress: 1, State: download.StateError, Detail: "missing files", Role: download.RoleManual, ContentPath: "/dl/Mancante"}},
		{T: download.Torrent{Hash: hashOf('d'), Name: "Vecchio", Size: 1e9, Progress: 1, State: download.StateActive, Role: download.RoleRetiring, ContentPath: "/dl/Vecchio", Ratio: .3}},
	}
}

// Every action of the bar, as the browser sends it: the buttons of the
// page, the rows whose actions have it, the request of the script.
func TestBrowserActionsFromTheBar(t *testing.T) {
	s := readScript(t)
	f := &fakeDownloads{items: browserTorrents()}
	e := dlEnv(t, f)
	page := openPage(t, e, "/download", nil)
	bar := page.body[strings.Index(page.body, `id="dl-actions"`):]
	bar = bar[:strings.Index(bar, "</div>")]
	var acts []string
	for _, m := range barActRe.FindAllStringSubmatch(bar, -1) {
		acts = append(acts, m[1])
	}
	if want := []string{"pausa", "riprendi", "ricontrolla", "riscarica", "elimina"}; !slices.Equal(acts, want) {
		t.Fatalf("buttons of the bar = %v, want %v", acts, want)
	}
	rows := rowRe.FindAllStringSubmatch(page.body, -1)
	if len(rows) != 4 {
		t.Fatalf("rows of the page: %d, want 4", len(rows))
	}
	for _, act := range acts {
		var hashes []string
		for _, r := range rows {
			if act == "elimina" || slices.Contains(strings.Fields(r[2]), act) {
				hashes = append(hashes, r[1])
			}
		}
		if len(hashes) == 0 {
			t.Errorf("no row takes %q: the test does not reach it", act)
			continue
		}
		if act == "elimina" {
			q := url.Values{s.removeField: hashes}
			to := page.resolve(t, s.removeURL+"?"+q.Encode(), nil)
			w := e.get(to.RequestURI())
			mustStatus(t, w, http.StatusOK)
			mustContain(t, w, "Scarica", "Ferma", "Mancante", "Vecchio")
			continue
		}
		f.done = nil
		code, errs := s.post(t, e, page.resolve(t, s.actionURL, nil), act, hashes)
		if code != http.StatusOK || len(errs) > 0 {
			t.Errorf("%s from the bar: %d %v", act, code, errs)
		}
		var want []string
		for _, h := range hashes {
			want = append(want, act+" "+h)
		}
		if got := f.ran(); !slices.Equal(got, want) {
			t.Errorf("%s from the bar ran %v, want %v", act, got, want)
		}
	}
}

// Every action of the panel, as the browser sends it: in the panel under the
// table (a fragment of htmx, the address through the <base> of the list) and
// in the page of a torrent on a phone; "Elimina…" by its link, "Rimuovi
// subito…" of a retiring torrent by its link, then the form of its plan.
func TestBrowserActionsFromThePanel(t *testing.T) {
	s := readScript(t)
	f := &fakeDownloads{items: browserTorrents()}
	e := dlEnv(t, f)
	list := openPage(t, e, "/download", nil)
	seen := map[string]bool{}
	for _, it := range browserTorrents() {
		h := it.T.Hash
		for _, where := range []string{"panel", "phone page"} {
			var p browserPage
			var base *url.URL
			if where == "panel" {
				p = openPage(t, e, "/download/t/"+h, htmx)
				base = list.base(t) // the fragment is in the page of the list
			} else {
				p = openPage(t, e, "/download/t/"+h, nil)
			}
			m := panelActRe.FindStringSubmatch(p.body)
			if m == nil || m[1] != h {
				t.Fatalf("%s of %s: no actions for it:\n%s", where, it.T.Name, p.body)
			}
			acts := p.body[strings.Index(p.body, m[0]):]
			acts = acts[:strings.Index(acts, "</div>")]
			for _, one := range oneRe.FindAllStringSubmatch(acts, -1) {
				seen[one[1]] = true
				f.done = nil
				code, errs := s.post(t, e, p.resolve(t, s.actionURL, base), one[1], []string{h})
				if code != http.StatusOK || len(errs) > 0 {
					t.Errorf("%s of %s: %s: %d %v", where, it.T.Name, one[1], code, errs)
				}
				if got := f.ran(); !slices.Equal(got, []string{one[1] + " " + h}) {
					t.Errorf("%s of %s: %s ran %v", where, it.T.Name, one[1], got)
				}
			}
			if it.T.Role == download.RoleRetiring {
				fm := forceRe.FindStringSubmatch(acts)
				if fm == nil {
					t.Fatalf("%s of %s: no «Rimuovi subito…»", where, it.T.Name)
				}
				f.done = nil
				plan := e.get(p.resolve(t, fm[1], base).RequestURI())
				mustStatus(t, plan, http.StatusOK)
				mustContain(t, plan, "Rimozione forzata", it.T.Name)
				if got := f.ran(); len(got) != 0 {
					t.Errorf("%s: «Rimuovi subito…» ran %v before its confirmation", where, got)
				}
				w := press(t, e, body(plan), "Elimina")
				mustStatus(t, w, http.StatusOK)
				if got := f.ran(); !slices.Equal(got, []string{"rimuovi " + h + " file"}) {
					t.Errorf("%s: «Rimuovi subito…» confirmed ran %v", where, got)
				}
				continue
			}
			rm := removeRe.FindStringSubmatch(acts)
			if rm == nil {
				t.Fatalf("%s of %s: no «Elimina…»", where, it.T.Name)
			}
			to := p.resolve(t, strings.ReplaceAll(rm[1], "&amp;", "&"), base)
			w := e.get(to.RequestURI())
			mustStatus(t, w, http.StatusOK)
			mustContain(t, w, it.T.Name)
		}
	}
	for _, act := range []string{"pausa", "riprendi", "ricontrolla", "riscarica"} {
		if !seen[act] {
			t.Errorf("no panel had %q: the test does not reach it", act)
		}
	}
}

// html/template takes an attribute data-on… for a handler of JavaScript (it
// drops data- and sees on…), and writes a value given to it as a string of
// JavaScript, quotes included: data-one="{{.}}" gave "pausa" with its
// quotes, an action the server did not know. No template has one.
func TestNoTemplateAttributeLooksLikeAHandler(t *testing.T) {
	re := regexp.MustCompile(`\sdata-on[a-zA-Z0-9_-]*=`)
	files, err := os.ReadDir("templates")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		b, err := os.ReadFile("templates/" + f.Name())
		if err != nil {
			t.Fatal(err)
		}
		if m := re.FindString(string(b)); m != "" {
			t.Errorf("%s has %q: html/template treats it as a JavaScript handler", f.Name(), strings.TrimSpace(m))
		}
	}
}
