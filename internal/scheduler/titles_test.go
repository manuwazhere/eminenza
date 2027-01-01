package scheduler

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// titlesTMDB is the fake with a language and the original titles.
type titlesTMDB struct {
	*fakeTMDB
	lang string
	err  error
	read int
}

func (f *titlesTMDB) Show(ctx context.Context, id int) (tmdb.Show, error) {
	sh, err := f.fakeTMDB.Show(ctx, id)
	sh.OriginalLanguage = f.lang
	return sh, err
}

func (f *titlesTMDB) SeasonIn(ctx context.Context, _, n int, lang string) (tmdb.Season, error) {
	f.read++
	if f.err != nil {
		return tmdb.Season{}, f.err
	}
	s := tmdb.Season{Number: n}
	for _, e := range f.seasons[n].Episodes {
		s.Episodes = append(s.Episodes, tmdb.Episode{Number: e.Number, Name: lang + " " + e.Name})
	}
	return s, nil
}

func (f *titlesTMDB) EpisodeGroups(context.Context, int) ([]tmdb.GroupSummary, error) {
	return nil, nil
}

func (f *titlesTMDB) EpisodeGroup(context.Context, string) (tmdb.EpisodeGroup, error) {
	return tmdb.EpisodeGroup{}, tmdb.ErrNotFound
}

// The titles of the saved seasons are read by the rounds, a few at each, of a
// completed request too; one that fails keeps the season and is tried again.
func TestTheRoundsReadTheTitles(t *testing.T) {
	setup := func(t *testing.T, lang string) (*env, *titlesTMDB, store.Request) {
		e := newEnv(t)
		for n := 1; n <= 5; n++ {
			s := season(2, t0.AddDate(-n, 0, 0))
			s.Episodes[0].Name, s.Episodes[1].Name = "Uno", "Due"
			e.tmdb.seasons[n] = s
		}
		f := &titlesTMDB{fakeTMDB: e.tmdb, lang: lang}
		e.sc.TMDB = f
		r := e.show(t, 7, false, store.StateSent, 1, 2, 3, 4, 5)
		for n := 1; n <= 5; n++ { // saved before there were titles
			if err := e.st.ReplaceSeason(ctx, r.ID, n, t0, []store.Episode{{Episode: 1, AirDate: t0}, {Episode: 2, AirDate: t0}}, t0); err != nil {
				t.Fatal(err)
			}
		}
		if err := e.st.SetMeta(ctx, r.ID, "Ended", t0, t0); err != nil {
			t.Fatal(err)
		}
		if err := e.st.SetCompleted(ctx, r.ID, t0); err != nil {
			t.Fatal(err)
		}
		return e, f, r
	}
	read := func(t *testing.T, e *env, r store.Request) (n int, last store.Episode) {
		t.Helper()
		eps, err := e.st.Episodes(ctx, r.ID)
		if err != nil || len(eps) != 10 {
			t.Fatalf("%d episodes, %v", len(eps), err)
		}
		for _, x := range eps {
			if x.TitlesRead {
				n, last = n+1, x
			}
		}
		return n, last
	}
	round := func(t *testing.T, e *env, after time.Duration) {
		t.Helper()
		e.clock = e.clock.Add(after)
		if _, err := e.sc.Tick(ctx, false); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("a few at each round", func(t *testing.T) {
		e, f, r := setup(t, "en")
		for i, want := range []int{6, 10, 10} {
			round(t, e, time.Minute)
			if n, last := read(t, e, r); n != want || last.Title != "Due" || last.Original != "en Due" {
				t.Errorf("round %d: %d read, want %d; the last %+v", i, n, want, last)
			}
		}
		if f.read != 5 {
			t.Errorf("%d seasons read, want 5", f.read)
		}
	})
	t.Run("an Italian show", func(t *testing.T) {
		e, f, r := setup(t, "it")
		round(t, e, time.Minute)
		round(t, e, time.Minute)
		if n, last := read(t, e, r); n != 10 || last.Title != "Due" || last.Original != "" || f.read != 0 {
			t.Errorf("%d read, the last %+v, %d originals asked", n, last, f.read)
		}
	})
	t.Run("a season TMDB does not have any more: once a day", func(t *testing.T) {
		e, f, r := setup(t, "en")
		f.err = tmdb.ErrNotFound
		for range 48 { // a day, every half hour
			round(t, e, 30*time.Minute)
		}
		if f.read != 5 {
			t.Errorf("asked %d times in a day, want each season once", f.read)
		}
		f.err = nil
		round(t, e, time.Hour)
		round(t, e, time.Hour)
		if n, _ := read(t, e, r); n != 10 {
			t.Errorf("%d read when it is back, want 10", n)
		}
	})
	t.Run("a failure", func(t *testing.T) {
		e, f, r := setup(t, "en")
		f.err = errors.New("no")
		round(t, e, time.Minute)
		round(t, e, time.Minute)
		round(t, e, time.Minute)
		if n, _ := read(t, e, r); n != 0 || f.read != 5 {
			t.Errorf("%d read, asked %d times, want each once", n, f.read)
		}
		f.err = nil
		round(t, e, 31*time.Minute)
		round(t, e, time.Minute)
		if n, _ := read(t, e, r); n != 10 {
			t.Errorf("%d read after a while, want 10", n)
		}
	})
	t.Run("a dry run", func(t *testing.T) {
		e, f, _ := setup(t, "en")
		if _, err := e.sc.Tick(ctx, true); err != nil || f.read != 0 {
			t.Errorf("%d asked, %v", f.read, err)
		}
	})
}
