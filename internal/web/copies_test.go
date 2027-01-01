package web

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
)

// copiesSearch is a saved search with many copies (outcome 469):
// the MONCrew release on Alfa and LagoTorrents without an info hash and on
// Il Corallo Blu with one; two uploads of the same name on The Pirate Bay with
// different hashes; two releases of the same name more than 1% apart; one
// release alone.
func (e *env) copiesSearch(r store.Request) {
	e.t.Helper()
	acc := func(id, title, ixs string, size int64, seeders int, hash string) store.FoundRelease {
		ix, _, _ := strings.Cut(ixs, ",")
		return store.FoundRelease{ReleaseID: id, Status: store.FoundAccepted, Title: title, Indexer: ix, Indexers: ixs, Size: size, Seeders: seeders,
			Score: 100, InfoHash: hash, Details: "https://" + id + ".example/pagina", FoundAt: e.now}
	}
	err := e.st.ReplaceFound(context.Background(), r.ID, 0, 0, []store.FoundRelease{
		acc("nahom", "Wake Up Dead Man 2025 4K 2160p WEBDL Ita Eng x265 NAHOM", "LagoTorrents", 22_430_466_703, 173, ""),
		acc("mir-alfa", "Wake Up Dead Man A Knives Out Mystery 2025 2160p iTA EnG-MONCrew", "Alfa,Alfa · integrato", 9_250_607_936, 153, ""),
		acc("mir-lime", "Wake Up Dead Man  A Knives Out Mystery (2025) 2160p iTA EnG MONCrew", "LagoTorrents,LagoTorrents · integrato", 9_287_866_777, 134, ""),
		acc("tkb-1", "Logan 2017 ITA ENG 2160p Remux", "The Pirate Bay", 49_511_488_106, 40, "1111111111111111111111111111111111111111"),
		acc("rosa-a", "Rosa 1986 ITA 1080p ZZZ", "Alfa", 4_000_000_000, 30, ""),
		acc("mir-corallo", "Wake Up Dead Man A Knives Out Mystery 2025 2160p iTA EnG MONCrew", "Il Corallo Blu · integrato", 9_287_866_777, 4, "0e087e5c98054f8f97aa615d6e414c8ae288edfd"),
		acc("tkb-2", "Logan.2017.ITA.ENG.2160p.Remux", "The Pirate Bay", 49_511_488_137, 12, "2222222222222222222222222222222222222222"),
		acc("rosa-b", "Rosa 1986 ITA 1080p ZZZ", "LagoTorrents", 4_100_000_000, 20, ""),
	})
	if err != nil {
		e.t.Fatal(err)
	}
}

var relRowRe = regexp.MustCompile(`(?s)<tr class="rel-[a-z]+">.*?</tr>`)

// relRows are the rows of the table of «Release trovate», in order.
func relRows(page string) []string { return relRowRe.FindAllString(page, -1) }

// relRowTitle is the name of a row, as the page shows it first.
func relRowTitle(row string) string {
	m := regexp.MustCompile(`<th scope="row"><span class="reltitle">([^<]*)`).FindStringSubmatch(row)
	if m == nil {
		return ""
	}
	return strings.TrimSpace(html.UnescapeString(m[1]))
}

