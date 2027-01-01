package web

import (
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
)

// The compact view of a wide screen hides the category and the grabs with their columns: they go, only when the release has them, in a line of
// their own under the one of a phone (which stays as it was).
func TestBrowseCompactLineHasCategoryAndGrabs(t *testing.T) {
	e0 := time.Now()
	with := browseRel("Alfa", "Heat ITA", 34, 72*time.Hour, e0, 2000)
	with.Categories = []int{2040}
	with.Grabs = intp(12)
	without := browseRel("Alfa", "Heat 2 ITA", 5, 72*time.Hour, e0)
	b := newFakeBrowser(t, browseGroup{okStatus("Alfa"), []indexer.Release{with, without}})
	e := browseEnv(t, b)
	e.now = e0
	pg := openPage(t, e, "/cerca-torrent?q=heat", nil)
	poll := pollOf(t, pg)
	b.openAll()
	done := settle(t, e, pg, poll)
	if !strings.Contains(done.body, `<span class="sub ctmore">Film · 12 grabs</span>`) {
		t.Errorf("no category and grabs in the compact line:\n%s", done.body)
	}
	if n := strings.Count(done.body, `class="sub ctmore"`); n != 1 {
		t.Errorf("%d lines of category and grabs, want 1 (the other release has neither)", n)
	}
}
