package requests

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/scoring"
)

// eachIndexer is an indexer that hands over each underlying indexer as it is
// done (indexer.Each): run is the search, calling each as it goes.
type eachIndexer struct {
	fakeIndexer
	run func(q indexer.Query, each func([]indexer.Release, indexer.Status)) []indexer.Status
}

func (f *eachIndexer) SearchEach(_ context.Context, q indexer.Query, each func([]indexer.Release, indexer.Status)) ([]indexer.Release, []indexer.Status, error) {
	f.mu.Lock()
	f.queries = append(f.queries, q)
	f.mu.Unlock()
	return nil, f.run(q, each), nil
}

// The free search is one search of the text as it is, once for each
// indexer, with nothing else: no year, no id, no season.
func TestBrowseTorrentsSearchesTheTextAsItIs(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	var got []indexer.Release
	var gotSt []indexer.Status
	e.ix.search = func(indexer.Query) []indexer.Release {
		return []indexer.Release{{Indexer: "fake", Title: "Ubuntu 24.04 amd64", GUID: "g1"}}
	}
	st, err := e.svc.BrowseTorrents(context.Background(), "  ubuntu 24.04 ", nil, func(rs []indexer.Release, s indexer.Status) {
		got = append(got, rs...)
		gotSt = append(gotSt, s)
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(e.ix.queries) != 1 {
		t.Fatalf("%d searches, want 1", len(e.ix.queries))
	}
	q := e.ix.queries[0]
	if !slices.Equal(q.Titles, []string{"ubuntu 24.04"}) || q.Year != 0 || q.TV || q.Season != 0 || q.Episode != 0 || q.IMDbID != "" || q.TMDBID != 0 || q.TVDBID != 0 {
		t.Errorf("query = %+v, want the text alone", q)
	}
	if len(st) != 1 || len(got) != 1 || len(gotSt) != 1 || gotSt[0].Indexer != "fake" {
		t.Errorf("statuses %v, releases %v, each statuses %v", st, got, gotSt)
	}
}

func TestBrowseTorrentsNeedsAnIndexerAndAText(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.svc.Indexer = nil
	if _, err := e.svc.BrowseTorrents(context.Background(), "x", nil, nil, nil); !errors.Is(err, ErrNoIndexer) {
		t.Errorf("no indexer: err = %v, want ErrNoIndexer", err)
	}
	e = newEnv(t)
	if _, err := e.svc.BrowseTorrents(context.Background(), "   ", nil, nil, nil); !errors.Is(err, ErrEmptyText) {
		t.Errorf("no text: err = %v, want ErrEmptyText", err)
	}
	if len(e.ix.queries) != 0 {
		t.Error("an empty text searched")
	}
}

// An indexer that is slow does not hold back the results of the others: each
// goes to the caller as soon as that indexer is done.
func TestBrowseTorrentsHandsOverEachIndexerAsItEnds(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	gate := make(chan struct{})
	e.svc.Indexer = &eachIndexer{run: func(_ indexer.Query, each func([]indexer.Release, indexer.Status)) []indexer.Status {
		fast := indexer.Status{Indexer: "fast", Planned: 1, Done: 1}
		each([]indexer.Release{{Indexer: "fast", Title: "A"}}, fast)
		<-gate
		slow := indexer.Status{Indexer: "slow", Planned: 1, Done: 1}
		each([]indexer.Release{{Indexer: "slow", Title: "B"}}, slow)
		return []indexer.Status{fast, slow}
	}}
	arrived := make(chan string, 4)
	done := make(chan error, 1)
	go func() {
		_, err := e.svc.BrowseTorrents(context.Background(), "x", nil, func(_ []indexer.Release, s indexer.Status) { arrived <- s.Indexer }, nil)
		done <- err
	}()
	select {
	case who := <-arrived:
		if who != "fast" {
			t.Fatalf("first = %q, want fast", who)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the fast indexer did not arrive while the slow one is running")
	}
	select {
	case <-done:
		t.Fatal("the search ended before the slow indexer")
	default:
	}
	close(gate)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if who := <-arrived; who != "slow" {
		t.Errorf("second = %q, want slow", who)
	}
}

// The line of each indexer is the one of the searches of a request, with the
// attributes it gave; and no secret.
func TestBrowseTorrentsLogsTheQueriesAndAttrs(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	var logged bytes.Buffer
	e.svc.Log = slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelInfo}))
	e.ix.statuses = []indexer.Status{
		{Indexer: "alpha", Planned: 1, Done: 1, Attrs: map[string]int{"seeders": 10, "grabs": 7},
			Queries: []indexer.QueryStatus{{Params: `t=search q="ubuntu"`, Items: 10}}},
		{Indexer: "beta", Planned: 1, Done: 1, Queries: []indexer.QueryStatus{{Params: `t=search q="ubuntu"`, Items: 0}}},
	}
	if _, err := e.svc.BrowseTorrents(context.Background(), "ubuntu", nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, l := range strings.Split(logged.String(), "\n") {
		if strings.Contains(l, "indexer queries") {
			lines = append(lines, l)
		}
	}
	if len(lines) != 2 {
		t.Fatalf("%d lines, want one per indexer:\n%s", len(lines), logged.String())
	}
	for _, want := range []string{"indexer=alpha", `t=search q=\"ubuntu\": 10`, "attrs=grabs:7,seeders:10"} {
		if !strings.Contains(lines[0], want) {
			t.Errorf("line %q lacks %q", lines[0], want)
		}
	}
	if strings.Contains(lines[1], "attrs=") {
		t.Errorf("an indexer with no attributes has an attrs field: %q", lines[1])
	}
	for _, bad := range []string{"apikey", "http://"} {
		if strings.Contains(strings.ToLower(logged.String()), bad) {
			t.Errorf("the log has %q", bad)
		}
	}
}

// A free search waits for its turn like the others: after the search of a
// request it waits SEARCH_PAUSE, and says when its turn is; the next of the
// same action waits only ManualEpisodePause.
func TestBrowseTorrentsWaitsForItsTurnAndSaysWhen(t *testing.T) {
	t.Parallel()
	e := newPaceEnv(t)
	ctx := context.Background()
	if _, err := e.svcs[1].ProcessItem(ctx, e.reqs[1].ID, 0, 0, false); err != nil {
		t.Fatal(err)
	}
	ended := e.now()
	e.mu.Lock()
	e.waits = nil
	e.mu.Unlock()

	var told []time.Time
	notify := func(until time.Time) { told = append(told, until) }
	burst := &Burst{}
	svc := e.svcs[0]
	if _, err := svc.BrowseTorrents(ctx, "heat", burst, nil, notify); err != nil {
		t.Fatal(err)
	}
	if got := e.waited(); !slices.Equal(got, []time.Duration{pause}) {
		t.Fatalf("waits after a search of a request = %v, want %v", got, pause)
	}
	if len(told) != 1 || !told[0].Equal(ended.Add(pause)) {
		t.Errorf("told %v, want its turn at %v", told, ended.Add(pause))
	}

	e.mu.Lock()
	e.waits = nil
	e.mu.Unlock()
	told = nil
	end1 := e.now()
	if _, err := svc.BrowseTorrents(ctx, "heat 1995", burst, nil, notify); err != nil {
		t.Fatal(err)
	}
	if got := e.waited(); !slices.Equal(got, []time.Duration{ManualEpisodePause}) {
		t.Errorf("waits of the second search of the action = %v, want %v", got, ManualEpisodePause)
	}
	if len(told) != 1 || !told[0].Equal(end1.Add(ManualEpisodePause)) {
		t.Errorf("told %v, want %v", told, end1.Add(ManualEpisodePause))
	}
	e.spaced(t, 0)
}

// Wait is WaitNotify with nobody to tell: the same turn.
func TestWaitNotifyTellsNothingWithoutAWait(t *testing.T) {
	t.Parallel()
	e := newPaceEnv(t)
	var told int
	turn, err := e.svcs[0].Pace.WaitNotify(context.Background(), nil, func(time.Time) { told++ })
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svcs[0].Pace.Done(context.Background(), turn); err != nil {
		t.Fatal(err)
	}
	if told != 0 || len(e.waited()) != 0 {
		t.Errorf("told %d times, waited %v: the first search of all has its turn at once", told, e.waited())
	}
}

// Two searches at the same time of one Burst (two tabs of the page) do not
// race: the burst is read and written under its lock.
func TestBrowseTorrentsOnTheSameBurstAtTheSameTime(t *testing.T) {
	t.Parallel()
	e := newPaceEnv(t)
	burst := &Burst{}
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if _, err := e.svcs[0].BrowseTorrents(context.Background(), "x", burst, nil, nil); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	e.spaced(t, 0)
}

// The points and the tags: what the lists of the requests would say of the
// name, nothing hidden.
func TestAnnotateScoresTheNameAsTheListsDo(t *testing.T) {
	t.Parallel()
	p, err := scoring.Load("", 1)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		title   string
		tag     string
		passes  bool
		quality string
	}{
		{"Heat.1995.1080p.BluRay.x264.ITA.ENG-GRP", "ITA", true, "Bluray-1080p"},
		{"Heat 1995 1080p WEB-DL H264 ENG-GRP", "non-ITA", false, "WEBDL-1080p"},
		{"Heat.1995.iTA-ENG.720p.WEBRip.x265-GRP", "ITA", true, "WEBRip-720p"},
	}
	for _, tt := range tests {
		row := AnnotateOriginal(indexer.Release{Title: tt.title}, p, "", nil)
		if row.Tag != tt.tag || row.Passes != tt.passes || row.Quality != tt.quality || row.MinScore != 1 {
			t.Errorf("%s: tag %q passes %v quality %q min %d (score %d), want %q %v %q", tt.title, row.Tag, row.Passes, row.Quality, row.MinScore, row.Score, tt.tag, tt.passes, tt.quality)
		}
		if row.Passes != (row.Score >= p.MinScore) {
			t.Errorf("%s: passes = %v for score %d with minimum %d", tt.title, row.Passes, row.Score, p.MinScore)
		}
	}
	if row := AnnotateOriginal(indexer.Release{Title: "Heat"}, nil, "", nil); !row.Passes || row.Tag != "" {
		t.Errorf("no profile: %+v", row)
	}
	if row := AnnotateOriginal(indexer.Release{Title: "Ubuntu"}, p, "", nil); row.Quality != "" {
		t.Errorf("a name with no quality has %q", row.Quality)
	}
}

