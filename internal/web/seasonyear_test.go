package web

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/store"
)

// The year a season came out is beside its number (message 593, 2): the date
// of the season, or of its first episode with one; nothing without a date.
func TestTheYearIsBesideTheSeason(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newEnv(t)
	if _, _, err := e.st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 87108, Title: "Chernobyl", Year: 2019}, []store.Item{{Season: 1}, {Season: 2}, {Season: 3}, {Season: 12}}); err != nil {
		t.Fatal(err)
	}
	reqs, err := e.st.Requests(ctx)
	if err != nil || len(reqs) != 1 {
		t.Fatal(reqs, err)
	}
	id := reqs[0].ID
	day := func(y int) time.Time { return time.Date(y, 1, 1, 0, 0, 0, 0, time.UTC) }
	for _, sn := range []struct {
		n     int
		air   time.Time
		first time.Time
	}{{1, day(2016), day(2015)}, {2, time.Time{}, day(2018)}, {3, time.Time{}, time.Time{}}, {12, day(2030), day(2030)}} {
		eps := []store.Episode{{RequestID: id, Season: sn.n, Episode: 1}, {RequestID: id, Season: sn.n, Episode: 2, AirDate: sn.first}}
		if err := e.st.ReplaceSeason(ctx, id, sn.n, sn.air, eps, day(2026)); err != nil {
			t.Fatal(err)
		}
	}
	page := body(e.get("/titolo/tv/87108"))
	year := func(n, y int) string {
		return fmt.Sprintf(`<th scope="row"><span class="sr">stagione </span>%d<span class="sr">,</span> <span class="syear">%d</span></th>`, n, y)
	}
	for _, want := range []string{year(1, 2016), year(2, 2018), `<th scope="row">3</th>`, year(12, 2030)} {
		if !strings.Contains(page, want) {
			t.Errorf("the page does not have %s", want)
		}
	}
	if strings.Contains(page, `<span class="syear">1</span>`) || strings.Count(page, `class="syear"`) != 3 {
		t.Error("a year for a season with no date")
	}
}
