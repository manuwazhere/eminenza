package requests_test

import (
	"context"
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/scheduler"
	"github.com/manuwazhere/eminenza/internal/store"
)

const (
	over1080 = "Il.nome.della.rosa.1986.ITA.1080p.BluRay.x264-OVER"
	in1080   = "Il.nome.della.rosa.1986.ITA.1080p.BluRay.x264-IN"
	in720    = "Il.nome.della.rosa.1986.ITA.720p.BluRay.x264-LOW"
	over2160 = "Il.nome.della.rosa.1986.ITA.2160p.BluRay.x265-UHD"
)

// newRounds is a new scheduler, as after a restart.
func newRounds(w *requests.WaitWorld) *scheduler.Scheduler {
	return &scheduler.Scheduler{Store: w.Store, TMDB: w.TMDB, Items: w.Svc, Episode: requests.WaitBands, Movie: requests.WaitBands,
		MetadataTTL: 1000 * time.Hour, MaxPerTick: 20, Now: func() time.Time { return w.Clock }, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

func round(t *testing.T, w *requests.WaitWorld, s *scheduler.Scheduler) {
	t.Helper()
	if _, err := s.Tick(context.Background(), false); err != nil {
		t.Fatal(err)
	}
}

// next is when the row of an item is searched again.
func next(t *testing.T, w *requests.WaitWorld, season, episode int) time.Time {
	t.Helper()
	row, err := w.Store.Schedule(context.Background(), w.Request.ID, season, episode)
	if err != nil {
		t.Fatal(err)
	}
	return row.NextAt
}

func taken(t *testing.T, w *requests.WaitWorld, want ...string) {
	t.Helper()
	slices.Sort(want)
	if got := w.Taken(t); !slices.Equal(got, want) {
		t.Fatalf("%s: taken %q, want %q", w.Clock.Format(time.DateTime), got, want)
	}
}

// With an indexer silent a release over the size limit is not taken, one within
// it is; neither is a worse one within the limit taken instead.
func TestAReleaseOverTheLimitWaitsForWhoDidNotAnswer(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name    string
		quality int
		silent  bool
		finds   map[string]float64
		want    string
	}{
		{"over, all answered", 0, false, map[string]float64{over1080: 60}, over1080},
		{"over, one silent", 0, true, map[string]float64{over1080: 60}, ""},
		{"within, one silent", 0, true, map[string]float64{in1080: 8, over1080: 60}, in1080},
		{"never the 720p instead", 0, true, map[string]float64{over1080: 60, in720: 4}, ""},
		{"marked 2160p: the 2160p at once", 2160, true, map[string]float64{over2160: 90}, over2160},
		{"marked 2160p: the 1080p over waits", 2160, true, map[string]float64{over1080: 60}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w := requests.NewWaitWorld(t, false, c.quality)
			for title, size := range c.finds {
				w.Finds(0, title, size)
			}
			w.Silent(c.silent)
			round(t, w, newRounds(w))
			if c.want != "" {
				taken(t, w, c.want)
				return
			}
			taken(t, w)
			if got := next(t, w, 0, 0).Sub(w.Clock); got != 30*time.Minute {
				t.Errorf("searched again after %s", got)
			}
			if note := w.Note(t, 0, 0); !strings.HasPrefix(note, "Trovata solo sopra il limite. MagnetoDue non ha risposto: riprovo alle ") {
				t.Errorf("note %q", note)
			}
		})
	}
}

// The first new search is after half an hour, then the bands of always: every 6
// hours for 3 days, one a day until 14, and then what is there is taken. A
// restart at every round changes nothing.
func TestTheWaitFollowsTheBandsAndEnds(t *testing.T) {
	t.Parallel()
	w := requests.NewWaitWorld(t, false, 0)
	w.Finds(0, over1080, 60)
	w.Silent(true)
	start := w.Clock
	var steps []time.Duration
	for len(w.Taken(t)) == 0 && len(steps) < 60 {
		round(t, w, newRounds(w))
		if len(w.Taken(t)) > 0 {
			break
		}
		at := next(t, w, 0, 0)
		steps = append(steps, at.Sub(w.Clock))
		if note := w.Note(t, 0, 0); strings.Contains(note, "si può spegnere nella pagina Indexers") != (w.Clock.Sub(start) >= 24*time.Hour) {
			t.Errorf("after %s: %q", w.Clock.Sub(start), note)
		}
		w.Clock = at
	}
	taken(t, w, over1080)
	if age := w.Clock.Sub(start); age < 14*24*time.Hour || age >= 15*24*time.Hour {
		t.Errorf("taken after %s", age)
	}
	want := append([]time.Duration{30 * time.Minute}, slices.Repeat([]time.Duration{6 * time.Hour}, 12)...)
	want = append(want, slices.Repeat([]time.Duration{24 * time.Hour}, 11)...)
	if !slices.Equal(steps, want) {
		t.Errorf("steps %v", steps)
	}
}

