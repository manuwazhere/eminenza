package web

import (
	"context"
	"fmt"
	"html"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

// realWestworld is the request of message 597: the pack S01-04 in the library
// for its four seasons, downloaded for the 1 from a site whose release has no
// info hash. The search of the 1 accepted it, with a copy of its torrent on
// another site; the ones of the 2 and the 4 only left that copy out, past the
// rows the page shows; the one of the 3 found nothing of it.
func realWestworld(t *testing.T) (l *largerUse, hash string) {
	t.Helper()
	ctx := context.Background()
	l, pack, old := westworld(t, store.GrabImported, false)
	hash = pack.InfoHash
	const guid = "guid:https://uno.example/info/1"
	old.State = store.GrabReplaced
	pack.State = store.GrabReplaced
	for _, g := range []store.Grab{old, pack} {
		if err := l.st.UpdateGrab(ctx, g); err != nil {
			t.Fatal(err)
		}
	}
	for n := 1; n <= 4; n++ {
		g := store.Grab{RequestID: l.req.ID, Season: n, ReleaseID: guid, InfoHash: hash, Title: sharedPackTitle, Quality: "WEBDL-1080p", Size: 24, Score: 100, Method: "manual"}
		if n == 1 {
			g.Indexer = "Uno"
		}
		got, err := l.st.AddGrab(ctx, g)
		if err != nil {
			t.Fatal(err)
		}
		got.State = store.GrabImported
		if err := l.st.UpdateGrab(ctx, got); err != nil {
			t.Fatal(err)
		}
	}
	other := func(n, i int, status string) store.FoundRelease {
		return store.FoundRelease{Status: status, ReleaseID: fmt.Sprintf("http://due/%d-%d", n, i), Title: fmt.Sprintf("Chernobyl.S%02d.ITA.1080p-G%d", n, i), Indexer: "Due", Indexers: "Due", Size: int64(100 + i), Seeders: 5 + i, Score: 100, Quality: "WEBDL-1080p", Codec: "H.264", FoundAt: l.now}
	}
	renamed := store.FoundRelease{Status: store.FoundFiltered, ReasonCode: "wrong_episode", Reason: "un'altra puntata", ReleaseID: hash, Title: "Chernobyl Dove Tutto E Concesso S01 04 FULL SERIES", Indexer: "Tre", Indexers: "Tre", Size: 24, Seeders: 20, FoundAt: l.now}
	for n := 1; n <= 4; n++ {
		found := []store.FoundRelease{other(n, 0, store.FoundAccepted)}
		if n == 1 {
			ok := renamed
			ok.Status, ok.Reason, ok.ReasonCode, ok.InfoHash, ok.Score, ok.Quality = store.FoundAccepted, "", "", hash, 100, "Unknown"
			found = append(found, store.FoundRelease{Status: store.FoundAccepted, ReleaseID: guid, Title: sharedPackTitle, Indexer: "Uno", Indexers: "Uno", Size: 25, Seeders: 1, Score: 100, Quality: "WEBDL-1080p", Codec: "HEVC", Details: "https://uno.example/info/1", FoundAt: l.now}, ok)
		}
		for i := 1; i < 60; i++ {
			found = append(found, other(n, i, store.FoundRejected))
		}
		if n == 2 || n == 4 {
			found = append(found, renamed)
		}
		if err := l.st.ReplaceFound(ctx, l.req.ID, n, 0, found); err != nil {
			t.Fatal(err)
		}
	}
	return l, hash
}

// saysInUse reports whether the cell of a release says it is in use, with its
// state in plain words.
func saysInUse(cell, state string) bool {
	return strings.Contains(cell, `<span class="tag tone-ok">in uso</span>`) && strings.Contains(cell, `<span class="sub">`+state+`</span>`)
}

var reCopies = regexp.MustCompile(`(?s)<ul>.*?</ul>`)

var reTags = regexp.MustCompile(`(?s)<[^>]*>`)

// packRows are the texts of the rows of the pack in a list, whatever its name,
// with where they are.
func packRows(page string) (out []string, at []int) {
	for i, row := range relRows(page) {
		if strings.Contains(row, "Dove.Tutto") || strings.Contains(row, "FULL SERIES") {
			out, at = append(out, strings.Join(strings.Fields(html.UnescapeString(reTags.ReplaceAllString(reCopies.ReplaceAllString(row, ""), " "))), " ")), append(at, i)
		}
	}
	return out, at
}

func TestTheDownloadInUseIsAlwaysInSight(t *testing.T) {
	t.Parallel()
	l, _ := realWestworld(t)
	for n, c := range map[int]struct {
		at             int
		indexers, copy string
	}{
		1: {1, "Uno, Tre · HEVC", "2 copie"}, // accepted: at its place, once
		2: {0, "Uno, Tre · HEVC", ""},        // left out past the fortieth
		3: {0, "Uno · HEVC", ""},             // not found
		4: {0, "Uno, Tre · HEVC", ""},
	} {
		path := fmt.Sprintf("/richieste/%d/release?stagione=%d&episodio=0", l.req.ID, n)
		rows, at := packRows(body(l.get(path)))
		if len(rows) != 1 || at[0] != c.at {
			t.Fatalf("season %d: the pack at %v, want once at %d:\n%s", n, at, c.at, strings.Join(rows, "\n"))
		}
		for _, want := range []string{sharedPackTitle, c.indexers, "WEBDL-1080p", "100 punti", " in uso ", "in uso per tutte e 4", "in libreria", c.copy} {
			if !strings.Contains(rows[0], want) {
				t.Errorf("season %d: the row lacks %q:\n%s", n, want, rows[0])
			}
		}
		for _, no := range []string{"non più in elenco", "scartata", "un'altra puntata", "accettata", "importato", "Usa questa", "Accetta comunque"} {
			if strings.Contains(rows[0], no) {
				t.Errorf("season %d: the row says %q:\n%s", n, no, rows[0])
			}
		}
		// Whatever the sort, and with every row, it is there, once.
		for _, s := range releaseSorts {
			for _, more := range []string{"&verso=su", "&verso=giu", "&tutte=1"} {
				if rows, _ := packRows(body(l.get(path + "&ordina=" + s.Key + more))); len(rows) != 1 {
					t.Errorf("season %d by %s%s: %d rows of the pack", n, s.Key, more, len(rows))
				}
			}
		}
	}
}

// The words of the state are the ones of the download in use alone: one that
// failed keeps its own, a replaced one or one gone from the downloads is not
// in use.
func TestTheStateOfTheDownloadInUse(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	l, _ := realWestworld(t)
	grabs, err := l.st.Grabs(ctx, l.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	g := grabs[slices.IndexFunc(grabs, func(g store.Grab) bool { return g.Season == 3 })]
	for _, c := range []struct {
		state       store.GrabState
		label, says string
	}{
		{store.GrabDownloading, "in uso", "in download"},
		{store.GrabPartial, "in uso", "in libreria in parte"},
		{store.GrabImportFailed, "in uso", "già inviata: import non riuscito"},
		{store.GrabMissing, "non più in elenco", "già inviata: non più fra i download"},
	} {
		g.State = c.state
		if err := l.st.UpdateGrab(ctx, g); err != nil {
			t.Fatal(err)
		}
		rows, _ := packRows(body(l.get(fmt.Sprintf("/richieste/%d/release?stagione=3&episodio=0", l.req.ID))))
		if len(rows) != 1 || !strings.Contains(rows[0], " "+c.label+" ") || !strings.HasSuffix(rows[0], c.says) {
			t.Errorf("%s: %q", c.state, rows)
		}
	}
}

// On a phone the list is sorted from a menu, sent as the browser does (message
// 597): each entry starts from the direction of the first click on its
// heading, the button beside it turns it round, and «Rifai la ricerca» keeps it.
func TestSortMenuOfAPhone(t *testing.T) {
	t.Parallel()
	l, _ := realWestworld(t)
	path := fmt.Sprintf("/richieste/%d/release?stagione=2&episodio=0&tutte=1", l.req.ID)
	page := body(l.get(path))
	menu := func(page string) string {
		_, m, ok := strings.Cut(page, `<form class="orderbar relsortbar"`)
		if !ok {
			t.Fatal("no menu")
		}
		m, _, _ = strings.Cut(m, "</form>")
		return m
	}
	m := menu(page)
	var keys, labels []string
	for _, o := range regexp.MustCompile(`<option value="([^"]*)"[^>]*>([^<]*)</option>`).FindAllStringSubmatch(m, -1) {
		keys, labels = append(keys, o[1]), append(labels, o[2])
	}
	if got := strings.Join(labels, ", "); got != "Ordine di scelta, Nome, Indexer, Qualità, Dimensione, Seeder, Leecher, Punti, Esito" {
		t.Errorf("entries: %s", got)
	}
	if !strings.Contains(m, `value="" selected`) || strings.Contains(m, `id="verso"`) || !strings.Contains(m, "data-autosubmit") || !strings.Contains(m, "<noscript><button") {
		t.Errorf("the menu in the order of the choice:\n%s", m)
	}
	action := regexp.MustCompile(`action="([^"]*)"`).FindStringSubmatch(m)[1]
	var hidden string
	for _, h := range regexp.MustCompile(`<input type="hidden" name="([^"]*)" value="([^"]*)">`).FindAllStringSubmatch(m, -1) {
		hidden += h[1] + "=" + h[2] + "&"
	}
	for i, k := range keys[1:] {
		got := body(l.get("/" + action + "?" + hidden + "ordina=" + k))
		href := regexp.MustCompile(`<a href="([^"]*)" data-sort="` + k + `">`).FindStringSubmatch(page)
		head := body(l.get("/" + html.UnescapeString(href[1])))
		if g, h := titlesOf(got), titlesOf(head); !slices.Equal(g, h) || len(g) < 60 {
			t.Errorf("%s: the menu gives %d rows, not the ones of the first click on the heading (%d)", k, len(g), len(h))
		}
		m := menu(got)
		if !strings.Contains(m, fmt.Sprintf(`value="%s" selected>%s<`, k, labels[i+1])) {
			t.Errorf("%s is not the chosen entry", k)
		}
		arrow, name, next := "↑", "Verso crescente: passa a decrescente", "verso=giu"
		if releaseSorts[i].Desc {
			arrow, name, next = "↓", "Verso decrescente: passa a crescente", "verso=su"
		}
		b := regexp.MustCompile(`<a class="btn relverso" id="verso" href="([^"]*)" aria-label="([^"]*)"><span aria-hidden="true">([^<]*)<`).FindStringSubmatch(m)
		if b == nil || b[2] != name || b[3] != arrow || !strings.Contains(b[1], next) {
			t.Fatalf("%s: the button of the direction is %q", k, b)
		}
		turned := body(l.get("/" + html.UnescapeString(b[1])))
		if k == "seeder" && titlesOf(turned)[0] == titlesOf(got)[0] {
			t.Error("the button does not turn the list round")
		}
		f, _ := researchForm(t, path, turned)
		if f.values.Get("ordina") != k || !strings.Contains(b[1], "verso="+f.values.Get("verso")) {
			t.Errorf("%s: «Rifai la ricerca» loses the sort: %v", k, f.values)
		}
	}
	css := body(l.get("/static/app.css"))
	_, phone, _ := strings.Cut(css, ".relsortbar { display: none; }")
	for _, rule := range []string{".relsorted thead, .relorder { display: none; }", ".relsortbar { display: flex;"} {
		if !strings.Contains(phone, rule) {
			t.Errorf("the phone lacks %q", rule)
		}
	}
}
