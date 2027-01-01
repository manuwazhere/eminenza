package web

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/search"
	"github.com/manuwazhere/eminenza/internal/store"
)

// savedAs are the rows of a report as requests.foundOf saves them: the
// ranked ones with the note and the code of a rejection, then the ones the
// filters left out with theirs.
func savedAs(rep search.Report, now func(store.FoundRelease) store.FoundRelease) []store.FoundRelease {
	var out []store.FoundRelease
	for _, d := range rep.Decisions {
		f := store.FoundRelease{ReleaseID: d.ID, Status: store.FoundAccepted, Title: d.Name, Size: d.Size, Seeders: d.Seeders, Score: d.Score, Quality: d.Quality}
		if !d.Accepted() {
			f.Status, f.Reason, f.ReasonCode = store.FoundRejected, d.RejectNote(), d.RejectCode()
		}
		out = append(out, now(f))
	}
	for _, u := range rep.Unmatched {
		out = append(out, now(store.FoundRelease{ReleaseID: u.ID(), Status: store.FoundFiltered, Reason: u.Reason, ReasonCode: string(u.Code), Title: u.Title, Size: u.Size}))
	}
	return out
}

var reTagInRow = regexp.MustCompile(`<span class="tag [^"]*">[^<]*</span>`)

// «Release trovate» in three tones (messages 424 and 426): one badge per
// row, green for the accepted, yellow for what one may want by hand
// (scartata prima, a source not allowed), muted red for the rest (not
// Italian, the wrong episode); «Accetta comunque» amber only on the
// yellow ones, and the reason of a discard under its badge, once.
func TestReleaseRowsInThreeTones(t *testing.T) {
	p, err := scoring.Load("", 1)
	if err != nil {
		t.Fatal(err)
	}
	const gib = 1 << 30
	rel := func(title, hash string) indexer.Release {
		return indexer.Release{Title: title, InfoHash: hash40(hash), Size: 8 * gib, Seeders: 9}
	}
	rels := []indexer.Release{
		rel("Chernobyl.S01.iTALiAN.1080p.WEB-DL.x264-OK", "ok"),
		rel("Chernobyl.S01.iTALiAN.1080p.WEB-DL.x264-PRIMA", "prima"),
		rel("Chernobyl.S01.iTALiAN.720p.WEB-DL.x264-ESCL", "escl"),
		rel("Chernobyl.S01.1080p.WEB-DL.ENG.x264-ENG", "eng"),
		rel("Chernobyl.S01.iTALiAN.720p.HDTV.x264-TV", "tv"),
		rel("Chernobyl.S02E03.iTALiAN.1080p.WEB-DL.x264-EP", "ep"),
	}
	// ESCL discarded before the search (the search says so), PRIMA after it.
	rep := search.Evaluate(rels, []string{"Chernobyl"}, "en", indexer.Query{TV: true, Season: 1}, p,
		search.Options{SeasonEpisodes: 5, Excluded: map[string]bool{rels[2].ID(): true}})
	e := newEnv(t)
	r := e.addShow()
	ctx := context.Background()
	if err := e.st.ReplaceFound(ctx, r.ID, 1, 0, savedAs(rep, func(f store.FoundRelease) store.FoundRelease { f.FoundAt = e.now; return f })); err != nil {
		t.Fatal(err)
	}
	const blocked = "download bloccato: nessuna fonte da 9 ore"
	for _, d := range []indexer.Release{rels[1], rels[2]} {
		if err := e.st.Discard(ctx, r.ID, d.ID(), d.Title, blocked); err != nil {
			t.Fatal(err)
		}
	}
	listPath := fmt.Sprintf("/richieste/%d/release", r.ID)
	w := e.get(listPath + "?stagione=1")
	mustStatus(t, w, http.StatusOK)
	page := body(w)

	cases := []struct {
		title, badge string
		amber        bool   // the button of the row is amber
		button       string // its label
	}{
		{rels[0].Title, `<span class="tag tone-ok">accettata</span>`, true, "Usa questa"},
		{rels[1].Title, `<span class="tag tone-maybe">scartata prima</span>`, true, "Usa questa"},
		{rels[2].Title, `<span class="tag tone-maybe">scartata prima</span>`, true, "Accetta comunque"},
		{rels[3].Title, `<span class="tag tone-no">scartata</span>`, false, "Accetta comunque"},
		{rels[4].Title, `<span class="tag tone-maybe">scartata</span>`, true, "Accetta comunque"},
		{rels[5].Title, `<span class="tag tone-no">esclusa</span>`, false, "Accetta comunque"},
	}
	for _, c := range cases {
		row := rowOf(t, page, c.title)
		if tags := reTagInRow.FindAllString(row, -1); len(tags) != 1 || tags[0] != c.badge {
			t.Errorf("%s: badges %q, want only %s", c.title, tags, c.badge)
		}
		forms := formsIn(releaseCell(t, page, c.title), listPath, page)
		if len(forms) != 1 || forms[0].label != c.button {
			t.Errorf("%s: forms %+v, want «%s»", c.title, forms, c.button)
			continue
		}
		amber := strings.Contains(row, `<button class="btn small primary" type="submit">`+c.button+`</button>`)
		plain := strings.Contains(row, `<button class="btn small" type="submit">`+c.button+`</button>`)
		if amber != c.amber || plain == c.amber {
			t.Errorf("%s: «%s» amber %v, want %v", c.title, c.button, amber, c.amber)
		}
	}
	// The reason of the discard under «scartata prima», once: not the
	// sentence of the search that only says it was discarded, nor the old
	// note.
	for _, title := range []string{rels[1].Title, rels[2].Title} {
		row := rowOf(t, page, title)
		if !strings.Contains(row, `<span class="sub">`+blocked+`</span>`) || strings.Contains(row, "in precedenza") {
			t.Errorf("%s: %q, want the reason of the discard once", title, row)
		}
	}
	// The reason of the search stays under the others.
	if row := rowOf(t, page, rels[3].Title); !strings.Contains(row, `<span class="sub">punteggio`) {
		t.Errorf("not Italian: %q, want its reason", row)
	}
}