// The copies of the same release are one row (message 470): the best one
// leads it, with the indexers of all, the most seeders and a note; the
// detail has every copy with its link and its button, and the button of a
// copy sends that copy.
func TestReleaseCopiesAreOneRow(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	e.copiesSearch(r)
	listPath := fmt.Sprintf("/richieste/%d/release", r.ID)
	page := body(e.get(listPath))
	rows := relRows(page)
	var titles []string
	for _, row := range rows {
		titles = append(titles, relRowTitle(row))
	}
	want := []string{"Wake Up Dead Man 2025 4K 2160p WEBDL Ita Eng x265 NAHOM", "Wake Up Dead Man A Knives Out Mystery 2025 2160p iTA EnG-MONCrew",
		"Logan 2017 ITA ENG 2160p Remux", "Rosa 1986 ITA 1080p ZZZ", "Rosa 1986 ITA 1080p ZZZ"}
	if !slices.Equal(titles, want) {
		t.Fatalf("rows %q, want %q", titles, want)
	}

	// MONCrew: three copies, one torrent known, the seeders the most of them.
	mir := rows[1]
	for _, s := range []string{"<summary>3 copie</summary>", "<td>153</td>",
		`<span class="sub">Alfa · Prowlarr e integrato, LagoTorrents · Prowlarr e integrato, Il Corallo Blu · integrato</span>`,
		`href="https://mir-alfa.example/pagina"`, `href="https://mir-lime.example/pagina"`, `href="https://mir-corallo.example/pagina"`,
		"LagoTorrents · Prowlarr e integrato · 8,6 GiB · 134 seeder", "Il Corallo Blu · integrato · 8,6 GiB · 4 seeder"} {
		if !strings.Contains(mir, s) {
			t.Errorf("the row of MONCrew lacks %q:\n%s", s, mir)
		}
	}
	if strings.Contains(mir, "torrent diversi") {
		t.Error("copies without a hash counted as other torrents")
	}
	// The Pirate Bay: two uploads with different hashes, one row that says it.
	if !strings.Contains(rows[2], "<summary>2 copie, 2 torrent diversi</summary>") || !strings.Contains(rows[2], "<td>40</td>") {
		t.Errorf("the row of the two uploads:\n%s", rows[2])
	}
	// More than 1% apart: two rows, no group; one release alone: no detail.
	for _, i := range []int{0, 3, 4} {
		if strings.Contains(rows[i], "<details") || strings.Contains(rows[i], "copie") {
			t.Errorf("row %d is a group:\n%s", i, rows[i])
		}
	}

	// The buttons: the copies first (in the detail), then the one of the row,
	// which is the best copy.
	forms := formsIn(mir, listPath, page)
	var got []string
	for _, f := range forms {
		got = append(got, f.values.Get("release")+"="+f.label)
	}
	wantForms := []string{"mir-alfa=Usa questa copia", "mir-lime=Usa questa copia", "mir-corallo=Usa questa copia", "mir-alfa=Usa questa"}
	if !slices.Equal(got, wantForms) {
		t.Fatalf("forms of the group %q, want %q", got, wantForms)
	}
	for _, f := range forms[1:3] {
		mustStatus(t, e.do(http.MethodPost, f.action, f.values, htmx), http.StatusOK)
		e.adopter.mu.Lock()
		last := e.adopter.chosen[len(e.adopter.chosen)-1]
		e.adopter.mu.Unlock()
		if last.ReleaseID != f.values.Get("release") || last.Override {
			t.Errorf("sent %+v for the form of %q", last, f.values.Get("release"))
		}
	}
}

// A copy that was sent says so on the row of its group, and in the detail.
func TestReleaseCopySentSaysItOnTheGroup(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	e.copiesSearch(r)
	if _, err := e.st.AddGrab(context.Background(), store.Grab{RequestID: r.ID, ReleaseID: "mir-lime", Title: "Wake Up Dead Man MONCrew", Indexer: "LagoTorrents", State: store.GrabDownloading}); err != nil {
		t.Fatal(err)
	}
	page := body(e.get(fmt.Sprintf("/richieste/%d/release", r.ID)))
	var mir string
	for _, row := range relRows(page) {
		if strings.Contains(row, "3 copie") {
			mir = row
		}
	}
	if !strings.Contains(mir, "già inviata: in download (la copia di LagoTorrents · Prowlarr e integrato)") {
		t.Errorf("the group does not say the copy sent:\n%s", mir)
	}
}

