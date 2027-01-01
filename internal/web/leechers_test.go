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

// «Leecher» in «Release trovate» (message 483): the column after «Seeder»,
// with a dash for a release whose indexer gave none (and for the rows saved
// before schema 29); a group has the most leechers of its copies (one
// swarm), each copy its own; the heading sorts, the first click from the
// largest, the ones with none last.
func TestReleaseLeechersColumn(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	n := func(v int) *int { return &v }
	acc := func(id, title, ixs string, size int64, seeders int, leechers *int) store.FoundRelease {
		return store.FoundRelease{ReleaseID: id, Status: store.FoundAccepted, Title: title, Indexers: ixs, Size: size, Seeders: seeders, Leechers: leechers,
			Score: 100, Details: "https://" + id + ".example/pagina", FoundAt: e.now}
	}
	if err := e.st.ReplaceFound(context.Background(), r.ID, 0, 0, []store.FoundRelease{
		acc("uno", "Rosa 1986 ITA 1080p UNO", "Alfa", 4_000_000_000, 30, n(5)),
		acc("due", "Rosa 1986 ITA 1080p UNO", "LagoTorrents", 4_000_000_000, 20, n(11)),
		acc("tre", "Rosa 1986 ITA 2160p TRE", "The Pirate Bay", 9_000_000_000, 8, nil),
		acc("quattro", "Rosa 1986 ITA 720p QUATTRO", "Alfa", 2_000_000_000, 3, n(0)),
	}); err != nil {
		t.Fatal(err)
	}
	listPath := fmt.Sprintf("/richieste/%d/release", r.ID)
	page := body(e.get(listPath))
	head := page[strings.Index(page, "<thead>"):strings.Index(page, "</thead>")]
	if s, l := strings.Index(head, `data-sort="seeder"`), strings.Index(head, `data-sort="leecher">Leecher`); s < 0 || l < s || !strings.Contains(head, `<th scope="col" class="c-leecher"`) {
		t.Fatalf("no «Leecher» heading after «Seeder»:\n%s", head)
	}
	leech := func(page string) []string {
		var out []string
		for _, row := range relRows(page) {
			m := regexp.MustCompile(`<td class="c-leecher">([^<]*)</td>`).FindStringSubmatch(row)
			if m == nil {
				t.Fatalf("a row without the cell of the leechers:\n%s", row)
			}
			out = append(out, m[1])
		}
		return out
	}
	if got := leech(page); !slices.Equal(got, []string{"11", "—", "0"}) {
		t.Errorf("leechers %q, want the most of the group, a dash for none and a zero", got)
	}
	group := relRows(page)[0]
	for _, s := range []string{"Alfa · 3,7 GiB · 30 seeder · 5 leecher", "LagoTorrents · 3,7 GiB · 20 seeder · 11 leecher", "<td>30</td>"} {
		if !strings.Contains(group, s) {
			t.Errorf("the group lacks %q:\n%s", s, group)
		}
	}
	m := regexp.MustCompile(`<a href="([^"]*)" data-sort="leecher">`).FindStringSubmatch(page)
	if m == nil {
		t.Fatal("the heading of the leechers has no link")
	}
	down := body(e.get(resolveIn(t, listPath, page, html.UnescapeString(m[1]))))
	if got := leech(down); !slices.Equal(got, []string{"11", "0", "—"}) {
		t.Errorf("the first click: %q, want the largest first and none last", got)
	}
	m = regexp.MustCompile(`<a href="([^"]*)" data-sort="leecher">`).FindStringSubmatch(down)
	up := body(e.get(resolveIn(t, listPath, down, html.UnescapeString(m[1]))))
	if got := leech(up); !slices.Equal(got, []string{"—", "0", "11"}) {
		t.Errorf("the second click: %q", got)
	}
}
