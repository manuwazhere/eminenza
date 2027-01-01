package scheduler

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download/downloadtest"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// countSite has the first eleven episodes; pack and last add the pack of the
// season and the twelfth one, off answers nothing at all.
type countSite struct {
	asked           map[string]int
	pack, last, off bool
}

func (*countSite) Name() string { return "fake" }

func (w *countSite) Search(_ context.Context, q indexer.Query) ([]indexer.Release, []indexer.Status, error) {
	w.asked[fmt.Sprintf("S%02dE%02d", q.Season, q.Episode)]++
	if w.off {
		return nil, []indexer.Status{{Indexer: "fake", Planned: 1, Disabled: "off"}}, nil
	}
	title, n, size := fmt.Sprintf("Serie.S01E%02d.ITA.1080p.WEB-DL.x264-A", q.Episode), q.Episode, int64(1<<30)
	switch {
	case q.Episode == 0 && w.pack:
		title, n, size = "Serie.S01.ITA.720p.WEB-DL.x264-A", 99, 12<<30
	case q.Episode == 0, q.Episode == 12 && !w.last:
		return nil, nil, nil
	}
	return []indexer.Release{{Indexer: "fake", Title: title, GUID: title, InfoHash: fmt.Sprintf("%040x", n), Size: size, Seeders: 10, DownloadURL: "http://x/"}}, nil, nil
}

func (*countSite) Download(_ context.Context, r indexer.Release) (indexer.Payload, error) {
	return indexer.Payload{Magnet: "magnet:?xt=urn:btih:" + r.InfoHash}, nil
}

// countEnv is a scheduler on the real service, for a show of twelve episodes
// whose last one airs at last.
type countEnv struct {
	*env
	site   *countSite
	client *downloadtest.Fake
	svc    *requests.Service
	req    store.Request
}

