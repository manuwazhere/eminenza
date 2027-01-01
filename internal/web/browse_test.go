package web

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/scoring"
)

// browseGroup is what one indexer gives the free search.
type browseGroup struct {
	st   indexer.Status
	rels []indexer.Release
}

// fakeBrowser is the free search of the tests: it hands over its groups one
// after the other, each when its gate is opened; before the first it may say
// it waits for its turn.
type fakeBrowser struct {
	profile *scoring.Profile
	groups  []browseGroup
	gates   []chan struct{} // gates[i] lets group i go; the last lets the search end
	until   time.Time       // told as the end of the wait for the turn, when set
	// delay holds every search for a while before it gives anything, so that the
	// page that starts it is answered while it is running (it has the polling of
	// the results in it, as in the browser) and not after it is over. 20 ms by
	// default; set before the first search. After it the search also waits for the
	// requests env.do is answering: on a loaded machine a page takes longer than
	// any delay, and it came out with no polling in it.
	delay time.Duration
	err   error

	// Fetch: what it gives (a .torrent by default), why it fails, and the
	// releases it was asked for.
	payload  func(indexer.Release) indexer.Payload
	fetchErr error
	fetched  []indexer.Release

	mu    sync.Mutex
	texts []string
}

func newFakeBrowser(t *testing.T, groups ...browseGroup) *fakeBrowser {
	t.Helper()
	p, err := scoring.Load("", 1)
	if err != nil {
		t.Fatal(err)
	}
	b := &fakeBrowser{profile: p, groups: groups, delay: 20 * time.Millisecond}
	for range len(groups) + 1 {
		b.gates = append(b.gates, make(chan struct{}))
	}
	return b
}

func (b *fakeBrowser) open(i int) { close(b.gates[i]) }
func (b *fakeBrowser) openAll() {
	for i := range b.gates {
		select {
		case <-b.gates[i]:
		default:
			close(b.gates[i])
		}
	}
}

