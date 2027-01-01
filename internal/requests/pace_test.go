package requests

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// paceEnv is two processes on one database (the server and the command
// line), each with its own store, service and pacer, and one clock that a
// wait moves on by its length and a search by during. Each search notes when
// it ran on that clock, and whether another was running at the same moment.
type paceEnv struct {
	mu       sync.Mutex
	clock    time.Time
	waits    []time.Duration
	during   time.Duration // how long each search lasts
	searches []searchSpan
	running  int
	overlap  bool
	onSleep  func(n int) // called at each wait, with how many there were; no lock held
	svcs     [2]*Service
	reqs     [2]store.Request
}

// searchSpan is when a search ran, on the clock of the env, and for whom.
type searchSpan struct {
	who        string
	start, end time.Time
}

const pause = 30 * time.Second

func newPaceEnv(t *testing.T) *paceEnv {
	t.Helper()
	e := &paceEnv{clock: time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)}
	path := filepath.Join(t.TempDir(), "eminenza.db")
	profile, err := scoring.Load("", 1)
	if err != nil {
		t.Fatal(err)
	}
	for i := range e.svcs {
		st, err := store.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { st.Close() })
		id := 100 + i
		who := string(rune('a' + i))
		e.svcs[i] = &Service{Store: st, Indexer: e.indexer(who, nil), Profile: profile, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
			TMDB: &fakeTMDB{movie: tmdb.Movie{Details: tmdb.Details{ID: id, Title: "Film", OriginalTitle: "Film", OriginalLanguage: "it", Year: 2001}, Runtime: 100}},
			// A search counts as running for an hour: in these tests it
			// always ends long before.
			Pace: &Pacer{Store: st, Pause: pause, Hold: time.Hour, Now: e.now, Sleep: e.sleep}}
		e.reqs[i], _, err = st.AddRequest(context.Background(), store.Request{Kind: "movie", TMDBID: id, Title: "Film", Year: 2001}, []store.Item{{}})
		if err != nil {
			t.Fatal(err)
		}
	}
	return e
}

// indexer is a fake indexer whose searches are noted as who's and last
// during; meanwhile, when set, runs in the middle of each search.
func (e *paceEnv) indexer(who string, meanwhile func()) *fakeIndexer {
	return &fakeIndexer{search: func(indexer.Query) []indexer.Release {
		e.mu.Lock()
		e.running++
		e.overlap = e.overlap || e.running > 1
		span := searchSpan{who: who, start: e.clock}
		e.mu.Unlock()
		if meanwhile != nil {
			meanwhile()
		}
		e.mu.Lock()
		e.clock = e.clock.Add(e.during)
		span.end = e.clock
		e.running--
		e.searches = append(e.searches, span)
		e.mu.Unlock()
		return nil
	}}
}

func (e *paceEnv) now() time.Time {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.clock
}

// sleep notes the wait and moves the clock on by it.
func (e *paceEnv) sleep(_ context.Context, d time.Duration) error {
	e.mu.Lock()
	e.waits = append(e.waits, d)
	e.clock = e.clock.Add(d)
	n, hook := len(e.waits), e.onSleep
	e.mu.Unlock()
	if hook != nil {
		hook(n)
	}
	return nil
}

func (e *paceEnv) waited() []time.Duration {
	e.mu.Lock()
	defer e.mu.Unlock()
	w := slices.Clone(e.waits)
	slices.Sort(w)
	return w
}

// spaced checks that the searches never ran at the same time and that each
// started at least gap after the end of the one before; it returns them in
// the order they ran.
func (e *paceEnv) spaced(t *testing.T, gap time.Duration) []searchSpan {
	t.Helper()
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.overlap {
		t.Error("two searches ran at the same time")
	}
	s := slices.Clone(e.searches)
	slices.SortFunc(s, func(a, b searchSpan) int { return a.start.Compare(b.start) })
	for i := 1; i < len(s); i++ {
		if got := s[i].start.Sub(s[i-1].end); got < gap {
			t.Errorf("search %d (%s) started %s after the end of the one before (%s), want at least %s", i+1, s[i].who, got, s[i-1].who, gap)
		}
	}
	return s
}

// A search by hand («Cerca ora», or request search on the command line, in
// another process) and one of the scheduler at the same time: one waits for
// the pause after the other. The pace is one for all of them.
func TestConcurrentSearchesFromDifferentPathsKeepThePause(t *testing.T) {
	t.Parallel()
	e := newPaceEnv(t)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		if _, err := e.svcs[0].Process(context.Background(), e.reqs[0].ID, false); err != nil {
			t.Error(err)
		}
	}()
	go func() {
		defer wg.Done()
		if _, err := e.svcs[1].ProcessItem(context.Background(), e.reqs[1].ID, 0, 0, false); err != nil {
			t.Error(err)
		}
	}()
	wg.Wait()
	if s := e.spaced(t, pause); len(s) != 2 {
		t.Errorf("searches = %+v, want two", s)
	}
}

