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

// A release the search leaves out only because its name, with no year, may
// be a namesake of the show (message 420, K3) is listed right after the
// accepted ones, before the others refused or left out, with its one badge
// «omonima?» (yellow, message 424) and «Accetta comunque» (message 422):
// before, it came after every ranked release and, past the 40th row,
// behind «Mostra tutte».
func TestNamesakeRowsRightAfterTheAccepted(t *testing.T) {
	const title = "Chernobyl.S01E02.ITA.ENG.1080p.WEB-DL-GRP"
	// The reason is the one the search gives, not one written here.
	p, err := scoring.Load("", 1)
	if err != nil {
		t.Fatal(err)
	}
	opts := search.Options{FirstYear: 2019, LastYear: 2019, SeasonEpisodes: 5, KnownEpisodes: []int{1, 2, 3, 4, 5},
		Series:    &search.Series{Episodes: map[int]int{1: 5}, Free: map[int]bool{1: true}, Asked: map[int]bool{1: true}},
		Namesakes: []search.Namesake{{Title: "Chernobyl", Year: 2006, Episodes: map[int]int{1: 8}}}}
	rep := search.Evaluate([]indexer.Release{{Title: title, InfoHash: hash40("n"), Size: 2 << 30, Seeders: 20}},
		[]string{"Chernobyl"}, "en", indexer.Query{TV: true, Season: 1, Episode: 2}, p, opts)
	if len(rep.Unmatched) != 1 || rep.Unmatched[0].Code != search.CodeNamesake {
		t.Fatalf("the search left out %+v, want the release left out for a namesake", rep.Unmatched)
	}
	reason, code := rep.Unmatched[0].Reason, string(rep.Unmatched[0].Code)

	e := newEnv(t)
	r := e.addShow()
	// As the search saves them: the ranked ones first, then the ones left
	// out; more than the rows shown.
	found := []store.FoundRelease{{ReleaseID: "buona", Status: store.FoundAccepted, Title: "Chernobyl.S01.ITA.1080p-GRP", Size: 8 << 30, Seeders: 9, Score: 100, Quality: "1080p", FoundAt: e.now}}
	for i := range releasesShown + 5 {
		found = append(found, store.FoundRelease{ReleaseID: fmt.Sprintf("eng%d", i), Status: store.FoundRejected, Reason: "non italiana (-10000 punti)", ReasonCode: "score_non_ita",
			Title: fmt.Sprintf("Chernobyl.S01E%02d.1080p-ENG%d", i%5+1, i), Size: 1 << 30, Seeders: 50, Score: -10000, Quality: "1080p", FoundAt: e.now})
	}
	found = append(found,
		store.FoundRelease{ReleaseID: "altra", Status: store.FoundFiltered, Reason: `nessun nome cercato nel nome (titolo letto "Chernobyl Diaries")`, ReasonCode: string(search.CodeOtherTitle), Title: "Chernobyl.Diaries.2012.ITA.1080p", Size: 2 << 30, Seeders: 3, FoundAt: e.now},
		store.FoundRelease{ReleaseID: "omonima", Status: store.FoundFiltered, Reason: reason, ReasonCode: code, Title: title, Size: 2 << 30, Seeders: 20, FoundAt: e.now})
	if err := e.st.ReplaceFound(context.Background(), r.ID, 1, 0, found); err != nil {
		t.Fatal(err)
	}
	listPath := fmt.Sprintf("/richieste/%d/release", r.ID)
	w := e.get(listPath + "?stagione=1")
	mustStatus(t, w, http.StatusOK)
	page := body(w)
	var titles []string
	for _, m := range regexp.MustCompile(`<span class="reltitle">([^<]*)</span>`).FindAllStringSubmatch(page, -1) {
		titles = append(titles, m[1])
	}
	if len(titles) < 3 || titles[0] != "Chernobyl.S01.ITA.1080p-GRP" || titles[1] != title || !strings.HasSuffix(titles[2], "-ENG0") {
		t.Fatalf("rows = %q, want the accepted, the namesake, then the others", titles[:min(len(titles), 4)])
	}
	if n := strings.Count(page, `>omonima?</span>`); n != 1 {
		t.Errorf("%d badges «omonima?», want 1", n)
	}
	row := rowOf(t, page, title)
	mustContainStr(t, row, `<td><span class="tag tone-maybe">omonima?</span> <span class="sub">`+reason+`</span></td>`)
	forms := formsIn(releaseCell(t, page, title), listPath, page)
	if len(forms) != 1 || forms[0].label != "Accetta comunque" || forms[0].values.Get("accetta") != "1" || forms[0].values.Get("release") != "omonima" {
		t.Errorf("forms of the row = %+v", forms)
	}
	// The one left out for another reason stays among the others.
	all := body(e.get(listPath + "?stagione=1&tutte=1"))
	if strings.Contains(rowOf(t, all, "Chernobyl.Diaries.2012.ITA.1080p"), "omonima?") {
		t.Error("a release left out for another reason has the tag")
	}
	if strings.Index(all, "Chernobyl.Diaries.2012.ITA.1080p") < strings.Index(all, "-ENG44<") {
		t.Error("a release left out for another reason moved up")
	}
}

// rowOf is the markup of the row of the release title.
func rowOf(t *testing.T, page, title string) string {
	t.Helper()
	i := strings.Index(page, `<span class="reltitle">`+title+`</span>`)
	if i < 0 {
		t.Fatalf("no row for %q", title)
	}
	rest := page[i:]
	return rest[:strings.Index(rest, "</tr>")]
}