func (b *fakeBrowser) BrowseTorrents(ctx context.Context, text string, _ *requests.Burst, each func([]indexer.Release, indexer.Status), onWait func(time.Time)) ([]indexer.Status, error) {
	b.mu.Lock()
	b.texts = append(b.texts, text)
	until := b.until
	b.mu.Unlock()
	if b.delay > 0 {
		select {
		case <-time.After(b.delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		for end := time.Now().Add(5 * time.Second); answering.Load() > 0 && time.Now().Before(end); {
			select {
			case <-time.After(time.Millisecond):
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
	}
	if !until.IsZero() && onWait != nil {
		onWait(until)
	}
	var sts []indexer.Status
	for i, g := range b.groups {
		select {
		case <-b.gates[i]:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		if b.err != nil {
			return nil, b.err
		}
		each(g.rels, g.st)
		sts = append(sts, g.st)
	}
	select {
	case <-b.gates[len(b.groups)]:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if b.err != nil {
		return nil, b.err
	}
	return sts, nil
}

func (b *fakeBrowser) Annotate(rel indexer.Release, original string, italian []string) requests.BrowseRow {
	return requests.AnnotateOriginal(rel, b.profile, original, italian)
}

func (b *fakeBrowser) Fetch(ctx context.Context, rel indexer.Release) (indexer.Payload, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.fetched = append(b.fetched, rel)
	if b.fetchErr != nil {
		return indexer.Payload{}, b.fetchErr
	}
	if b.payload != nil {
		return b.payload(rel), nil
	}
	return indexer.Payload{Torrent: []byte("d4:infoe")}, nil
}

func (b *fakeBrowser) searched() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.texts)
}

// cell is the text and the title of a cell of a row, by the name of its column.
func cell(row, key string) (text, title string, found bool) {
	m := regexp.MustCompile(`<td class="c-` + key + `[^"]*"(?: title="([^"]*)")?>([^<]*)</td>`).FindStringSubmatch(row)
	if m == nil {
		return "", "", false
	}
	return m[2], m[1], true
}

func okStatus(name string) indexer.Status { return indexer.Status{Indexer: name, Planned: 1, Done: 1} }

func intp(n int) *int { return &n }

func browseEnv(t *testing.T, b *fakeBrowser) *env {
	t.Helper()
	return newEnvWith(t, func(o *Options) { o.TorrentBrowser = b })
}

var (
	pollRe    = regexp.MustCompile(`id="trovati" hx-get="([^"]*)"`)
	titleRe   = regexp.MustCompile(`<span class="reltitle">([^<]*)</span>`)
	rowRe2    = regexp.MustCompile(`(?s)<tr class="ctrow[^"]*">.*?</tr>`)
	headRe    = regexp.MustCompile(`<a href="([^"]*)" data-sort="([a-z]+)">`)
	filterRe  = regexp.MustCompile(`<a class="chip" href="([^"]*)"[^>]*>([A-Za-z]+) <span class="count">(\d+)</span>`)
	colHeadRe = regexp.MustCompile(`<th scope="col" class="c-([a-z]+)`)
)

// pollOf is the address the part with the results asks for itself at, read
// from the markup.
func pollOf(t *testing.T, p browserPage) string {
	t.Helper()
	m := pollRe.FindStringSubmatch(p.body)
	if m == nil {
		t.Fatalf("no hx-get in the page:\n%s", p.body)
	}
	return html.UnescapeString(m[1])
}

// getRef follows an address of the markup as the browser does.
func getRef(t *testing.T, e *env, p browserPage, ref string, header map[string]string) *browserPageResult {
	t.Helper()
	u := p.resolve(t, html.UnescapeString(ref), p.base(t))
	w := e.do(http.MethodGet, u.RequestURI(), nil, header)
	return &browserPageResult{w: w, page: browserPage{url: u, body: body(w)}}
}

type browserPageResult struct {
	w    *httptest.ResponseRecorder
	page browserPage
}

func relTitles(body string) []string {
	var out []string
	for _, m := range titleRe.FindAllStringSubmatch(body, -1) {
		out = append(out, html.UnescapeString(m[1]))
	}
	return out
}

// settle asks for the results as the page does until the search is over, and
// returns the last answer.
func settle(t *testing.T, e *env, p browserPage, poll string) browserPage {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		r := getRef(t, e, p, poll, map[string]string{"HX-Request": "true"})
		if !strings.Contains(r.page.body, "hx-trigger") {
			// The part of the page in the page it belongs to: its links
			// are those of the page.
			return browserPage{url: p.base(t), body: r.page.body}
		}
		if time.Now().After(deadline) {
			t.Fatalf("the search did not end:\n%s", r.page.body)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func eventually(t *testing.T, what string, f func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !f() {
		if time.Now().After(deadline) {
			t.Fatalf("never: %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func browseRel(ix, title string, seeders int, age time.Duration, now time.Time, cats ...int) indexer.Release {
	return indexer.Release{Indexer: ix, Title: title, GUID: ix + "/" + title, Seeders: seeders, Size: 2_100_000_000,
		Published: now.Add(-age), Categories: cats}
}

// The page is a field and a button that send q by GET; nothing is searched
// until a text is sent, and sending it by the form of the markup starts the
// search.
func TestBrowsePageFormSearchesWhenSent(t *testing.T) {
	b := newFakeBrowser(t, browseGroup{okStatus("alpha"), nil})
	e := browseEnv(t, b)
	pg := openPage(t, e, "/cerca-torrent", nil)
	form := regexp.MustCompile(`<form class="ctform" action="([^"]*)" method="get"`).FindStringSubmatch(pg.body)
	field := regexp.MustCompile(`<input id="ct-q" class="ctq" type="search" name="([^"]*)"`).FindStringSubmatch(pg.body)
	if form == nil || field == nil || !strings.Contains(pg.body, `type="submit">Cerca</button>`) {
		t.Fatalf("no form with a field and «Cerca»:\n%s", pg.body)
	}
	if len(b.searched()) != 0 || strings.Contains(pg.body, `id="trovati"`) {
		t.Fatal("the page searched with no text")
	}
	b.openAll()
	r := getRef(t, e, pg, form[1]+"?"+url.Values{field[1]: {"  heat 1995 "}}.Encode(), nil)
	if r.page.url.Path != "/cerca-torrent" {
		t.Fatalf("the form leads to %s", r.page.url)
	}
	eventually(t, "the search of the text", func() bool { return slices.Equal(b.searched(), []string{"heat 1995"}) })
	if !strings.Contains(r.page.body, `value="heat 1995"`) || !strings.Contains(r.page.body, `id="trovati"`) {
		t.Errorf("the page after the search lacks the field filled or the results:\n%s", r.page.body)
	}
}

// Without the free search (no Prowlarr) there is no page, no part of it and
// no entry in the menu; with it the entry is between «Lista» and «Download».
func TestBrowseMenuEntryAndRoutes(t *testing.T) {
	plain := newEnv(t)
	for _, path := range []string{"/cerca-torrent", "/cerca-torrent?q=x", "/cerca-torrent/risultati?lavoro=abc"} {
		mustStatus(t, plain.get(path), http.StatusNotFound)
	}
	home := body(plain.get("/"))
	if strings.Contains(home, "Cerca torrent") || strings.Contains(home, "cerca-torrent") {
		t.Error("the menu has «Cerca torrent» without the free search")
	}

	e := browseEnv(t, newFakeBrowser(t))
	home = body(e.get("/"))
	lista, entry, dl := strings.Index(home, `<a href="lista"`), strings.Index(home, `<a href="cerca-torrent">Cerca torrent</a>`), strings.Index(home, `<a href="download"`)
	if lista < 0 || entry < 0 || dl < 0 || !(lista < entry && entry < dl) {
		t.Errorf("«Cerca torrent» is not between «Lista» and «Download» (%d %d %d)", lista, entry, dl)
	}
	pg := body(e.get("/cerca-torrent"))
	if !strings.Contains(pg, `<a href="cerca-torrent" aria-current="page">Cerca torrent</a>`) {
		t.Error("the entry is not marked on its page")
	}
}

// The order is points, then seeders, then age with the newest first: of two
// releases with the same points the one with more seeders is above.
func TestBrowseDefaultOrder(t *testing.T) {
	e0 := time.Now()
	b := newFakeBrowser(t, browseGroup{okStatus("alpha"), []indexer.Release{
		browseRel("alpha", "Heat.1995.1080p.ITA-A", 5, 24*time.Hour, e0),
		browseRel("alpha", "Heat.1995.1080p.ENG-C", 500, 24*time.Hour, e0),
		browseRel("alpha", "Heat.1995.720p.ITA-B", 50, 24*time.Hour, e0),
		browseRel("alpha", "Heat.1995.2160p.ITA-D", 50, 72*time.Hour, e0),
		browseRel("alpha", "Heat.1995.2160p.ITA-E", 50, 2*time.Hour, e0),
	}})
	e := browseEnv(t, b)
	e.now = e0
	pg := openPage(t, e, "/cerca-torrent?q=heat", nil)
	poll := pollOf(t, pg)
	b.openAll()
	done := settle(t, e, pg, poll)
	want := []string{"Heat.1995.2160p.ITA-E", "Heat.1995.720p.ITA-B", "Heat.1995.2160p.ITA-D", "Heat.1995.1080p.ITA-A", "Heat.1995.1080p.ENG-C"}
	if got := relTitles(done.body); !slices.Equal(got, want) {
		t.Errorf("order\n%v\nwant\n%v", got, want)
	}
}

// The headings sort what is there, by the links of the markup, without
// searching again; the link of the column in use turns the order round.
func TestBrowseSortLinksOfTheMarkupDoNotSearchAgain(t *testing.T) {
	e0 := time.Now()
	b := newFakeBrowser(t, browseGroup{okStatus("alpha"), []indexer.Release{
		func() indexer.Release {
			r := browseRel("alpha", "Heat ITA 1", 5, time.Hour, e0)
			r.Size = 3_000_000_000
			return r
		}(),
		func() indexer.Release {
			r := browseRel("alpha", "Heat ITA 2", 50, 2*time.Hour, e0)
			r.Size = 1_000_000_000
			return r
		}(),
		func() indexer.Release {
			r := browseRel("alpha", "Heat ITA 3", 500, 3*time.Hour, e0)
			r.Size = 2_000_000_000
			return r
		}(),
	}})
	e := browseEnv(t, b)
	e.now = e0
	pg := openPage(t, e, "/cerca-torrent?q=heat", nil)
	poll := pollOf(t, pg)
	b.openAll()
	done := settle(t, e, pg, poll)
	heads := map[string]string{}
	for _, m := range headRe.FindAllStringSubmatch(done.body, -1) {
		heads[m[2]] = m[1]
	}
	for _, key := range []string{"nome", "punti", "seeder", "dim", "eta"} {
		if heads[key] == "" {
			t.Fatalf("no sort link for %q in %v", key, heads)
		}
	}
	if !strings.Contains(heads["seeder"], "lavoro=") {
		t.Errorf("the sort link has no search to sort: %s", heads["seeder"])
	}
	order := func(ref string) []string {
		r := getRef(t, e, done, ref, nil)
		if r.page.body == "" || !strings.Contains(r.page.body, "<h1>Cerca torrent</h1>") {
			t.Fatalf("a sort link does not lead to the page: %s", r.page.body)
		}
		return relTitles(r.page.body)
	}
	if got := order(heads["seeder"]); !slices.Equal(got, []string{"Heat ITA 3", "Heat ITA 2", "Heat ITA 1"}) {
		t.Errorf("by seeders = %v", got)
	}
	r := getRef(t, e, done, heads["seeder"], nil)
	again := map[string]string{}
	for _, m := range headRe.FindAllStringSubmatch(r.page.body, -1) {
		again[m[2]] = m[1]
	}
	if !strings.Contains(r.page.body, `aria-sort="descending"`) || !strings.Contains(again["seeder"], "verso=su") {
		t.Errorf("the column in use does not say descending and lead to ascending: %s", again["seeder"])
	}
	if got := order(again["seeder"]); !slices.Equal(got, []string{"Heat ITA 1", "Heat ITA 2", "Heat ITA 3"}) {
		t.Errorf("by seeders, ascending = %v", got)
	}
	if got := order(heads["dim"]); !slices.Equal(got, []string{"Heat ITA 1", "Heat ITA 3", "Heat ITA 2"}) {
		t.Errorf("by size = %v", got)
	}
	if got := order(heads["eta"]); !slices.Equal(got, []string{"Heat ITA 1", "Heat ITA 2", "Heat ITA 3"}) {
		t.Errorf("by age = %v (the newest first)", got)
	}
	if got := order(heads["nome"]); !slices.Equal(got, []string{"Heat ITA 1", "Heat ITA 2", "Heat ITA 3"}) {
		t.Errorf("by name = %v", got)
	}
	if n := len(b.searched()); n != 1 {
		t.Errorf("%d searches, sorting must not search again", n)
	}
}

// Film is the Torznab 2000s, Serie the 5000s, Tutto everything; the counts are
// those of the whole search. What has no category is where its name says
// (message 606, 1; before it was only in Tutto).
func TestBrowseCategoryFilter(t *testing.T) {
	e0 := time.Now()
	b := newFakeBrowser(t, browseGroup{okStatus("alpha"), []indexer.Release{
		browseRel("alpha", "Movie ITA", 9, time.Hour, e0, 2000, 2040),
		browseRel("alpha", "Movie 2 ITA", 8, time.Hour, e0, 100001, 2045),
		browseRel("alpha", "Show ITA", 7, time.Hour, e0, 5000),
		browseRel("alpha", "Other ITA", 6, time.Hour, e0, 3000),
		browseRel("alpha", "Unknown ITA", 5, time.Hour, e0),
	}})
	e := browseEnv(t, b)
	pg := openPage(t, e, "/cerca-torrent?q=x", nil)
	poll := pollOf(t, pg)
	b.openAll()
	done := settle(t, e, pg, poll)
	filters := map[string][2]string{}
	for _, m := range filterRe.FindAllStringSubmatch(done.body, -1) {
		filters[m[2]] = [2]string{m[1], m[3]}
	}
	if filters["Tutto"][1] != "5" || filters["Film"][1] != "3" || filters["Serie"][1] != "1" {
		t.Fatalf("counts = %v", filters)
	}
	for name, want := range map[string][]string{
		"Tutto": {"Movie ITA", "Movie 2 ITA", "Show ITA", "Other ITA", "Unknown ITA"},
		"Film":  {"Movie ITA", "Movie 2 ITA", "Unknown ITA"},
		"Serie": {"Show ITA"},
	} {
		r := getRef(t, e, done, filters[name][0], nil)
		if got := relTitles(r.page.body); !slices.Equal(got, want) {
			t.Errorf("%s = %v, want %v", name, got, want)
		}
		if !strings.Contains(r.page.body, `aria-current="true">`+name) {
			t.Errorf("%s is not the current filter", name)
		}
	}
	if n := len(b.searched()); n != 1 {
		t.Errorf("%d searches, a filter must not search again", n)
	}
}

// A site with one category for everything, «Altro» (8000), or with none known:
// its releases are in Film or in Serie by their name, counted there, and not
// lost with a filter on (message 606, 1). Music, books and programs are in
// neither, also with «Altro» beside; a film or a show said by the category
// stays so, whatever the name is.
func TestBrowseCategoryFilterByTheName(t *testing.T) {
	e0 := time.Now()
	b := newFakeBrowser(t, browseGroup{okStatus("alpha"), []indexer.Release{
		browseRel("alpha", "Finto.2019.1080p.BluRay.x264-GRP", 9, time.Hour, e0, 8000),
		browseRel("alpha", "Finta.S01E02.1080p.WEB-DL-GRP", 8, time.Hour, e0, 8000),
		browseRel("alpha", "Finta Stagione 2 ITA", 7, time.Hour, e0, 8010, 100123),
		browseRel("alpha", "Finta S03 ITA", 6, time.Hour, e0, 100123),
		browseRel("alpha", "Colonna sonora 2019", 5, time.Hour, e0, 8000, 3000),
		browseRel("alpha", "Libro S01", 4, time.Hour, e0, 7000),
		browseRel("alpha", "Programma 2019", 3, time.Hour, e0, 4000),
		browseRel("alpha", "Speciale S01E00", 2, time.Hour, e0, 2000, 8000),
	}})
	e := browseEnv(t, b)
	pg := openPage(t, e, "/cerca-torrent?q=x", nil)
	poll := pollOf(t, pg)
	b.openAll()
	done := settle(t, e, pg, poll)
	want := map[string][]string{
		"Film":  {"Finto.2019.1080p.BluRay.x264-GRP", "Speciale S01E00"},
		"Serie": {"Finta S03 ITA", "Finta Stagione 2 ITA", "Finta.S01E02.1080p.WEB-DL-GRP"},
	}
	seen := 0
	for _, m := range filterRe.FindAllStringSubmatch(done.body, -1) {
		if m[2] == "Tutto" {
			if m[3] != "8" {
				t.Errorf("Tutto counts %s", m[3])
			}
			continue
		}
		seen++
		got := relTitles(getRef(t, e, done, m[1], nil).page.body)
		if slices.Sort(got); !slices.Equal(got, want[m[2]]) || m[3] != fmt.Sprint(len(got)) {
			t.Errorf("%s = %v, counted %s; want %v", m[2], got, m[3], want[m[2]])
		}
	}
	if seen != 2 {
		t.Errorf("%d filters", seen)
	}
}

// A column with no value on the page is not drawn; where it has some, a
// release without one has a dash, and a seeder count of zero is a zero.
func TestBrowseEmptyColumnsAreNotDrawn(t *testing.T) {
	e0 := time.Now()
	bare := func(title string, seeders int) indexer.Release {
		return indexer.Release{Indexer: "alpha", Title: title, GUID: title, Seeders: seeders}
	}
	b := newFakeBrowser(t, browseGroup{okStatus("alpha"), []indexer.Release{bare("Plain ITA", 0)}})
	e := browseEnv(t, b)
	e.now = e0
	pg := openPage(t, e, "/cerca-torrent?q=x", nil)
	poll := pollOf(t, pg)
	b.openAll()
	done := settle(t, e, pg, poll)
	var cols []string
	for _, m := range colHeadRe.FindAllStringSubmatch(done.body, -1) {
		cols = append(cols, m[1])
	}
	if want := []string{"nome", "punti", "seeder", "indexer"}; !slices.Equal(cols, want) {
		t.Errorf("columns = %v, want %v", cols, want)
	}
	if text, _, found := cell(done.body, "seeder"); !found || text != "0" {
		t.Errorf("zero seeders is %q, not a 0:\n%s", text, done.body)
	}
	for _, gone := range []string{"Leecher", "Grabs", "Dimensione", "Età", "Categoria"} {
		if strings.Contains(done.body, ">"+gone) {
			t.Errorf("the column %s is drawn with no value", gone)
		}
	}

	full := browseRel("alpha", "Full ITA", 7, 48*time.Hour, e0, 2000)
	full.Leechers, full.Grabs = intp(0), intp(12)
	b2 := newFakeBrowser(t, browseGroup{okStatus("alpha"), []indexer.Release{full, bare("Plain ITA", 3)}})
	e2 := browseEnv(t, b2)
	e2.now = e0
	pg = openPage(t, e2, "/cerca-torrent?q=x", nil)
	poll = pollOf(t, pg)
	b2.openAll()
	done = settle(t, e2, pg, poll)
	cols = nil
	for _, m := range colHeadRe.FindAllStringSubmatch(done.body, -1) {
		cols = append(cols, m[1])
	}
	if want := []string{"nome", "punti", "seeder", "leecher", "grabs", "dim", "eta", "cat", "indexer"}; !slices.Equal(cols, want) {
		t.Errorf("columns = %v, want %v", cols, want)
	}
	rows := rowRe2.FindAllString(done.body, -1)
	if len(rows) != 2 {
		t.Fatalf("%d rows", len(rows))
	}
	for key, want := range map[string]string{"leecher": "0", "grabs": "12", "cat": "Film", "seeder": "7"} {
		if text, _, _ := cell(rows[0], key); text != want {
			t.Errorf("the full row has %q in %s, want %q:\n%s", text, key, want, rows[0])
		}
	}
	if _, title, _ := cell(rows[0], "cat"); title != "2000" {
		t.Errorf("the title of the category is %q, want the numbers", title)
	}
	for key, want := range map[string]string{"leecher": "—", "grabs": "—", "dim": "—", "eta": "—", "cat": "—", "seeder": "3"} {
		if text, _, _ := cell(rows[1], key); text != want {
			t.Errorf("the plain row has %q in %s, want %q:\n%s", text, key, want, rows[1])
		}
	}
}

// What the profile says is in the row: the points, ITA or non-ITA, and
// whether it passes MIN_SCORE; a release under it is shown, not hidden. The
// quality read from the name is under the name, with the indexer.
func TestBrowseScoreTagsAndMinimum(t *testing.T) {
	e0 := time.Now()
	ita := browseRel("alpha", "Heat.1995.1080p.BluRay.x264.ITA.ENG-GRP", 5, time.Hour, e0)
	ita.InfoHash = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	same := ita // the same torrent on two other indexers, with fewer seeders
	same.Indexer, same.Seeders = "beta", 2
	other := same
	other.Indexer = "gamma"
	b := newFakeBrowser(t,
		browseGroup{okStatus("alpha"), []indexer.Release{ita, browseRel("alpha", "Heat.1995.1080p.WEB-DL.ENG-GRP", 900, time.Hour, e0)}},
		browseGroup{okStatus("beta"), []indexer.Release{same}},
		browseGroup{okStatus("gamma"), []indexer.Release{other}})
	e := browseEnv(t, b)
	pg := openPage(t, e, "/cerca-torrent?q=heat", nil)
	poll := pollOf(t, pg)
	b.openAll()
	done := settle(t, e, pg, poll)
	rows := rowRe2.FindAllString(done.body, -1)
	if len(rows) != 2 {
		t.Fatalf("%d rows, a release under MIN_SCORE must stay (and the same torrent of three indexers is one):\n%s", len(rows), done.body)
	}
	first, second := rows[0], rows[1]
	for _, want := range []string{"Heat.1995.1080p.BluRay.x264.ITA.ENG-GRP", `<span class="tag accepted">ITA</span>`, "supera MIN_SCORE", "alpha", "anche su beta, gamma", "Bluray-1080p"} {
		if !strings.Contains(first, want) {
			t.Errorf("the ITA row lacks %q:\n%s", want, first)
		}
	}
	if strings.Contains(first, "sotto MIN_SCORE") {
		t.Error("the ITA row says it is under MIN_SCORE")
	}
	for _, want := range []string{`<span class="tag filtered">non-ITA</span>`, `<span class="tag warn">sotto MIN_SCORE</span>`, "WEBDL-1080p", `class="ctrow under"`} {
		if !strings.Contains(second, want) {
			t.Errorf("the non-ITA row lacks %q:\n%s", want, second)
		}
	}
}

// The line of a phone is one: seeders, leechers, size, age and indexer.
func TestBrowsePhoneLine(t *testing.T) {
	e0 := time.Now()
	r := browseRel("Alfa", "Heat ITA", 34, 72*time.Hour, e0, 2000)
	r.Leechers = intp(5)
	b := newFakeBrowser(t, browseGroup{okStatus("Alfa"), []indexer.Release{r}})
	e := browseEnv(t, b)
	e.now = e0
	pg := openPage(t, e, "/cerca-torrent?q=heat", nil)
	poll := pollOf(t, pg)
	b.openAll()
	done := settle(t, e, pg, poll)
	if !strings.Contains(done.body, `<span class="sub ctline">S 34 · L 5 · 1,95 GiB · 3 giorni · Alfa</span>`) {
		t.Errorf("no line for the phone:\n%s", done.body)
	}
	exact := r.Published.Local().Format("02/01/2006 15:04")
	if !strings.Contains(done.body, `title="`+exact+`"`) {
		t.Errorf("the exact date %s is not in the title of the age", exact)
	}
}

// The style sheet hides what the phone does not need with plain media
// queries and no :has.
func TestBrowsePhoneStyle(t *testing.T) {
	css, err := os.ReadFile("static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	i := strings.Index(string(css), "«Cerca torrent» (D49)")
	if i < 0 {
		t.Fatal("no style for the page")
	}
	section := string(css[i:])
	if strings.Contains(section, ":has(") {
		t.Error("the style of the page uses :has")
	}
	m := regexp.MustCompile(`(?s)@media \(max-width: 700px\) \{(.*)`).FindStringSubmatch(section)
	if m == nil || !strings.Contains(m[1], ".hide-narrow { display: none; }") || !strings.Contains(m[1], ".c-punti") {
		t.Error("the phone rules do not hide .hide-narrow and keep the points")
	}
}

// An indexer that is slow does not hold back the others: their results are
// there, with the chips, while the search still runs and asks again; at the
// end the page says how many answered, and stops asking.
func TestBrowseSlowIndexerDoesNotBlockTheOthers(t *testing.T) {
	e0 := time.Now()
	slow := indexer.Status{Indexer: "slowone", Planned: 1, Timeout: 60 * time.Second}
	b := newFakeBrowser(t,
		browseGroup{okStatus("fast"), []indexer.Release{browseRel("fast", "Fast ITA", 3, time.Hour, e0)}},
		browseGroup{slow, nil},
		browseGroup{indexer.Status{Indexer: "off", Disabled: "failures"}, nil})
	e := browseEnv(t, b)
	pg := openPage(t, e, "/cerca-torrent?q=x", nil)
	poll := pollOf(t, pg)
	if !strings.Contains(pg.body, "Ricerca in corso") || !strings.Contains(pg.body, `hx-trigger="every 2s"`) {
		t.Errorf("a search in progress does not say so and ask again:\n%s", pg.body)
	}
	b.open(0)
	var mid browserPage
	eventually(t, "the fast indexer's results", func() bool {
		mid = getRef(t, e, pg, poll, map[string]string{"HX-Request": "true"}).page
		return slices.Equal(relTitles(mid.body), []string{"Fast ITA"})
	})
	for _, want := range []string{"fast: 1 risultato", "Ricerca in corso", "hx-trigger", "ha risposto 1 indexer.<"} {
		if !strings.Contains(mid.body, want) {
			t.Errorf("while the slow one runs the answer lacks %q:\n%s", want, mid.body)
		}
	}
	b.open(1)
	b.open(2)
	b.open(3)
	done := settle(t, e, pg, poll)
	for _, want := range []string{"fast: 1 risultato", "slowone: nessuna risposta in 60 s", "off: disattivato da Prowlarr", "Ha risposto 1 indexer su 3.", "Fast ITA"} {
		if !strings.Contains(done.body, want) {
			t.Errorf("the end lacks %q:\n%s", want, done.body)
		}
	}
	if strings.Contains(done.body, "Ricerca in corso") {
		t.Error("the search is over and the page says it is running")
	}
}

// The wait for the turn is always in view and goes down: the server counts
// from the time it was told, at each look.
func TestBrowseQueueWaitIsShownAndGoesDown(t *testing.T) {
	e0 := time.Now()
	b := newFakeBrowser(t, browseGroup{okStatus("alpha"), []indexer.Release{browseRel("alpha", "Heat ITA", 1, time.Hour, e0)}})
	b.until = e0.Add(30 * time.Second)
	e := browseEnv(t, b)
	e.now = e0
	pg := openPage(t, e, "/cerca-torrent?q=heat", nil)
	poll := pollOf(t, pg)
	look := func() string {
		return getRef(t, e, pg, poll, map[string]string{"HX-Request": "true"}).page.body
	}
	eventually(t, "the queue is shown", func() bool { return strings.Contains(look(), "In coda: parte fra 30 s") })
	e.now = e0.Add(12 * time.Second)
	if got := look(); !strings.Contains(got, "In coda: parte fra 18 s") || !strings.Contains(got, "hx-trigger") {
		t.Errorf("12 s later:\n%s", got)
	}
	e.now = e0.Add(29*time.Second + 500*time.Millisecond)
	if got := look(); !strings.Contains(got, "In coda: parte fra 1 s") {
		t.Errorf("a fraction of a second is a second more:\n%s", got)
	}
	e.now = e0.Add(31 * time.Second)
	if got := look(); strings.Contains(got, "In coda") || !strings.Contains(got, "Ricerca in corso") {
		t.Errorf("after the turn:\n%s", got)
	}
	b.openAll()
	done := settle(t, e, pg, poll)
	if strings.Contains(done.body, "In coda") {
		t.Error("the queue is still said when the search is over")
	}
}

// A search that did not work says why, and stops asking.
func TestBrowseFailureIsSaid(t *testing.T) {
	b := newFakeBrowser(t, browseGroup{okStatus("alpha"), nil})
	b.err = requests.ErrNoIndexer
	e := browseEnv(t, b)
	pg := openPage(t, e, "/cerca-torrent?q=heat", nil)
	poll := pollOf(t, pg)
	b.openAll()
	done := settle(t, e, pg, poll)
	if !strings.Contains(done.body, "Prowlarr non è configurato") || strings.Contains(done.body, "Hanno risposto") {
		t.Errorf("the failure:\n%s", done.body)
	}
	b2 := newFakeBrowser(t, browseGroup{okStatus("alpha"), nil})
	b2.err = errors.New("dial tcp 10.0.0.5:9696: refused")
	e2 := browseEnv(t, b2)
	pg = openPage(t, e2, "/cerca-torrent?q=heat", nil)
	poll = pollOf(t, pg)
	b2.openAll()
	done = settle(t, e2, pg, poll)
	if strings.Contains(done.body, "10.0.0.5") || !strings.Contains(done.body, "notice error") {
		t.Errorf("an unknown failure leaks its detail or is not shown:\n%s", done.body)
	}
}

// A search is forgotten 15 minutes after it was last looked at, and the page
// says so with the text still in the field; only eight are kept, the oldest
// goes.
func TestBrowseSearchesExpireAndAreFew(t *testing.T) {
	e0 := time.Now()
	b := newFakeBrowser(t, browseGroup{okStatus("alpha"), []indexer.Release{browseRel("alpha", "Heat ITA", 1, time.Hour, e0)}})
	b.openAll()
	e := browseEnv(t, b)
	e.now = e0
	pg := openPage(t, e, "/cerca-torrent?q=heat+1995", nil)
	poll := pollOf(t, pg)
	settle(t, e, pg, poll)

	e.now = e0.Add(10 * time.Minute)
	if got := getRef(t, e, pg, poll, nil).page.body; !strings.Contains(got, "Heat ITA") {
		t.Fatalf("after 10 minutes:\n%s", got)
	}
	e.now = e0.Add(20 * time.Minute) // 10 after the last look: still there
	if got := getRef(t, e, pg, poll, nil).page.body; !strings.Contains(got, "Heat ITA") {
		t.Fatalf("a search looked at is forgotten too soon:\n%s", got)
	}
	// Another search makes this one an ordinary job again (the last one is
	// remembered, and it does not expire).
	e.srv.opt.TorrentBrowser = newFakeBrowser(t, browseGroup{okStatus("alpha"), nil})
	openPage(t, e, "/cerca-torrent?q=other", nil)
	e.now = e0.Add(36 * time.Minute)
	got := getRef(t, e, pg, poll, nil).page.body
	if !strings.Contains(got, "La ricerca è scaduta, rifalla") || strings.Contains(got, "hx-trigger") || strings.Contains(got, "Heat ITA") {
		t.Errorf("an expired search:\n%s", got)
	}
	// The page of the same address, with the text of the search at hand.
	m := regexp.MustCompile(`lavoro=([0-9a-f]+)`).FindStringSubmatch(html.UnescapeString(poll))
	if m == nil {
		t.Fatal("no token in " + poll)
	}
	page := openPage(t, e, "/cerca-torrent?lavoro="+m[1]+"&q=heat+1995", nil)
	if !strings.Contains(page.body, "La ricerca è scaduta, rifalla") || !strings.Contains(page.body, `value="heat 1995"`) {
		t.Errorf("the page of an expired search:\n%s", page.body)
	}
	if n := len(b.searched()); n != 1 {
		t.Errorf("%d searches: asking for an expired one must not search again", n)
	}

	// Nine searches: the first is gone, the last is there. They are held,
	// so that their pages still ask again.
	b = newFakeBrowser(t, browseGroup{okStatus("alpha"), nil})
	e.srv.opt.TorrentBrowser = b
	var polls []string
	for i := range 9 {
		e.now = e0.Add(time.Hour + time.Duration(i)*time.Second)
		p := openPage(t, e, fmt.Sprintf("/cerca-torrent?q=text%d", i), nil)
		polls = append(polls, pollOf(t, p))
	}
	alive := func(poll string) bool {
		return !strings.Contains(getRef(t, e, pg, poll, nil).page.body, "La ricerca è scaduta")
	}
	if alive(polls[0]) || !alive(polls[1]) || !alive(polls[8]) {
		t.Errorf("alive: first %v, second %v, last %v; want false, true, true", alive(polls[0]), alive(polls[1]), alive(polls[8]))
	}
}

// A token that nobody gave out is a search that is not there; one cannot be
// guessed from another.
func TestBrowseTokensAreNotGuessable(t *testing.T) {
	b := newFakeBrowser(t, browseGroup{okStatus("alpha"), nil})
	e := browseEnv(t, b)
	tok := func(q string) string {
		pg := openPage(t, e, "/cerca-torrent?q="+q, nil)
		m := regexp.MustCompile(`lavoro=([0-9a-f]+)`).FindStringSubmatch(pollOf(t, pg))
		if m == nil {
			t.Fatal("no token")
		}
		return m[1]
	}
	a, c := tok("a"), tok("b")
	if len(a) < 32 || a == c {
		t.Errorf("tokens %q and %q", a, c)
	}
	for _, guess := range []string{"1", "0", "abc", a[:len(a)-1]} {
		w := e.get("/cerca-torrent/risultati?lavoro=" + guess)
		mustStatus(t, w, http.StatusOK)
		if !strings.Contains(body(w), "La ricerca è scaduta") {
			t.Errorf("a made-up token %q gave a search", guess)
		}
	}
	mustStatus(t, e.get("/cerca-torrent/risultati"), http.StatusBadRequest)
}

// The first 100 are shown, with «Mostra tutti»; the search keeps 1000.
func TestBrowseLimits(t *testing.T) {
	e0 := time.Now()
	var rels []indexer.Release
	for i := range 1200 {
		rels = append(rels, browseRel("alpha", fmt.Sprintf("Heat ITA %04d", i), i, time.Hour, e0))
	}
	b := newFakeBrowser(t, browseGroup{okStatus("alpha"), rels})
	e := browseEnv(t, b)
	pg := openPage(t, e, "/cerca-torrent?q=heat", nil)
	poll := pollOf(t, pg)
	b.openAll()
	done := settle(t, e, pg, poll)
	if n := len(relTitles(done.body)); n != 100 {
		t.Fatalf("%d rows, want 100", n)
	}
	m := regexp.MustCompile(`<a href="([^"]*)">Mostra tutti</a>`).FindStringSubmatch(done.body)
	if m == nil || !strings.Contains(done.body, "Mostro 100 risultati su 1000") {
		t.Fatalf("no «Mostra tutti», or the total is not the 1000 kept:\n%s", done.body[len(done.body)-600:])
	}
	all := getRef(t, e, done, m[1], nil)
	if got := relTitles(all.page.body); len(got) != 1000 || got[0] != "Heat ITA 1199" {
		t.Errorf("%d rows, first %q; want the best 1000", len(got), got[0])
	}
	if strings.Contains(all.page.body, "Mostra tutti") {
		t.Error("«Mostra tutti» is still offered")
	}
}

// Nothing in the markup leads to the files: no link of the indexer, no
// magnet, no key, whatever the page and fragment, the sorted and the
// filtered ones; and nothing that downloads yet.
func TestBrowseMarkupHasNoLinkAndNoKey(t *testing.T) {
	e0 := time.Now()
	r := browseRel("alpha", "Heat ITA", 4, time.Hour, e0, 2000)
	r.DownloadURL = "http://prowlarr.lan:9696/1/download?apikey=SEGRETO&link=abc&file=Heat"
	r.MagnetURL = "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567&dn=Heat&tr=http%3A%2F%2Ft.example%2Fannounce%3Fpasskey%3DSEGRETO2"
	r.GUID = "http://prowlarr.lan:9696/1/download?apikey=SEGRETO&guid=1"
	r.InfoHash = "0123456789abcdef0123456789abcdef01234567"
	b := newFakeBrowser(t, browseGroup{okStatus("alpha"), []indexer.Release{r}})
	e := browseEnv(t, b)
	pg := openPage(t, e, "/cerca-torrent?q=heat", nil)
	poll := pollOf(t, pg)
	b.openAll()
	done := settle(t, e, pg, poll)
	pages := []string{pg.body, done.body}
	for _, m := range headRe.FindAllStringSubmatch(done.body, -1) {
		pages = append(pages, getRef(t, e, done, m[1], nil).page.body)
	}
	for _, m := range filterRe.FindAllStringSubmatch(done.body, -1) {
		pages = append(pages, getRef(t, e, done, m[1], nil).page.body)
	}
	if len(pages) < 8 {
		t.Fatalf("only %d pages read", len(pages))
	}
	for i, p := range pages {
		for _, bad := range []string{"SEGRETO", "apikey", "passkey", "magnet:", "btih", "prowlarr.lan", "download?", ".torrent", "<form method=\"post\"", "Scarica", "0123456789abcdef"} {
			if strings.Contains(p, bad) {
				t.Errorf("page %d has %q", i, bad)
			}
		}
	}
	if !strings.Contains(done.body, "Heat ITA") {
		t.Error("the release is not shown")
	}
}

// What the script of the page can need is in the page: the polling is a
// plain address of the page and carries the choices.
func TestBrowsePollCarriesTheChoices(t *testing.T) {
	b := newFakeBrowser(t, browseGroup{okStatus("alpha"), nil})
	e := browseEnv(t, b)
	pg := openPage(t, e, "/cerca-torrent?q=heat", nil)
	poll := pollOf(t, pg)
	u, err := url.Parse(poll)
	if err != nil || u.Path != "cerca-torrent/risultati" || u.Query().Get("lavoro") == "" {
		t.Errorf("poll = %q", poll)
	}
	b.openAll()
	settle(t, e, pg, poll)
}

// «Cerca torrent» is in the top menu and, for a phone, in the gear menu: the
// same label and address, once each, only when the page is there.
func TestBrowseMenuEntries(t *testing.T) {
	a := regexp.MustCompile(`<a [^>]*href="cerca-torrent"[^>]*>Cerca torrent</a>`)
	menuRe := regexp.MustCompile(`(?s)<nav class="menu".*?</nav>`)
	gearRe := regexp.MustCompile(`(?s)<ul class="gearmenu".*?</ul>`)
	btnRe := regexp.MustCompile(`<button[^>]*id="gear-btn"[^>]*>`)

	on := browseEnv(t, newFakeBrowser(t))
	pg := openPage(t, on, "/cerca-torrent", nil)
	top, gear := menuRe.FindString(pg.body), gearRe.FindString(pg.body)
	if len(a.FindAllString(top, -1)) != 1 || len(a.FindAllString(gear, -1)) != 1 {
		t.Fatalf("the entry is not once in each menu:\n%s\n%s", top, gear)
	}
	if !strings.Contains(a.FindString(top), `aria-current="page"`) || !strings.Contains(a.FindString(gear), `aria-current="page"`) {
		t.Error("the entry of the page is not aria-current in both menus")
	}
	btn := btnRe.FindString(pg.body)
	if !regexp.MustCompile(`class="gearbtn onphone"`).MatchString(btn) || strings.Contains(btn, "cerca torrent") {
		t.Errorf("the gear button: %s", btn)
	}
	other := openPage(t, on, "/lista", nil)
	if strings.Contains(a.FindString(menuRe.FindString(other.body)), "aria-current") || strings.Contains(a.FindString(gearRe.FindString(other.body)), "aria-current") {
		t.Error("aria-current on another page")
	}
	if b := btnRe.FindString(other.body); strings.Contains(b, `class="gearbtn on`) {
		t.Errorf("the gear is active on another page: %s", b)
	}

	off := newEnv(t)
	pg = openPage(t, off, "/lista", nil)
	if strings.Contains(pg.body, "cerca-torrent") || strings.Contains(btnRe.FindString(pg.body), "cerca torrent") {
		t.Error("the entry is there without the page")
	}
}

// Above 480 px the entry of the gear menu is hidden, at or under it the one of
// the top menu is, and the top one never wraps.
func TestBrowseMenuStyle(t *testing.T) {
	b, err := os.ReadFile("static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	css := string(b)
	if !regexp.MustCompile(`\.menu a \{ white-space: nowrap; \}`).MatchString(css) {
		t.Error("the top menu may wrap")
	}
	if !regexp.MustCompile(`\.gearmenu \.gear-browse \{ display: none; \}`).MatchString(css) {
		t.Error("the gear entry is not hidden by default")
	}
	m := regexp.MustCompile(`(?s)@media \(max-width: 480px\) \{(.*?)\n\}`).FindStringSubmatch(css)
	if m == nil || !strings.Contains(m[1], `.menu a[href="cerca-torrent"] { display: none; }`) || !strings.Contains(m[1], ".gearmenu .gear-browse { display: block; }") {
		t.Error("no rule that swaps the entries at 480 px")
	}
}

// With the entry «Cerca torrent» the top menu stays on one row from 1001 px
// up: no rule puts it on a second row in the middle range (d32258a did, up to
// 1290 px), and it is the search field that shrinks, down to 220 px, while
// the menu keeps its full width.
func TestBrowseTopBarKeepsOneRowFrom1001(t *testing.T) {
	on := openPage(t, browseEnv(t, newFakeBrowser(t)), "/lista", nil)
	if strings.Contains(on.body, "withbrowse") {
		t.Error("the top bar still has the withbrowse class")
	}
	b, err := os.ReadFile("static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	css := string(b)
	if strings.Contains(css, "withbrowse") || regexp.MustCompile(`@media \(min-width: 1001px\) and \(max-width`).MatchString(css) {
		t.Error("a rule puts the menu on a second row between 1001 and 1290 px")
	}
	m := regexp.MustCompile(`(?s)@media \(min-width: 1001px\) \{(.*?)\n\}`).FindStringSubmatch(css)
	if m == nil || !strings.Contains(m[1], "grid-template-columns: auto minmax(220px, 560px) 1fr auto;") || !strings.Contains(m[1], ".menu { min-width: auto; }") {
		t.Errorf("no rule that keeps the menu at its width and shrinks the search field to 220 px from 1001 px: %v", m)
	}
	if m != nil && strings.Contains(m[1], "grid-template-areas") {
		t.Error("the rule from 1001 px changes the areas of the bar")
	}
}

// With INDEXER=both the same release of a site comes from Prowlarr, with its
// info hash, and from the embedded engine, without it and from another domain
// of the site (message 454, point 3): the page shows it once, as the
// automatic search does, with the other source in «anche su». The name of
// the site is a fake one: no tracker names in the code.
func TestBrowseBothSourcesShowTheSameReleaseOnce(t *testing.T) {
	e0 := time.Now()
	px := browseRel("Finto", "Heat.1995.1080p.ITA-A", 50, 24*time.Hour, e0)
	px.InfoHash, px.GUID, px.Details = "00112233445566778899aabbccddeeff00112233", "https://finto.example/torrent/7/heat/", "https://finto.example/torrent/7/heat/"
	em := browseRel("Finto"+indexer.EmbeddedSuffix, "Heat.1995.1080p.ITA-A", 60, 24*time.Hour, e0)
	em.GUID, em.Details, em.DownloadURL = "https://specchio-finto.example/torrent/7/heat", "https://specchio-finto.example/torrent/7/heat", "https://specchio-finto.example/torrent/7/heat"
	other := browseRel("Finto"+indexer.EmbeddedSuffix, "Heat.1995.720p.ITA-B", 5, 24*time.Hour, e0)
	// the embedded engine first: the hash comes with the copy of Prowlarr, after it
	b := newFakeBrowser(t, browseGroup{okStatus("Finto" + indexer.EmbeddedSuffix), []indexer.Release{em, other}}, browseGroup{okStatus("Finto"), []indexer.Release{px}})
	e := browseEnv(t, b)
	e.now = e0
	pg := openPage(t, e, "/cerca-torrent?q=heat", nil)
	poll := pollOf(t, pg)
	b.openAll()
	done := settle(t, e, pg, poll)
	rows := rowRe2.FindAllString(done.body, -1)
	n := strings.Count(done.body, `<span class="reltitle">Heat.1995.1080p.ITA-A `)
	if len(rows) != 2 || n != 1 {
		t.Errorf("%d rows, the release of the two sources %d times, want 2 and 1:\n%s", len(rows), n, done.body)
	} // Named once (message 466), not «Finto» with «anche su Finto · integrato».
	if !strings.Contains(done.body, `<span class="hide-narrow">Finto · Prowlarr e integrato</span>`) || strings.Contains(done.body, "anche su Finto") {
		t.Errorf("the merged release is not named «Finto · Prowlarr e integrato»:\n%s", done.body)
	}
}