// A release that scores exactly the minimum passes it (MIN_SCORE is a floor).
func TestAnnotateScoreEqualToTheMinimumPasses(t *testing.T) {
	t.Parallel()
	p, err := scoring.Load("", 100)
	if err != nil {
		t.Fatal(err)
	}
	row := AnnotateOriginal(indexer.Release{Title: "Heat.1995.1080p.BluRay.x264.ITA.ENG-GRP"}, p, "", nil)
	if row.Score != p.MinScore || !row.Passes {
		t.Fatalf("score %d, minimum %d, passes %v: want a score equal to the minimum that passes", row.Score, p.MinScore, row.Passes)
	}
}

// Fetch hands over what the indexer gives for a release, a failure as the
// error of «Usa questa» (so that the page says it in the same words), and
// nothing without an indexer.
func TestFetchGivesThePayloadOrAFetchError(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	rel := indexer.Release{Indexer: "alpha", Title: "Heat ITA", GUID: "g1"}
	p, err := e.svc.Fetch(context.Background(), rel)
	if err != nil || !bytes.Equal(p.Torrent, torrentOf("Heat ITA")) {
		t.Fatalf("payload %q, err %v", p.Torrent, err)
	}
	e.ix.failTitle = map[string]bool{"Heat ITA": true}
	_, err = e.svc.Fetch(context.Background(), rel)
	var fe *FetchError
	if !errors.As(err, &fe) || fe.Indexer != "alpha" {
		t.Errorf("err = %v, want a FetchError of alpha", err)
	}
	e.svc.Indexer = nil
	if _, err := e.svc.Fetch(context.Background(), rel); !errors.Is(err, ErrNoIndexer) {
		t.Errorf("no indexer: err = %v, want ErrNoIndexer", err)
	}
}