func newCountEnv(t *testing.T, last time.Time, byHand, pack bool) *countEnv {
	t.Helper()
	e := &countEnv{env: newEnv(t), site: &countSite{asked: map[string]int{}, pack: pack}, client: &downloadtest.Fake{Root: t.TempDir()}}
	e.st.SetClock(func() time.Time { return e.clock })
	sd := tmdb.Season{Number: 1}
	for i := 1; i <= 12; i++ {
		air := t0.Add(-day)
		if i == 12 {
			air = last
		}
		sd.Episodes = append(sd.Episodes, tmdb.Episode{Number: i, AirDate: air, Runtime: 50})
	}
	e.tmdb.seasons[1] = sd
	profile, err := scoring.Load("", 1)
	if err != nil {
		t.Fatal(err)
	}
	e.svc = &requests.Service{Store: e.st, TMDB: titledTMDB{e.tmdb}, Indexer: e.site, Torrents: e.client, Profile: profile, SavePath: e.client.Root,
		Now: func() time.Time { return e.clock }, AddedWait: []time.Duration{time.Millisecond}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if e.req, _, err = e.svc.Create(ctx, tmdb.KindShow, 7, []int{1}, requests.WithChoice(byHand)); err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetFollowing(ctx, e.req.ID, true, 1); err != nil { // else it is over with what is out
		t.Fatal(err)
	}
	e.restart()
	return e
}

// restart is the program started again: what the scheduler had in memory goes.
func (e *countEnv) restart() {
	e.sc = e.newScheduler()
	e.sc.Items, e.sc.RefreshStalled = e.svc, 6*hour
}

// rounds are the rounds of so many hours, one every quarter.
func (e *countEnv) rounds(t *testing.T, hours int) {
	t.Helper()
	for range hours * 4 {
		e.tick(t)
		e.clock = e.clock.Add(15 * time.Minute)
	}
}

func (e *countEnv) byHand(t *testing.T, byHand bool) {
	t.Helper()
	if _, err := e.svc.SetByHand(ctx, e.req.ID, byHand); err != nil {
		t.Fatal(err)
	}
}

func (e *countEnv) toChoose(t *testing.T) map[requests.ItemKey]requests.Choice {
	t.Helper()
	req, err := e.st.Request(ctx, e.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	m, err := e.svc.ToChoose(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// Eleven episodes sent and the twelfth out, with a pack too: it is searched, both
// are to choose, each once a day at most. With nothing sent only the pack is.
func TestByHandTheLastEpisodeBesideThePack(t *testing.T) {
	t.Parallel()
	for _, some := range []bool{true, false} {
		last := t0.Add(-day)
		if some {
			last = t0.Add(3 * day)
		}
		e := newCountEnv(t, last, !some, !some)
		if some {
			e.rounds(t, 24)
			if n := len(e.client.Added); n != 11 {
				t.Fatalf("sent %d, want 11", n)
			}
			e.byHand(t, true)
			e.rounds(t, 3*24)
		}
		e.site.pack, e.site.last = true, true
		clear(e.site.asked)
		sent := len(e.client.Added)
		e.rounds(t, 7*24)
		t.Logf("something sent %v: searches in 7 days %v", some, e.site.asked)
		m := e.toChoose(t)
		_, pack := m[requests.ItemKey{Season: 1}]
		_, ep := m[requests.ItemKey{Season: 1, Episode: 12}]
		if !pack || ep != some || len(e.client.Added) != sent {
			t.Errorf("something sent %v: to choose %v, %d sent", some, m, len(e.client.Added)-sent)
		}
		for what, n := range e.site.asked {
			if n > 8 {
				t.Errorf("something sent %v: %s searched %d times in 7 days", some, what, n)
			}
		}
		if some != (e.site.asked["S01E12"] > 0) || len(e.site.asked) > 2 {
			t.Errorf("something sent %v: searched %v", some, e.site.asked)
		}
	}
}

// A blocked download of a title by hand is searched once a day at most also when
// the search finds nothing, or cannot be done, and across a restart.
func TestBlockedByHandWithNothingFoundOnceADay(t *testing.T) {
	t.Parallel()
	for _, off := range []bool{false, true} {
		e := newCountEnv(t, t0.Add(-day), false, true)
		e.tick(t)
		grabs, err := e.st.Grabs(ctx, e.req.ID)
		if err != nil || len(grabs) != 1 {
			t.Fatalf("grabs = %+v, %v", grabs, err)
		}
		grabs[0].State = store.GrabStalled
		if err := e.st.UpdateGrab(ctx, grabs[0]); err != nil {
			t.Fatal(err)
		}
		e.byHand(t, true)
		e.site.pack, e.site.off = false, off
		clear(e.site.asked)
		e.clock = e.clock.Add(25 * hour)
		for range 4 {
			e.rounds(t, 12)
			e.restart()
		}
		t.Logf("indexers off %v: searches in 2 days %v", off, e.site.asked)
		if n := e.site.asked["S01E00"]; n != 2 || len(e.site.asked) != 1 {
			t.Errorf("indexers off %v: searched %v in 2 days, want the pack twice", off, e.site.asked)
		}
	}
}

// A title given back to the program while the outcome of its search is written:
// the row does not wait a day, and the next round sends.
func TestSavedSearchOfATitleBackToAutomatic(t *testing.T) {
	t.Parallel()
	for _, byHand := range []bool{true, false} {
		e := newEnv(t)
		r := e.movie(t, 1, t0.Add(-day))
		if err := e.st.SetByHand(ctx, r.ID, true); err != nil {
			t.Fatal(err)
		}
		e.proc.handle = func(call) (requests.ItemResult, error) {
			if err := e.st.SetByHand(ctx, r.ID, byHand); err != nil { // just after the item was let go
				t.Error(err)
			}
			return requests.ItemResult{Status: requests.ItemNotFound, Note: "1 release", ToChoose: 1}, nil
		}
		e.tick(t)
		row, err := e.st.Schedule(ctx, r.ID, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		if waits := row.LastResult == requests.ResultToChoose && row.NextAt.After(e.clock.Add(23*hour)); waits != byHand || !byHand && row.NextAt.After(e.clock) {
			t.Errorf("by hand %v: row = %+v", byHand, row)
		}
	}
}