// The columns of «Release trovate» sort (message 470): a click on a heading
// read from the markup, a second one turns the direction; the order of the
// choice is the default and has its link; a sort not known is ignored; the
// sort stays in «Rifai la ricerca» and in the list it leads back to.
func TestReleaseColumnsSort(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	e.copiesSearch(r)
	listPath := fmt.Sprintf("/richieste/%d/release", r.ID)
	page := body(e.get(listPath))
	if !strings.Contains(page, "In ordine di scelta") || strings.Contains(page, `aria-sort="ascending"`) || strings.Contains(page, `aria-sort="descending"`) {
		t.Fatal("the default is not the order of the choice")
	}
	choice := titlesOf(page)
	headHref := func(page, key string) string {
		t.Helper()
		m := regexp.MustCompile(`<a href="([^"]*)" data-sort="` + key + `">`).FindStringSubmatch(page)
		if m == nil {
			t.Fatalf("no heading %q", key)
		}
		return resolveIn(t, listPath, page, html.UnescapeString(m[1]))
	}
	sizes := func(page string) []string {
		var out []string
		for _, row := range relRows(page) {
			out = append(out, regexp.MustCompile(`<td>([0-9,]+ [GMK]iB)`).FindStringSubmatch(row)[1])
		}
		return out
	}
	byDim := headHref(page, "dimensione")
	if !strings.Contains(byDim, "ordina=dimensione") || !strings.Contains(byDim, "verso=giu") {
		t.Errorf("the first click on Dimensione: %q", byDim)
	}
	down := body(e.get(byDim))
	if got := sizes(down); !slices.Equal(got, []string{"46,1 GiB", "20,9 GiB", "8,6 GiB", "3,8 GiB", "3,7 GiB"}) {
		t.Errorf("by size, largest first: %q", got)
	}
	if !strings.Contains(down, `<th scope="col" aria-sort="descending"><a href=`) || !strings.Contains(down, "data-sort=\"dimensione\">Dimensione<span class=\"arrow\" aria-hidden=\"true\"> ▼</span>") {
		t.Error("the heading does not say the sort")
	}
	up := body(e.get(headHref(down, "dimensione")))
	if got := sizes(up); !slices.Equal(got, []string{"3,7 GiB", "3,8 GiB", "8,6 GiB", "20,9 GiB", "46,1 GiB"}) {
		t.Errorf("the second click, smallest first: %q", got)
	}
	// Back to the order of the choice.
	m := regexp.MustCompile(`<a href="([^"]*)">Torna all'ordine di scelta</a>`).FindStringSubmatch(up)
	if m == nil {
		t.Fatalf("no link to the order of the choice:\n%s", up[strings.Index(up, "relorder"):][:300])
	}
	if got := titlesOf(body(e.get(resolveIn(t, listPath, up, html.UnescapeString(m[1]))))); !slices.Equal(got, choice) {
		t.Errorf("back to the choice: %q, want %q", got, choice)
	}
	// By seeders the group counts with its most (153).
	bySeed := body(e.get(headHref(page, "seeder")))
	if got := titlesOf(bySeed); got[0] != "Wake Up Dead Man 2025 4K 2160p WEBDL Ita Eng x265 NAHOM" || got[1] != "Wake Up Dead Man A Knives Out Mystery 2025 2160p iTA EnG-MONCrew" {
		t.Errorf("by seeders: %q", got)
	}
	// Not known: the order of the choice.
	if got := titlesOf(body(e.get(listPath + "?ordina=boh&verso=giu"))); !slices.Equal(got, choice) {
		t.Errorf("an unknown sort: %q", got)
	}
	// «Rifai la ricerca» keeps it, and the list it leads back to has it.
	f, _ := researchForm(t, byDim, down)
	if f.values.Get("ordina") != "dimensione" || f.values.Get("verso") != "giu" {
		t.Fatalf("the form of «Rifai la ricerca»: %v", f.values)
	}
	w := e.post(f.action, f.values)
	mustStatus(t, w, http.StatusSeeOther)
	waitFor(t, func() bool { return !e.srv.jobs.running(r.ID) })
	if loc := w.Header().Get("Location"); !strings.Contains(loc, "ordina=dimensione&verso=giu") {
		t.Errorf("after «Rifai la ricerca»: %q", loc)
	}
	// «Usa questa» leads back to the list as it was sorted.
	if forms := formsIn(down, byDim, down); len(forms) == 0 || !strings.Contains(html.UnescapeString(forms[0].values.Get("ritorno")), "ordina=dimensione&verso=giu") {
		t.Errorf("the form of «Usa questa» leads back to %q", forms[0].values.Get("ritorno"))
	}
}

func titlesOf(page string) []string {
	var out []string
	for _, row := range relRows(page) {
		out = append(out, relRowTitle(row))
	}
	return out
}

