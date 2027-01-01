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
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// weekSite has a release for every episode searched, and counts the searches.
type weekSite struct {
	asked map[string]int
	none  bool
}

func (*weekSite) Name() string { return "fake" }

func (w *weekSite) Search(_ context.Context, q indexer.Query) ([]indexer.Release, []indexer.Status, error) {
	w.asked[fmt.Sprintf("S%02dE%02d", q.Season, q.Episode)]++
	if w.none || q.Episode == 0 {
		return nil, nil, nil
	}
	title := fmt.Sprintf("Serie.S01E%02d.ITA.1080p.WEB-DL.x264-A", q.Episode)
	return []indexer.Release{{Indexer: "fake", Title: title, GUID: title, InfoHash: fmt.Sprintf("%040x", q.Episode), Size: 1 << 30, Seeders: 10, DownloadURL: "http://x/"}}, nil, nil
}

func (*weekSite) Download(_ context.Context, r indexer.Release) (indexer.Payload, error) {
	return indexer.Payload{Magnet: "magnet:?xt=urn:btih:" + r.InfoHash}, nil
}

// titledTMDB is a fakeTMDB whose show has a title.
type titledTMDB struct{ *fakeTMDB }

func (f titledTMDB) Show(ctx context.Context, id int) (tmdb.Show, error) {
	sh, err := f.fakeTMDB.Show(ctx, id)
	sh.ID, sh.Title, sh.OriginalTitle, sh.OriginalLanguage, sh.EpisodeRuntime = id, "Serie", "Serie", "it", 50
	return sh, err
}

// Ten episodes out, a week of rounds: with something to choose an episode is
// searched once a day at most, and nothing is sent; automatic, all go at once.
func TestAWeekOfAShowByHand(t *testing.T) {
	t.Parallel()
	week := func(byHand, none bool) (searches, most, sent int) {
		e := newEnv(t)
		sd := tmdb.Season{Number: 1}
		for i := 1; i <= 12; i++ { // two are not out: no pack
			air := t0.Add(-day)
			if i > 10 {
				air = t0.Add(60 * day)
			}
			sd.Episodes = append(sd.Episodes, tmdb.Episode{Number: i, AirDate: air, Runtime: 50})
		}
		e.tmdb.seasons[1] = sd
		profile, err := scoring.Load("", 1)
		if err != nil {
			t.Fatal(err)
		}
		site, client := &weekSite{asked: map[string]int{}, none: none}, &downloadtest.Fake{Root: t.TempDir()}
		svc := &requests.Service{Store: e.st, TMDB: titledTMDB{e.tmdb}, Indexer: site, Torrents: client, Profile: profile, SavePath: client.Root,
			Now: func() time.Time { return e.clock }, AddedWait: []time.Duration{time.Millisecond}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
		if _, _, err := svc.Create(context.Background(), tmdb.KindShow, 7, []int{1}, requests.WithChoice(byHand)); err != nil {
			t.Fatal(err)
		}
		e.sc.Items = svc
		for range 7 * 24 * 4 {
			if _, err := e.sc.Tick(context.Background(), false); err != nil {
				t.Fatal(err)
			}
			e.clock = e.clock.Add(15 * time.Minute)
		}
		for _, n := range site.asked {
			searches, most = searches+n, max(most, n)
		}
		return searches, most, len(client.Added)
	}
	hand, most, sent := week(true, false)
	auto, _, autoSent := week(false, false)
	handNone, _, _ := week(true, true)
	autoNone, _, _ := week(false, true)
	t.Logf("searches in 7 days: by hand %d (at most %d of one item), automatic %d; with nothing found %d and %d", hand, most, auto, handNone, autoNone)
	if sent != 0 || autoSent != 10 {
		t.Errorf("sent %d by hand and %d automatic, want 0 and 10", sent, autoSent)
	}
	if most > 7 || most < 6 {
		t.Errorf("an episode to choose was searched %d times in 7 days, want once a day", most)
	}
	if handNone != autoNone {
		t.Errorf("with nothing found %d searches by hand and %d automatic, want the same", handNone, autoNone)
	}
}
