package requests

import (
	"fmt"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/schedule"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// The pack of a season is searched while an indexer is silent, then TMDB adds
// episodes: the season is not over any more and its pack is not searched again.
// That old silence does not hold the release over the limit for the missing
// episodes, once every indexer answers their searches.
func TestTheOldSilenceOfASeasonDoesNotHoldTheLastChoice(t *testing.T) {
	t.Parallel()
	for _, silent := range []bool{false, true} {
		w := newWorld(t, 4, 4)
		w.svc.Bands = func(string) schedule.Policy { return WaitBands }
		w.st.SetClock(func() time.Time { return w.now })
		put := func(title string, first, last int, size float64) {
			r := rel(title, gibs(size), 10)
			var files []string
			for e := first; e <= last; e++ {
				files = append(files, fmt.Sprintf("Serie.Finta.S01E%02d.mkv", e))
			}
			w.ix.payloads[title] = indexer.Payload{Torrent: torrentWith(title, files)}
			r.InfoHash = ""
			w.site = append(w.site, r)
		}
		one := func(e int) { put(fmt.Sprintf("Serie.Finta.S01E%02d.ITA.720p.WEB-DL.x264-ONE", e), e, e, 1) }
		statuses := func(silent bool) {
			w.ix.statuses = []indexer.Status{{Indexer: "fake", Planned: 1, Done: 1}, {Indexer: "MagnetoDue", Planned: 1, Done: 1}}
			if silent {
				w.ix.statuses[1] = indexer.Status{Indexer: "MagnetoDue", Planned: 1, Timeout: time.Minute}
			}
		}
		one(1)
		one(2)
		one(3)
		statuses(silent)
		if _, err := w.svc.Process(ctx, w.req.ID, false); err != nil {
			t.Fatal(err)
		}
		statuses(false) // from now on everybody answers

		// TMDB lists the whole season: ten episodes, one a week.
		first := w.now.AddDate(0, 0, -7*3-1)
		sd := tmdb.Season{Number: 1}
		var eps []store.Episode
		for i := 1; i <= 10; i++ {
			air := first.AddDate(0, 0, 7*(i-1))
			sd.Episodes = append(sd.Episodes, tmdb.Episode{Number: i, AirDate: air, Runtime: 50})
			eps = append(eps, store.Episode{Season: 1, Episode: i, AirDate: air, Runtime: 50})
		}
		if err := w.st.ReplaceSeason(ctx, w.req.ID, 1, first, eps, w.now); err != nil {
			t.Fatal(err)
		}
		w.svc.TMDB.(*fakeTMDB).seasons[1] = sd

		big := "Serie.Finta.S01E03-E04.ITA.1080p.WEB-DL.x264-BIG"
		put(big, 3, 4, 20)
		has := func() bool {
			grabs, err := w.st.Grabs(ctx, w.req.ID)
			if err != nil {
				t.Fatal(err)
			}
			for _, g := range grabs {
				if g.Title == big {
					return true
				}
			}
			return false
		}
		note := ""
		for week := range 6 { // 5 to 10, one a week, each found and sent
			w.now = w.now.AddDate(0, 0, 7)
			one(5 + week)
			res, err := w.svc.Process(ctx, w.req.ID, false)
			if err != nil {
				t.Fatal(err)
			}
			if week < 5 { // at the sixth the season is over, and its pack is searched again
				note = res.Outcomes[0].Note
				if has() {
					break
				}
			}
			if week == 4 {
				t.Errorf("silent at first %v: 35 days later, with every indexer answering, the episode 4 is not taken: %q", silent, note)
			}
		}
	}
}