// resolveIn is the address a link of a page leads to, as the browser reads
// it under the <base> of the page.
func resolveIn(t *testing.T, path, page, href string) string {
	t.Helper()
	at, _ := url.Parse("http://arr.lan" + path)
	if m := baseRe.FindStringSubmatch(page); m != nil {
		at, _ = at.Parse(m[1])
	}
	u, err := at.Parse(href)
	if err != nil {
		t.Fatal(err)
	}
	return u.RequestURI()
}

// «Cerca torrent» puts the copies in one row too, and the button of a copy
// sends that copy.
func TestBrowseCopiesAreOneRow(t *testing.T) {
	same := func(ix string, seeders int) indexer.Release {
		r := secretRel(ix, "Heat 1995 ITA 1080p", "")
		r.Seeders, r.GUID = seeders, r.GUID+"&ix="+ix // another page: not the same release
		return r
	}
	b := newFakeBrowser(t, browseGroup{okStatus("alpha"), []indexer.Release{same("alpha", 3), secretRel("alpha", "Heat ENG", "")}},
		browseGroup{okStatus("beta"), []indexer.Release{same("beta", 9)}})
	e := getEnv(t, b, &addClient{fakeDownloads: &fakeDownloads{}})
	pg := dlSearchPage(t, e, b)
	if n := strings.Count(pg.body, `<tr class="ctrow`); n != 2 {
		t.Fatalf("%d rows, want 2:\n%s", n, pg.body)
	}
	if !strings.Contains(pg.body, "<summary>2 copie</summary>") {
		t.Fatal("no group")
	}
	forms := scaricaForms(t, pg.body)
	if len(forms) != 4 {
		t.Fatalf("%d forms, want the two copies, the group and Heat ENG", len(forms))
	}
	if !strings.Contains(forms[0].tag, "Scarica questa copia") || !strings.Contains(forms[2].tag, ">Scarica<") {
		t.Fatalf("forms: %q / %q", forms[0].tag, forms[2].tag)
	}
	// The best copy (more seeders) leads, and is the first of the detail.
	if forms[0].fields.Get("release") != forms[2].fields.Get("release") || forms[1].fields.Get("release") == forms[0].fields.Get("release") {
		t.Fatalf("the copies: %v %v %v", forms[0].fields, forms[1].fields, forms[2].fields)
	}
	sendForm(t, e, pg, forms[1], true)
	got := b.fetchedCopy()
	if len(got) != 1 || got[0].Indexer != "alpha" {
		t.Errorf("fetched %v, want the copy of alpha", got)
	}
}

// The catalog sorts by its headings (message 470): a click read from the
// markup, the second one turns the direction, the filters stay with the
// sort and the sort with the filters; a sort not known is the order of
// today (the ones that can be added first).
func TestCatalogColumnsSort(t *testing.T) {
	f := &fakeAdmin{}
	e := ixEnv(t, f, "prowlarr")
	pg := ixDone(t, e, ixSend(t, e, openPage(t, e, "/indexers", nil), "Scarica il catalogo", nil))
	names := func(page string) []string {
		var out []string
		cat := page[strings.Index(page, `class="ixtable ixcatalog"`):]
		for _, m := range regexp.MustCompile(`<th scope="row">([^<]*)<span class="ixdef"><code>`).FindAllStringSubmatch(cat, -1) {
			out = append(out, m[1])
		}
		return out
	}
	today := names(pg.body)
	head := func(page, key string) string {
		t.Helper()
		m := regexp.MustCompile(`<a href="([^"]*)" data-sort="` + key + `">`).FindStringSubmatch(page)
		if m == nil {
			t.Fatalf("no heading %q", key)
		}
		return resolveIn(t, "/indexers", page, html.UnescapeString(m[1]))
	}
	byName := body(e.get(head(pg.body, "nome")))
	asc := names(byName)
	if !slices.IsSortedFunc(asc, func(a, b string) int { return strings.Compare(strings.ToLower(a), strings.ToLower(b)) }) || len(asc) != len(today) {
		t.Errorf("by name: %q", asc)
	}
	if !strings.Contains(byName, `<th scope="col" aria-sort="ascending"><a href=`) {
		t.Error("the heading does not say the sort")
	}
	desc := names(body(e.get(head(byName, "nome"))))
	if want := slices.Clone(asc); !slices.Equal(desc, func() []string { slices.Reverse(want); return want }()) {
		t.Errorf("the second click: %q, want %q reversed", desc, asc)
	}
	// The filter form keeps the sort; the headings keep the filters.
	if !strings.Contains(byName, `<input type="hidden" name="ordina" value="nome"><input type="hidden" name="verso" value="su">`) {
		t.Error("the filter form loses the sort")
	}
	filtered := body(e.get("/indexers?italiano=1&ordina=nome&verso=su"))
	if h := head(filtered, "tipo"); !strings.Contains(h, "italiano=1") {
		t.Errorf("the heading loses the filter: %q", h)
	}
	if got := names(body(e.get("/indexers?ordina=boh&verso=giu"))); !slices.Equal(got, today) {
		t.Errorf("an unknown sort: %q, want %q", got, today)
	}
}

