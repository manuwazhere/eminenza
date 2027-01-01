package requests

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
)

// A pack of 1080p or more over the size limit comes before episodes below 1080p,
// and after those of 1080p or more (message 652, 2). The limit of an episode of
// 50 minutes is 4.2 GiB in 1080p and 2.1 in 720p.
func TestPackOverTheLimitAgainstTheEpisodes(t *testing.T) {
	t.Parallel()
	over1080, in720 := pack("ITA.1080p.WEB-DL.x264-OVER", gibs(18)), pack("ITA.720p.WEB-DL.x264-IN", gibs(5))
	over720 := pack("ITA.720p.WEB-DL.x264-OVER", gibs(9))
	of := func(tail string, size float64) map[int][]indexer.Release {
		out := map[int][]indexer.Release{}
		for n := 1; n <= 3 && tail != ""; n++ {
			out[n] = []indexer.Release{ep(n, tail, gibs(size))}
		}
		return out
	}
	mixed := of("ITA.1080p.WEB-DL.x264-E", 3)
	mixed[2] = of("ITA.720p.WEB-DL.x264-E", 1)[2]
	for _, c := range []struct {
		name  string
		packs []indexer.Release
		eps   map[int][]indexer.Release
		want  string // what the titles sent have in common
		n     int
		note  string
	}{
		{"episodes in 720p", []indexer.Release{over1080}, of("ITA.720p.WEB-DL.x264-E", 1), "1080p.WEB-DL.x264-OVER", 1, "pacchetto stagione"},
		{"episodes in 720p over", []indexer.Release{over1080}, of("ITA.720p.WEB-DL.x264-E", 3), "1080p.WEB-DL.x264-OVER", 1, "pacchetto stagione"},
		{"episodes in 1080p", []indexer.Release{over1080}, of("ITA.1080p.WEB-DL.x264-E", 3), "1080p.WEB-DL.x264-E", 3, ""},
		{"episodes in 1080p over", []indexer.Release{over1080}, of("ITA.1080p.WEB-DL.x264-E", 5), "1080p.WEB-DL.x264-E", 3, ""},
		{"the first in 1080p", []indexer.Release{over1080}, mixed, "-E", 3, ""},
		{"no episode", []indexer.Release{over1080, in720}, of("", 0), "1080p.WEB-DL.x264-OVER", 1, "pacchetto stagione sopra il limite: nessun episodio trovato"},
		{"a 720p pack within", []indexer.Release{in720, over1080}, of("ITA.720p.WEB-DL.x264-E", 1), "1080p.WEB-DL.x264-OVER", 1, "pacchetto stagione"},
		{"a 720p pack within and 1080p episodes", []indexer.Release{in720, over1080}, of("ITA.1080p.WEB-DL.x264-E", 3), "1080p.WEB-DL.x264-E", 3, ""},
		{"a 720p pack alone", []indexer.Release{in720}, of("ITA.1080p.WEB-DL.x264-E", 3), "720p.WEB-DL.x264-IN", 1, "pacchetto stagione"},
		{"a 720p pack over", []indexer.Release{over720}, of("ITA.720p.WEB-DL.x264-E", 1), "720p.WEB-DL.x264-E", 3, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.tmdb.seasons[1] = season(1, 3, "2025-01-01")
			e.ix.search = showIndexer(c.packs, c.eps)
			res, err := e.svc.Process(ctx, e.showRequest(t, 1).ID, false)
			if err != nil {
				t.Fatal(err)
			}
			o := res.Outcomes[0]
			var got []string
			for _, p := range o.Picks {
				got = append(got, p.Release.Title)
			}
			if o.State != store.StateSent || len(got) != c.n || slices.ContainsFunc(got, func(s string) bool { return !strings.Contains(s, c.want) }) || c.note != "" && o.Note != c.note {
				t.Errorf("%s %q: %q", o.State, o.Note, got)
			}
		})
	}
}

// The same for an episode searched by the scheduler: the pack is the one of the
// saved search of its season.
func TestSchedulerEpisodeBelow1080TakesThePackOverTheLimit(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.tmdb.seasons[1] = season(1, 3, "2025-01-01")
	eps := map[int][]indexer.Release{1: {ep(1, "ITA.720p.WEB-DL.x264-E", gibs(1))}}
	in720, over := pack("ITA.720p.WEB-DL.x264-IN", gibs(5)), pack("ITA.1080p.WEB-DL.x264-OVER", gibs(18))
	e.ix.search = showIndexer([]indexer.Release{in720, over}, eps)
	req := e.showRequest(t, 1)
	saveEpisodes(t, e, req.ID)
	res, err := e.svc.ProcessItem(ctx, req.ID, 1, 0, false)
	if err != nil || res.Status != ItemNotFound || !strings.HasPrefix(res.Note, "pacchetto sopra il limite") {
		t.Fatalf("pack: %s %q, %v", res.Status, res.Note, err)
	}
	res, err = e.svc.ProcessItem(ctx, req.ID, 1, 1, false)
	if err != nil || res.Status != ItemSent || res.Pick.Release.Title != over.Title || res.Pick.Episode != 0 {
		t.Fatalf("episode: %+v, %v", res, err)
	}
}

// A list saved with the order of before is read with the tiers of today.
func TestSavedListsHaveTheTiersOfToday(t *testing.T) {
	t.Parallel()
	row := func(title string, over bool, status string) store.FoundRelease {
		return store.FoundRelease{ReleaseID: title, Title: title, OverLimit: over, Status: status}
	}
	old := []store.FoundRelease{row("F.2020.1080p.ITA-A", false, store.FoundAccepted), row("F.2020.720p.ITA-B", false, store.FoundAccepted),
		row("F.2020.1080p.ITA-C", true, store.FoundAccepted), row("F.2020.720p.ITA-D", true, store.FoundAccepted), row("F.2020.1080p.ENG-E", false, store.FoundRejected)}
	var got string
	for _, f := range ByTier(old, 0) {
		got += f.Title[len(f.Title)-1:]
	}
	if got != "ACBDE" || old[1].Title != "F.2020.720p.ITA-B" {
		t.Errorf("order %s", got)
	}
}

// saveEpisodes writes the episodes of season 1 in the database, as the scheduler
// does before it searches one.
func saveEpisodes(t *testing.T, e *env, id int64) {
	t.Helper()
	var eps []store.Episode
	for _, x := range e.tmdb.seasons[1].Episodes {
		eps = append(eps, store.Episode{RequestID: id, Season: 1, Episode: x.Number, AirDate: x.AirDate, Runtime: x.Runtime})
	}
	if err := e.st.ReplaceSeason(ctx, id, 1, day("2025-01-01"), eps, time.Now()); err != nil {
		t.Fatal(err)
	}
}