func (e *paceEnv) advance(d time.Duration) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.clock = e.clock.Add(d)
}

// A search that lasts longer than the pause (Prowlarr through FlareSolverr:
// 90 s) is waited for: one asked meanwhile («Cerca ora» 5 s after the
// scheduler began) starts SEARCH_PAUSE after its end, not when its own turn
// comes. Before, it started at its turn, 30 s after the scheduler's began,
// while that search was still running.
func TestASearchLongerThanThePauseIsWaitedFor(t *testing.T) {
	t.Parallel()
	e := newPaceEnv(t)
	started, release := make(chan struct{}), make(chan struct{})
	other := signal()
	ended := e.ends(1)
	e.svcs[0].Indexer = e.indexer("a", other.fire)
	e.svcs[1].Indexer = e.indexer("scheduler", func() {
		close(started)
		select { // until the other search waits for this one to end; it starting is the bug
		case <-release:
		case <-other.c:
		}
		e.advance(90 * time.Second)
	})
	var once sync.Once
	e.onSleep = func(n int) {
		if n >= 2 { // the search by hand has had its turn and waits on
			once.Do(func() { close(release) })
			<-ended // no more polls (each moves the clock) until the end is saved
		}
	}
	done := make(chan error, 1)
	go func() {
		_, err := e.svcs[1].ProcessItem(context.Background(), e.reqs[1].ID, 0, 0, false)
		done <- err
	}()
	<-started
	e.advance(5 * time.Second)
	if _, err := e.svcs[0].ProcessItem(context.Background(), e.reqs[0].ID, 0, 0, false); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if s := e.spaced(t, pause); len(s) != 2 || s[0].who != "scheduler" {
		t.Errorf("searches = %+v, want the scheduler's and then the other", s)
	}
}

// event is a channel closed the first time fire is called.
type event struct {
	c chan struct{}
	o sync.Once
}

func signal() *event   { return &event{c: make(chan struct{})} }
func (s *event) fire() { s.o.Do(func() { close(s.c) }) }

// endPace is the pace of one service, which tells when the end of its first
// search is saved.
type endPace struct {
	PaceStore
	ended *event
}

func (p *endPace) SearchDone(ctx context.Context, end time.Time, pause time.Duration, expect, claim int64) (int64, bool, error) {
	next, ours, err := p.PaceStore.SearchDone(ctx, end, pause, expect, claim)
	p.ended.fire()
	return next, ours, err
}

// ends returns a channel closed once the end of the first search of service
// i is saved.
func (e *paceEnv) ends(i int) <-chan struct{} {
	s := signal()
	e.svcs[i].Pace.Store = &endPace{PaceStore: e.svcs[i].Pace.Store, ended: s}
	return s.c
}

// A search whose process was killed in the middle never says it ended: it
// stops counting after its Hold, and the next one starts then.
func TestASearchOfAKilledProcessStopsCountingAfterItsHold(t *testing.T) {
	t.Parallel()
	e := newPaceEnv(t)
	hold := 4 * time.Minute
	if _, err := e.svcs[1].Store.ClaimSearch(context.Background(), e.now(), time.Time{}, pause, hold); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svcs[0].ProcessItem(context.Background(), e.reqs[0].ID, 0, 0, false); err != nil {
		t.Fatal(err)
	}
	var total time.Duration
	for _, w := range e.waited() {
		total += w
	}
	if total < hold || total > hold+busyPoll {
		t.Errorf("waited %s in all, want the hold of the dead search, %s", total, hold)
	}
}

// One after the other, the pause counts from the end of the search before:
// a search of 10 s, then the next waits 30 s more, as the rounds of the
// scheduler always did.
func TestThePauseCountsFromTheEndOfTheSearchBefore(t *testing.T) {
	t.Parallel()
	e := newPaceEnv(t)
	e.during = 10 * time.Second
	if _, err := e.svcs[0].ProcessItem(context.Background(), e.reqs[0].ID, 0, 0, false); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svcs[1].ProcessItem(context.Background(), e.reqs[1].ID, 0, 0, false); err != nil {
		t.Fatal(err)
	}
	if w := e.waited(); len(w) != 1 || w[0] != pause {
		t.Errorf("waits = %v, want %s after the end of the first search", w, pause)
	}
}