// The leechers of a group in «Cerca torrent» are the most of its copies, as
// the seeders, read from the markup (message 485); none given by any copy
// is a dash.
func TestBrowseGroupHasTheMostLeechers(t *testing.T) {
	n := func(v int) *int { return &v }
	same := func(ix, title string, seeders int, leechers *int) indexer.Release {
		r := secretRel(ix, title, "")
		r.Seeders, r.Leechers, r.GUID = seeders, leechers, r.GUID+"&ix="+ix
		return r
	}
	b := newFakeBrowser(t,
		browseGroup{okStatus("alpha"), []indexer.Release{same("alpha", "Heat 1995 ITA 1080p", 9, n(2)), same("alpha", "Ronin 1998 ITA 1080p", 4, nil)}},
		browseGroup{okStatus("beta"), []indexer.Release{same("beta", "Heat 1995 ITA 1080p", 3, n(7)), same("beta", "Ronin 1998 ITA 1080p", 2, nil)}})
	e := getEnv(t, b, &addClient{fakeDownloads: &fakeDownloads{}})
	pg := dlSearchPage(t, e, b)
	rows := regexp.MustCompile(`(?s)<tr class="ctrow.*?</tr>`).FindAllString(pg.body, -1)
	if len(rows) != 2 {
		t.Fatalf("%d rows, want 2:\n%s", len(rows), pg.body)
	}
	cell := regexp.MustCompile(`<td class="c-leecher[^"]*">([^<]*)</td>`)
	got := map[string]string{}
	for _, row := range rows {
		m := cell.FindStringSubmatch(row)
		if m == nil {
			t.Fatalf("no cell of the leechers:\n%s", row)
		}
		for _, title := range []string{"Heat", "Ronin"} {
			if strings.Contains(row, title+" ") {
				got[title] = m[1]
			}
		}
	}
	if got["Heat"] != "7" || got["Ronin"] != "—" {
		t.Errorf("leechers of the groups = %q, want Heat 7 (the most, not of its lead) and Ronin a dash", got)
	}
}