// The colours are tokens of theme.css: the badges use them, never a colour
// of their own (message 424).
func TestToneBadgesUseTheTokensOfTheTheme(t *testing.T) {
	e := newEnv(t)
	css := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(body(e.get("/static/app.css")), "")
	theme := body(e.get("/static/theme.css"))
	for sel, want := range map[string]string{".tag.tone-ok": "var(--ok)", ".tag.tone-maybe": "var(--warn)", ".tag.tone-no": "var(--no)"} {
		if v := lastDecl(css, sel, "background"); v != want {
			t.Errorf("%s: background %q, want %s", sel, v, want)
		}
	}
	if v := lastDecl(css, ".tag.tone-no", "color"); v != "var(--no-ink)" {
		t.Errorf(".tag.tone-no: color %q, want var(--no-ink)", v)
	}
	for _, tok := range []string{"--no:", "--no-ink:"} {
		if !strings.Contains(theme, tok) {
			t.Errorf("theme.css has no %s", tok)
		}
	}
}

// «Risolvi…» of the row of a season (message 424 point 1): amber as «Usa
// questa», words and border, never a fill.
func TestResolveOfTheSeasonRowIsAmber(t *testing.T) {
	e, r, gs := failedShow(t, "Chernobyl S01-S02 ITA")
	page := body(e.get("/titolo/tv/87108"))
	row := reSeasonRow.FindStringSubmatch(page)
	want := fmt.Sprintf(`<a class="btn small primary" href="richieste/%d/import/risolvi?grab=%d">Risolvi…`, r.ID, gs[0].ID)
	if row == nil || !strings.Contains(row[1], want) {
		t.Fatalf("row of season 1 = %v, want %s", row, want)
	}
	css := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(body(e.get("/static/app.css")), "")
	if v := lastDecl(css, ".btn.primary", "background"); v != "transparent" {
		t.Errorf(".btn.primary: background %q, want transparent", v)
	}
}

// A row saved before schema 26 has no code (message 429): its badge is
// grey, «non lo so», never the red of a reason known to be final, and
// «Accetta comunque» is not amber; the rows with a code keep their tone.
func TestOldRowsWithNoCodeAreGrey(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	ctx := context.Background()
	rows := []store.FoundRelease{
		{ReleaseID: "vecchia-scartata", Status: store.FoundRejected, Reason: "punteggio -9900 sotto la soglia 1", Title: "Il.Nome.Della.Rosa.1986.1080p-ENG", Size: 3 << 30, Score: -9900, FoundAt: e.now},
		{ReleaseID: "vecchia-esclusa", Status: store.FoundFiltered, Reason: "anno 1990 fuori da 1985-1987", Title: "Il.Nome.Della.Rosa.1990.1080p.ITA", Size: 3 << 30, FoundAt: e.now},
		{ReleaseID: "nuova-rossa", Status: store.FoundRejected, Reason: "punteggio -9900 sotto la soglia 1", ReasonCode: "score_non_ita", Title: "The.Name.Of.The.Rose.1986.720p-ENG", Size: 3 << 30, Score: -9900, FoundAt: e.now},
	}
	if err := e.st.ReplaceFound(ctx, r.ID, 0, 0, rows); err != nil {
		t.Fatal(err)
	}
	listPath := fmt.Sprintf("/richieste/%d/release", r.ID)
	page := body(e.get(listPath))
	for title, badge := range map[string]string{
		rows[0].Title: `<span class="tag tone-old">scartata</span>`,
		rows[1].Title: `<span class="tag tone-old">esclusa</span>`,
		rows[2].Title: `<span class="tag tone-no">scartata</span>`,
	} {
		row := rowOf(t, page, title)
		if tags := reTagInRow.FindAllString(row, -1); len(tags) != 1 || tags[0] != badge {
			t.Errorf("%s: badges %q, want only %s", title, tags, badge)
		}
		forms := formsIn(releaseCell(t, page, title), listPath, page)
		if len(forms) != 1 || forms[0].label != "Accetta comunque" || strings.Contains(row, `<button class="btn small primary"`) {
			t.Errorf("%s: forms %+v, want «Accetta comunque», not amber", title, forms)
		}
	}
	css := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(body(e.get("/static/app.css")), "")
	if v := lastDecl(css, ".tag.tone-old", "color"); v != "var(--muted)" {
		t.Errorf(".tag.tone-old: color %q, want var(--muted)", v)
	}
	if v := lastDecl(css, ".tag.tone-old", "background"); v != "" {
		t.Errorf(".tag.tone-old: background %q, want none (grey, no fill)", v)
	}
}