// showRequest gives the first service a show whose season 1 has two episodes
// out and one to come: a search by hand is two searches, one per episode.
func (e *paceEnv) showRequest(t *testing.T) store.Request {
	t.Helper()
	now := time.Now()
	sd := tmdb.Season{Number: 1, Episodes: []tmdb.Episode{
		{Number: 1, AirDate: now.AddDate(0, 0, -14)}, {Number: 2, AirDate: now.AddDate(0, 0, -7)}, {Number: 3, AirDate: now.AddDate(0, 0, 30)}}}
	svc := e.svcs[0]
	svc.TMDB = &fakeTMDB{show: tmdb.Show{Details: tmdb.Details{ID: 300, Title: "Serie", OriginalTitle: "Serie", OriginalLanguage: "it", Year: 2026},
		EpisodeRuntime: 50, Seasons: []tmdb.SeasonSummary{{Number: 1}}}, seasons: map[int]tmdb.Season{1: sd}}
	r, _, err := svc.Store.AddRequest(context.Background(), store.Request{Kind: "tv", TMDBID: 300, Title: "Serie", Year: 2026}, []store.Item{{Season: 1}})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// One action by hand on a show (request search, «Cerca ora»): its episodes
// follow each other ManualEpisodePause apart, not SEARCH_PAUSE.
func TestEpisodesOfOneActionByHandWaitTheShortPause(t *testing.T) {
	t.Parallel()
	e := newPaceEnv(t)
	show := e.showRequest(t)
	if _, err := e.svcs[0].Process(context.Background(), show.ID, false); err != nil {
		t.Fatal(err)
	}
	if w := e.waited(); len(w) != 1 || w[0] != ManualEpisodePause {
		t.Errorf("waits = %v, want one of %s between the two episodes", w, ManualEpisodePause)
	}
}

// Two actions by hand in a row, on different requests: between them the
// pause is SEARCH_PAUSE, as between any two paths.
func TestTwoActionsByHandKeepSearchPause(t *testing.T) {
	t.Parallel()
	e := newPaceEnv(t)
	if _, err := e.svcs[0].Process(context.Background(), e.reqs[0].ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svcs[1].Process(context.Background(), e.reqs[1].ID, false); err != nil {
		t.Fatal(err)
	}
	if w := e.waited(); len(w) != 1 || w[0] != pause {
		t.Errorf("waits = %v, want %s between the two actions", w, pause)
	}
}

// A search of another path (the scheduler, in another process) asked while
// the first episode of an action by hand is searched: it waits for the end
// of that search, and the next episode keeps SEARCH_PAUSE from it, the short
// pause holds only while nobody else searches. Before, the scheduler searched
// in the middle of the first episode's search.
func TestAnotherPathBetweenTwoEpisodesKeepsSearchPause(t *testing.T) {
	t.Parallel()
	e := newPaceEnv(t)
	e.during = 10 * time.Second
	show := e.showRequest(t)
	waiting := signal()
	ended := e.ends(0)
	e.onSleep = func(n int) {
		if n >= 2 { // the scheduler has had its turn and found the episode's search running
			waiting.fire()
			<-ended // no more polls (each moves the clock) until the episode's end is saved
		}
	}
	other := signal()
	e.svcs[1].Indexer = e.indexer("scheduler", other.fire)
	done := make(chan error, 1)
	first := true
	e.svcs[0].Indexer = e.indexer("episode", func() {
		if first { // while the first episode is searched, the scheduler asks for a turn
			first = false
			go func() {
				_, err := e.svcs[1].ProcessItem(context.Background(), e.reqs[1].ID, 0, 0, false)
				done <- err
			}()
			select { // until it waits; it searching now is the bug
			case <-waiting.c:
			case <-other.c:
			}
		}
	})
	if _, err := e.svcs[0].Process(context.Background(), show.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if s := e.spaced(t, pause); len(s) != 3 {
		t.Errorf("searches = %+v, want the two episodes and the scheduler's", s)
	}
}

// A process that ran with the clock a day ahead (a machine started before
// NTP) leaves the pace a day away. When the clock is put right, the next
// search waits at most MaxQueuedTurns pauses and one more, with a warning.
// Before, every search waited for that day.
func TestTheClockGoingBackDoesNotStopTheSearches(t *testing.T) {
	t.Parallel()
	e := newPaceEnv(t)
	var logged bytes.Buffer
	e.svcs[1].Pace.Log = slog.New(slog.NewTextHandler(&logged, nil))
	e.advance(24 * time.Hour)
	if _, err := e.svcs[0].ProcessItem(context.Background(), e.reqs[0].ID, 0, 0, false); err != nil {
		t.Fatal(err)
	}
	e.advance(-24 * time.Hour)
	if _, err := e.svcs[1].ProcessItem(context.Background(), e.reqs[1].ID, 0, 0, false); err != nil {
		t.Fatal(err)
	}
	var total time.Duration
	for _, w := range e.waited() {
		total += w
	}
	if limit := pause*MaxQueuedTurns + pause; total > limit {
		t.Errorf("waited %s, want at most %s", total, limit)
	}
	if !strings.Contains(logged.String(), "level=WARN") || !strings.Contains(logged.String(), "clock may have gone back") {
		t.Errorf("log = %q, want a warning", logged.String())
	}
}

// flakyPace is the database of the pace with SearchDone failing the first
// fails times, as SQLITE_BUSY past the busy timeout does.
type flakyPace struct {
	*store.Store
	mu    sync.Mutex
	fails int
	tries int
}

func (f *flakyPace) SearchDone(ctx context.Context, end time.Time, pause time.Duration, expect, claim int64) (int64, bool, error) {
	f.mu.Lock()
	f.tries++
	fail := f.tries <= f.fails
	f.mu.Unlock()
	if fail {
		return 0, false, errors.New("database is locked (SQLITE_BUSY)")
	}
	return f.Store.SearchDone(ctx, end, pause, expect, claim)
}

// The end of a search that cannot be saved the first time is saved again:
// the next search starts after the pause, not after the hold. Before, the
// search stayed running in the database and every search of every process
// waited up to the hold (4 minutes by default).
func TestTheEndOfASearchIsSavedAgainAfterAFailure(t *testing.T) {
	t.Parallel()
	e := newPaceEnv(t)
	st := e.svcs[0].Store
	var buf syncBuffer
	f := &flakyPace{Store: st, fails: 1}
	p := &Pacer{Store: f, Pause: pause, Hold: time.Hour, Now: e.now, Sleep: e.sleep, Log: slog.New(slog.NewTextHandler(&buf, nil))}
	ctx := context.Background()
	turn, err := p.Wait(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Done(ctx, turn); err != nil {
		t.Fatalf("Done: %v", err)
	}
	c, err := st.ClaimSearch(ctx, e.now().Add(pause), time.Time{}, pause, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if c.Busy || c.Claim == 0 {
		t.Errorf("claim after the pause = %+v: the search still counts as running", c)
	}
	if f.tries != 2 || !strings.Contains(buf.String(), "trying again") {
		t.Errorf("tries = %d, log:\n%s", f.tries, buf.String())
	}
}

// When it cannot be saved at all, Done says so after a few tries.
func TestTheEndOfASearchNotSavedIsAnError(t *testing.T) {
	t.Parallel()
	e := newPaceEnv(t)
	f := &flakyPace{Store: e.svcs[0].Store, fails: 100}
	p := &Pacer{Store: f, Pause: pause, Hold: time.Hour, Now: e.now, Sleep: e.sleep, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	turn, err := p.Wait(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Done(context.Background(), turn); err == nil || !strings.Contains(err.Error(), "SQLITE_BUSY") {
		t.Errorf("Done: %v, want the error", err)
	}
	if f.tries != doneTries {
		t.Errorf("tries = %d, want %d", f.tries, doneTries)
	}
}

// A long queue (ten «Cerca ora» and the scheduler) also passes the cap of
// MaxQueuedTurns: the wait is cut as before, and the warning does not blame
// the clock. Before, it said that the clock may have gone back.
func TestALongQueueIsNotBlamedOnTheClock(t *testing.T) {
	t.Parallel()
	e := newPaceEnv(t)
	st := e.svcs[0].Store
	ctx := context.Background()
	for range MaxQueuedTurns + 1 {
		if _, err := st.ReserveSearch(ctx, e.now(), pause, pause*MaxQueuedTurns, 0, time.Time{}); err != nil {
			t.Fatal(err)
		}
	}
	var logged bytes.Buffer
	p := &Pacer{Store: st, Pause: pause, Hold: time.Hour, Now: e.now, Sleep: e.sleep, Log: slog.New(slog.NewTextHandler(&logged, nil))}
	if _, err := p.Wait(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if w := e.waited(); len(w) != 1 || w[0] != pause*MaxQueuedTurns {
		t.Errorf("waits = %v, want one of %s", w, pause*MaxQueuedTurns)
	}
	if got := logged.String(); !strings.Contains(got, "level=WARN") || !strings.Contains(got, "a long queue") || strings.Contains(got, "than any queue explains") {
		t.Errorf("log = %q, want a warning that names the queue too", got)
	}
}