// The copies of one request (message 490): the copy of Il Corallo Blu of a
// grab sent is that grab's torrent (same info hash), so it is «già inviata»
// with no button, as the copy with the grab's release ID; a copy of the
// torrent of a replaced grab keeps «Usa questa» back to it (D40) only on the
// row with the grab's release ID, one button for the torrent; a copy with
// no hash keeps its button, with a note of the copy it may be.
func TestReleaseCopiesOfAGrabByHash(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	ctx := context.Background()
	const mirHash, nahomHash = "0e087e5c98054f8f97aa615d6e414c8ae288edfd", "537aee7f46d9a1910ef7e64060776c264645cdb4"
	row := func(id, status, title, ixs string, size int64, seeders int, hash string) store.FoundRelease {
		ix, _, _ := strings.Cut(ixs, ",")
		return store.FoundRelease{ReleaseID: id, Status: status, Title: title, Indexer: ix, Indexers: ixs, Size: size, Seeders: seeders,
			Score: 100, InfoHash: hash, FoundAt: e.now}
	}
	const acc, rej = store.FoundAccepted, store.FoundRejected
	if err := e.st.ReplaceFound(ctx, r.ID, 0, 0, []store.FoundRelease{
		row("nahom-lime", acc, "Wake Up Dead Man 2025 4K HDR DV 2160p WEBDL Ita Eng x265 NAHOM", "LagoTorrents", 22_430_466_703, 173, ""),
		row("mir-alfa", acc, "Wake Up Dead Man 2025 2160p H265 iTA EnG MONCrew", "Alfa", 9_250_607_936, 153, ""),
		row("mir-lime", acc, "Wake Up Dead Man (2025) 2160p H265 iTA EnG MONCrew", "LagoTorrents", 9_287_866_777, 134, ""),
		row(mirHash, acc, "Wake Up Dead Man 2025 2160p H265 iTA EnG MONCrew", "Il Corallo Blu · integrato", 9_287_866_777, 4, mirHash),
		row("nahom-alfa", rej, "Wake.Up.Dead.Man.2025.4K.HDR.DV.2160p.WEBDL.Ita.Eng.x265-NAHOM", "Alfa", 22_467_188_673, 60, ""),
		row(nahomHash, rej, "Wake Up Dead Man 2025 4K HDR DV 2160p WEBDL Ita Eng x265 NAHOM", "Il Corallo Blu · integrato", 22_430_466_703, 3, nahomHash),
	}); err != nil {
		t.Fatal(err)
	}
	for _, g := range []store.Grab{
		{RequestID: r.ID, ReleaseID: "nahom-alfa", InfoHash: nahomHash, Title: "NAHOM", Indexer: "Alfa", Method: "torrent", State: store.GrabReplaced},
		{RequestID: r.ID, ReleaseID: "mir-alfa", InfoHash: mirHash, Title: "MONCrew", Indexer: "Alfa", Method: "torrent", State: store.GrabImported},
	} {
		if _, err := e.st.AddGrab(ctx, g); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"nahom-alfa", nahomHash} {
		if err := e.st.Discard(ctx, r.ID, id, "NAHOM", "sostituito a mano da un torrent scelto a mano"); err != nil {
			t.Fatal(err)
		}
	}
	listPath := fmt.Sprintf("/richieste/%d/release", r.ID)
	page := body(e.get(listPath))
	var mir, nahom string
	for _, row := range relRows(page) {
		switch {
		case strings.Contains(row, "MONCrew"):
			mir = row
		case strings.Contains(row, "NAHOM"):
			nahom = row
		}
	}
	if mir == "" || nahom == "" {
		t.Fatalf("no row of the two groups:\n%s", page)
	}
	buttons := func(markup string) []string {
		var got []string
		for _, f := range formsIn(markup, listPath, page) {
			if f.values.Get("release") != "" {
				got = append(got, f.values.Get("release")+"="+f.label)
			}
		}
		slices.Sort(got)
		return slices.Compact(got)
	}
	// MONCrew: the grab is imported; its copy on Il Corallo Blu is the same
	// torrent, never sent again. LagoTorrents, with no hash, may be another.
	if got, want := buttons(mir), []string{"mir-lime=Usa questa copia"}; !slices.Equal(got, want) {
		t.Errorf("buttons of MONCrew %q, want %q:\n%s", got, want, mir)
	}
	if n := strings.Count(mir, "già inviata: importato"); n < 2 {
		t.Errorf("MONCrew says «già inviata: importato» %d times, want the copy of Alfa and of Il Corallo Blu:\n%s", n, mir)
	}
	if !strings.Contains(mir, "forse lo stesso torrent di Alfa, Il Corallo Blu · integrato (già inviata: importato)") {
		t.Errorf("the copy of LagoTorrents has no note:\n%s", mir)
	}
	// NAHOM: the grab is replaced; one button back to it, on its own row
	// (LagoTorrents leads the group: its «Usa questa» is the row's).
	if got, want := buttons(nahom), []string{"nahom-alfa=Accetta comunque questa copia", "nahom-lime=Usa questa", "nahom-lime=Usa questa copia"}; !slices.Equal(got, want) {
		t.Errorf("buttons of NAHOM %q, want %q:\n%s", got, want, nahom)
	}
	if n := strings.Count(nahom, "già inviata: sostituito"); n < 2 {
		t.Errorf("NAHOM says «già inviata: sostituito» %d times, want the copy of Alfa and of Il Corallo Blu:\n%s", n, nahom)
	}
	if !strings.Contains(nahom, "forse lo stesso torrent di Alfa, Il Corallo Blu · integrato (già inviata: sostituito)") {
		t.Errorf("the copy of LagoTorrents has no note:\n%s", nahom)
	}
}
