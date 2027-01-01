package web

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

var reCell = regexp.MustCompile(`(?s)<td[^>]*>(.*?)</td>`)

// handCells are the cells of the row of the torrent added by hand, from the
// markup: quality, size, seeders, leechers, points.
func handCells(t *testing.T, page string) []string {
	t.Helper()
	i := strings.Index(page, `<span class="reltitle">`+handTitle)
	if i < 0 {
		t.Fatalf("no hand row:\n%s", page)
	}
	row := page[i:]
	row = row[:strings.Index(row, "</tr>")]
	var out []string
	for _, m := range reCell.FindAllStringSubmatch(row, 5) {
		out = append(out, strings.TrimSpace(m[1]))
	}
	return out
}

// With no copy in the search, the row of a torrent added by hand has the
// points of its name by the rules of the search (the profile, the original
// language and the Italian titles of the request; message 488), and no
// mark of the limit: that needs a search.
func TestHandRowHasThePointsOfItsName(t *testing.T) {
	b := newFakeBrowser(t)
	e, client := newOriginEnv(t, &fakeOrigins{})
	e.srv.opt.TorrentBrowser = b
	rp := e.handReplacing(client, false)
	page := body(e.get(fmt.Sprintf("/richieste/%d/release", rp.r.ID)))
	want := requests.AnnotateOriginal(indexer.Release{Title: handTitle}, b.profile, rp.r.OriginalLanguage, requests.ItalianTitles(rp.r))
	if want.Score == 0 {
		t.Fatalf("the name scores 0: the test says nothing")
	}
	cells := handCells(t, page)
	if len(cells) < 5 || cells[4] != strconv.Itoa(want.Score) || cells[0] != want.Quality || strings.Contains(cells[1], "sopra il limite") {
		t.Errorf("cells = %q, want quality %q and points %d", cells, want.Quality, want.Score)
	}
}

// Without the service of the search the points stay «—».
func TestHandRowWithoutTheServiceHasNoPoints(t *testing.T) {
	e, client := newOriginEnv(t, &fakeOrigins{})
	rp := e.handReplacing(client, false)
	if cells := handCells(t, body(e.get(fmt.Sprintf("/richieste/%d/release", rp.r.ID)))); len(cells) < 5 || cells[4] != "—" {
		t.Errorf("cells = %q, want «—» for the points", cells)
	}
}

// With a copy confirmed by its hash, the points, the quality, the codec and
// the limit are the ones the search gave the copy, not computed again.
func TestHandRowHasThePointsOfItsCopy(t *testing.T) {
	e, client := newOriginEnv(t, &fakeOrigins{})
	e.srv.opt.TorrentBrowser = newFakeBrowser(t)
	rp := e.handReplacing(client, false)
	copyRow := store.FoundRelease{ReleaseID: hash40("c"), InfoHash: hash40("c"), Status: store.FoundAccepted, Title: "Rosa.Copia.1986.2160p.ITA.x265", Indexers: "Isola",
		Indexer: "Isola", Size: 9 << 30, Seeders: 4, Score: 77, Quality: "WEBDL-2160p", Codec: "x265", OverLimit: true}
	if err := e.st.ReplaceFound(context.Background(), rp.r.ID, 0, 0, []store.FoundRelease{copyRow}); err != nil {
		t.Fatal(err)
	}
	page := body(e.get(fmt.Sprintf("/richieste/%d/release", rp.r.ID)))
	cells := handCells(t, page)
	if len(cells) < 5 || cells[4] != "77" || cells[0] != "WEBDL-2160p" || !strings.Contains(cells[1], "sopra il limite") {
		t.Errorf("cells = %q, want the ones of the copy", cells)
	}
	if sub := handSub(t, page); !strings.Contains(sub, "· x265") {
		t.Errorf("sub = %q, want the codec of the copy", sub)
	}
}

// The badge «a mano» is a badge of the column as the others (the same
// element and class .tag), in amber: words and frame of --accent-warm,
// never a fill (message 488).
func TestHandBadgeIsAmber(t *testing.T) {
	e, client := newOriginEnv(t, &fakeOrigins{})
	rp := e.handReplacing(client, false)
	page := body(e.get(fmt.Sprintf("/richieste/%d/release", rp.r.ID)))
	i := strings.Index(page, `<span class="reltitle">`+handTitle)
	row := page[i:]
	row = row[:strings.Index(row, "</tr>")]
	if !strings.Contains(row, `<span class="tag tone-hand">a mano</span>`) {
		t.Errorf("hand row without the badge «a mano» in tone-hand:\n%s", row)
	}
	css := body(e.get("/static/app.css"))
	j := strings.Index(css, ".tag.tone-hand {")
	if j < 0 {
		t.Fatal("no rule for .tag.tone-hand")
	}
	rule := css[j : j+strings.Index(css[j:], "}")]
	if !strings.Contains(rule, "color: var(--accent-warm)") || !strings.Contains(rule, "border-color: var(--accent-warm)") || strings.Contains(rule, "background") {
		t.Errorf("rule %q: want words and frame in --accent-warm, no fill", rule)
	}
}