// Who comes back with a release within the limit wins; with none, the one over
// it is taken as soon as all answer.
func TestTheIndexerComesBack(t *testing.T) {
	t.Parallel()
	for _, better := range []bool{true, false} {
		w := requests.NewWaitWorld(t, false, 0)
		w.Finds(0, over1080, 60)
		w.Silent(true)
		round(t, w, newRounds(w))
		w.Silent(false)
		want := over1080
		if better {
			w.Finds(0, in1080, 8)
			want = in1080
		}
		w.Clock = w.Clock.Add(29 * time.Minute)
		round(t, w, newRounds(w))
		taken(t, w)
		w.Clock = w.Clock.Add(time.Minute)
		round(t, w, newRounds(w))
		taken(t, w, want)
	}
}

// «Cerca ora» waits too, and its first new search is after half an hour.
func TestSearchByHandWaitsToo(t *testing.T) {
	t.Parallel()
	w := requests.NewWaitWorld(t, false, 0)
	s := newRounds(w)
	round(t, w, s) // nothing found yet: the row is there
	w.Finds(0, over1080, 60)
	w.Silent(true)
	w.Clock = w.Clock.Add(time.Hour)
	if _, err := w.Svc.Process(context.Background(), w.Request.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := s.Restart(context.Background(), w.Request.ID); err != nil {
		t.Fatal(err)
	}
	taken(t, w)
	if got := next(t, w, 0, 0).Sub(w.Clock); got != 30*time.Minute || !strings.HasSuffix(w.Note(t, 0, 0), "riprovo alle "+w.Clock.Add(got).Local().Format("15:04")+". Per prenderla subito scegli da «Release trovate».") {
		t.Errorf("after %s, %q", got, w.Note(t, 0, 0))
	}
	w.Clock = w.Clock.Add(30 * time.Minute)
	round(t, w, s)
	if got := next(t, w, 0, 0).Sub(w.Clock); got != 6*time.Hour {
		t.Errorf("then after %s", got)
	}
}

// The pack over the limit, the last choice of a season, waits for who did not
// answer the searches of its episodes; the quick new search is one.
func TestThePackOverTheLimitWaitsForTheSearchesOfTheEpisodes(t *testing.T) {
	t.Parallel()
	const big = "Fake.Show.S01.ITA.1080p.WEB-DL.x264-BIG"
	for _, silent := range []bool{true, false} {
		w := requests.NewWaitWorld(t, true, 0)
		w.Finds(0, big, 60)
		w.Silent(silent)
		round(t, w, newRounds(w))
		if !silent {
			taken(t, w, big)
			continue
		}
		taken(t, w)
		for e := range 4 {
			if got := next(t, w, 1, e).Sub(w.Clock); got != 30*time.Minute {
				t.Errorf("episode %d: again after %s", e, got)
			}
		}
		if note := w.Note(t, 1, 0); !strings.HasPrefix(note, "Trovata solo sopra il limite. MagnetoDue") {
			t.Errorf("note %q", note)
		}
		w.Clock = w.Clock.Add(30 * time.Minute)
		round(t, w, newRounds(w))
		taken(t, w)
		for e := range 4 {
			if got := next(t, w, 1, e).Sub(w.Clock); got != 6*time.Hour {
				t.Errorf("episode %d: then after %s", e, got)
			}
		}
		w.Silent(false)
		w.Clock = w.Clock.Add(6 * time.Hour)
		round(t, w, newRounds(w))
		taken(t, w, big)
	}
}

// The alternative of a blocked download over the limit waits as well, without
// counting as a search with no alternative.
func TestTheAlternativeOfABlockedDownloadWaits(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := requests.NewWaitWorld(t, false, 0)
	w.Finds(0, in1080, 8)
	w.Silent(false)
	round(t, w, newRounds(w))
	taken(t, w, in1080)
	grabs, err := w.Store.Grabs(ctx, w.Request.ID)
	if err != nil {
		t.Fatal(err)
	}
	g := grabs[0]
	g.State = store.GrabStalled
	if err := w.Store.UpdateGrab(ctx, g); err != nil {
		t.Fatal(err)
	}
	w.Finds(0, over1080, 60)
	w.Silent(true)
	for i, c := range []struct {
		after time.Duration
		waits bool
	}{{0, true}, {13 * 24 * time.Hour, true}, {2 * 24 * time.Hour, false}} {
		w.Clock = w.Clock.Add(c.after)
		res, err := w.Svc.RefreshBlocked(ctx, w.Request.ID, g.ID)
		if err != nil {
			t.Fatal(err)
		}
		if waits := res.Alternatives == 0 && strings.HasPrefix(res.Note, requests.SilentText); waits != c.waits || res.NoAltSearches != 0 {
			t.Errorf("search %d: %+v", i, res)
		}
	}
}
