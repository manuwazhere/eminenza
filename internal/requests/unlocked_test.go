package requests

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// hookIndexer calls file before it answers each Download: an error of file
// is the answer.
type hookIndexer struct {
	indexer.Indexer
	file func(ctx context.Context, r indexer.Release) error
}

func (h *hookIndexer) Download(ctx context.Context, r indexer.Release) (indexer.Payload, error) {
	if h.file != nil {
		if err := h.file(ctx, r); err != nil {
			return indexer.Payload{}, err
		}
	}
	return h.Indexer.Download(ctx, r)
}

// hookTMDB calls read before each answer.
type hookTMDB struct {
	Metadata
	read func(ctx context.Context, what string) error
}

func (h *hookTMDB) Movie(ctx context.Context, id int) (tmdb.Movie, error) {
	if err := h.read(ctx, "movie"); err != nil {
		return tmdb.Movie{}, err
	}
	return h.Metadata.Movie(ctx, id)
}

func (h *hookTMDB) Show(ctx context.Context, id int) (tmdb.Show, error) {
	if err := h.read(ctx, "show"); err != nil {
		return tmdb.Show{}, err
	}
	return h.Metadata.Show(ctx, id)
}

func (h *hookTMDB) Season(ctx context.Context, id, n int) (tmdb.Season, error) {
	if err := h.read(ctx, "season"); err != nil {
		return tmdb.Season{}, err
	}
	return h.Metadata.Season(ctx, id, n)
}

// onFile and onTMDB put the hooks on the service of e.
func (e *env) onFile(f func(ctx context.Context, r indexer.Release) error) {
	e.svc.Indexer = &hookIndexer{Indexer: e.svc.Indexer, file: f}
}

func (e *env) onTMDB(f func(ctx context.Context, what string) error) {
	e.svc.TMDB = &hookTMDB{Metadata: e.svc.TMDB, read: f}
}

// free fails the test when the lock of the request is held.
func (e *env) free(t *testing.T, id int64, during string) {
	t.Helper()
	unlocked(t, e.svc, id, during)
}

// unlocked is free for any service; the lock of the rounds of the monitor
// must be free too.
func unlocked(t *testing.T, s *Service, id int64, during string) {
	t.Helper()
	if !s.checkMu.TryLock() {
		t.Errorf("checkMu is held during %s", during)
	} else {
		s.checkMu.Unlock()
	}
	unlock, ok := s.Store.RequestLocks().TryLock(id)
	if !ok {
		t.Errorf("the lock of the request is held during %s", during)
		return
	}
	unlock()
}

// states are the items of a request, to compare before and after.
func (e *env) states(t *testing.T, id int64) []store.Item {
	t.Helper()
	items, err := e.st.Items(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	return items
}

const filmAlt = "Il.Nome.Della.Rosa.1986.ITA.1080p.WEB-DL.x264-DDD"

// takeByHand is a download taken by hand for an item, as an adoption or
// «Usa questa» writes it.
func (e *env) takeByHand(t *testing.T, id int64, season, episode int) {
	t.Helper()
	if _, err := e.st.AddGrab(ctx, store.Grab{RequestID: id, Season: season, Episode: episode, ReleaseID: "byhand", InfoHash: strings.Repeat("ee", 20),
		Title: "A mano", Method: MethodAdopted, State: store.GrabDownloading}); err != nil {
		t.Error(err)
	}
	if err := e.st.SetItem(ctx, id, season, episode, store.StateSent, "a mano"); err != nil {
		t.Error(err)
	}
}

// No lock of the request while TMDB or an indexer is waited for, whoever
// asks (message 523, 2).
func TestNoLockWhileAServiceIsWaitedFor(t *testing.T) {
	pack, ep := "Serie.Finta.S01.ITA.1080p.WEB-DL.x264-GRP", "Serie.Finta.S01E01.ITA.1080p.WEB-DL.x264-GRP"
	for name, tc := range map[string]struct {
		found []indexer.Release
		run   func(e *env, movie, show int64) error
		files int
		tmdb  int
	}{
		"Process, film": {[]indexer.Release{rel(movieA, gibs(8), 9)}, func(e *env, m, _ int64) error { _, err := e.svc.Process(ctx, m, false); return err }, 1, 1},
		"Process, show": {[]indexer.Release{rel(pack, gibs(4), 9)}, func(e *env, _, s int64) error { _, err := e.svc.Process(ctx, s, false); return err }, 1, 2},
		"ProcessItem, film": {[]indexer.Release{rel(movieA, gibs(8), 9)}, func(e *env, m, _ int64) error {
			_, err := e.svc.ProcessItem(ctx, m, 0, 0, false)
			return err
		}, 1, 1},
		"ProcessItem, pack": {[]indexer.Release{rel(pack, gibs(4), 9)}, func(e *env, _, s int64) error {
			_, err := e.svc.ProcessItem(ctx, s, 1, 0, false)
			return err
		}, 1, 2},
		"ProcessItem, episode": {[]indexer.Release{rel(ep, gibs(2), 9)}, func(e *env, _, s int64) error {
			_, err := e.svc.ProcessItem(ctx, s, 1, 1, false)
			return err
		}, 1, 2},
		"ResearchItem, episode": {[]indexer.Release{rel(ep, gibs(2), 9)}, func(e *env, _, s int64) error {
			if err := e.st.SetItem(ctx, s, 1, 1, store.StateNotFound, ""); err != nil {
				return err
			}
			_, err := e.svc.ResearchItem(ctx, s, 1, 1)
			return err
		}, 1, 2},
		"ResearchItem, list only": {[]indexer.Release{rel(movieA, gibs(8), 9)}, func(e *env, m, _ int64) error {
			if err := e.st.SetItem(ctx, m, 0, 0, store.StateSent, ""); err != nil {
				return err
			}
			_, err := e.svc.ResearchItem(ctx, m, 0, 0)
			return err
		}, 0, 1},
		"SendOverLimitPack": {[]indexer.Release{rel(pack, gibs(400), 9)}, func(e *env, _, s int64) error {
			if _, err := e.svc.ProcessItem(ctx, s, 1, 0, false); err != nil {
				return err
			}
			_, err := e.svc.SendOverLimitPack(ctx, s, 1)
			return err
		}, 1, 2},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.tmdb.seasons[1] = season(1, 3, "2025-01-05")
			m, s := e.movieRequest(t), e.showRequest(t, 1)
			e.finds(tc.found...)
			files, reads := 0, 0
			e.onFile(func(context.Context, indexer.Release) error {
				files++
				e.free(t, m.ID, "a file")
				e.free(t, s.ID, "a file")
				return nil
			})
			e.onTMDB(func(_ context.Context, what string) error {
				reads++
				e.free(t, m.ID, "TMDB, "+what)
				e.free(t, s.ID, "TMDB, "+what)
				return nil
			})
			if err := tc.run(e, m.ID, s.ID); err != nil {
				t.Fatal(err)
			}
			if files != tc.files || reads != tc.tmdb || len(e.qbt.added) != tc.files {
				t.Errorf("%d files, %d reads of TMDB, %d sent; want %d, %d, %d", files, reads, len(e.qbt.added), tc.files, tc.tmdb, tc.files)
			}
		})
	}
}

// deleting deletes the request from another goroutine, as the web does, and
// waits for the context of the caller to end.
func (e *env) deleting(t *testing.T, id int64, done chan<- error) func(ctx context.Context) error {
	return func(rctx context.Context) error {
		go func() {
			d := &Deleter{Store: e.st}
			plan, err := d.Plan(ctx, id, DBOnly)
			if err == nil {
				_, err = d.Execute(ctx, plan)
			}
			done <- err
		}()
		select {
		case <-rctx.Done():
			return rctx.Err()
		case <-time.After(5 * time.Second):
			t.Error("the delete does not stop the run")
			return errors.New("too late")
		}
	}
}

// A delete of the request stops a file being fetched, or a read of TMDB, at
// once: the run ends as a stopped search, with nothing sent or written.
func TestADeleteStopsAFileAndTMDB(t *testing.T) {
	check := func(t *testing.T, e *env, err error, done <-chan error) {
		t.Helper()
		if !errors.Is(err, ErrSearchStopped) {
			t.Errorf("err = %v, want ErrSearchStopped", err)
		}
		if derr := <-done; derr != nil {
			t.Errorf("delete: %v", derr)
		}
		if len(e.qbt.added) != 0 {
			t.Errorf("sent %v", e.qbt.added)
		}
	}
	for _, where := range []string{"file", "tmdb"} {
		for _, auto := range []bool{false, true} {
			e := newEnv(t)
			m := e.movieRequest(t)
			e.finds(rel(movieA, gibs(8), 9), rel(movieB, gibs(8), 8))
			done := make(chan error, 1)
			stop := e.deleting(t, m.ID, done)
			if where == "file" {
				e.onFile(func(ctx context.Context, _ indexer.Release) error { return stop(ctx) })
			} else {
				e.onTMDB(func(ctx context.Context, _ string) error { return stop(ctx) })
			}
			var err error
			if auto {
				_, err = e.svc.ProcessItem(ctx, m.ID, 0, 0, false)
			} else {
				_, err = e.svc.Process(ctx, m.ID, false)
			}
			check(t, e, err, done)
		}
	}
	t.Run("resend", func(t *testing.T) {
		e := refusedMovie(t, qbtRejected, movieA, movieB)
		e.qbt.addErr = nil
		done := make(chan error, 1)
		stop := e.deleting(t, e.req.ID, done)
		e.onFile(func(ctx context.Context, _ indexer.Release) error { return stop(ctx) })
		_, err := e.svc.ProcessItem(ctx, e.req.ID, 0, 0, false)
		check(t, e.env, err, done)
		if e.searches() != 0 {
			t.Error("searched after the delete")
		}
	})
}

// A run stopped while a file is fetched writes no state, also when the
// request is still there: what was refused before stays refused.
func TestAStoppedFetchWritesNoState(t *testing.T) {
	for name, stop := range map[string]func(e *env, id int64, cancel func()){
		"delete":           func(e *env, id int64, _ func()) { e.st.RequestSearches().Stop(ctx, id, 0) },
		"canceled context": func(_ *env, _ int64, cancel func()) { cancel() },
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.tmdb.seasons[1] = season(1, 3, "2025-01-05")
			m, s := e.movieRequest(t), e.showRequest(t, 1)
			for _, tc := range []struct {
				id              int64
				season, episode int
				title           string
			}{{m.ID, 0, 0, movieA}, {s.ID, 1, 0, "Serie.Finta.S01.ITA.1080p.WEB-DL.x264-GRP"}, {s.ID, 1, 1, "Serie.Finta.S01E01.ITA.1080p.WEB-DL.x264-GRP"}} {
				e.finds(rel(tc.title, gibs(4), 9))
				rctx, cancel := context.WithCancel(ctx)
				e.svc.Indexer = &hookIndexer{Indexer: e.ix, file: func(context.Context, indexer.Release) error {
					stop(e, tc.id, cancel)
					return errors.New("cut")
				}}
				before := e.states(t, tc.id)
				res, err := e.svc.ProcessItem(rctx, tc.id, tc.season, tc.episode, false)
				if err == nil {
					t.Errorf("%s: no error, %+v", tc.title, res)
				}
				if after := e.states(t, tc.id); !slices.Equal(before, after) {
					t.Errorf("%s: states %+v, were %+v", tc.title, after, before)
				}
				cancel()
			}
			if len(e.qbt.added) != 0 {
				t.Errorf("sent %v", e.qbt.added)
			}
		})
	}
}

// A release discarded by its page (a «guid:» ID, no hash known) while its
// file is fetched is not sent: refuseDiscarded knows hashes only. The next
// one goes.
func TestAReleaseDiscardedWhileItsFileIsFetched(t *testing.T) {
	e := newEnv(t)
	m := e.movieRequest(t)
	first := noHash("fake", "http://site/1", movieA, gibs(8))
	first.Seeders = 50
	second := rel(filmAlt, gibs(8), 1)
	e.finds(first, second)
	var asked []string
	e.onFile(func(_ context.Context, r indexer.Release) error {
		asked = append(asked, r.Title)
		if r.Title == movieA {
			return e.st.Discard(ctx, m.ID, r.ID(), r.Title, "annullata dall'utente")
		}
		return nil
	})
	if !strings.HasPrefix(first.ID(), "guid:") {
		t.Fatalf("ID %q", first.ID())
	}
	res, err := e.svc.ProcessItem(ctx, m.ID, 0, 0, false)
	if err != nil || res.Status != ItemSent || res.Pick.Release.Title != filmAlt {
		t.Fatalf("%+v, %v", res, err)
	}
	if len(asked) != 2 || len(e.qbt.added) != 1 {
		t.Errorf("asked %q, sent %d", asked, len(e.qbt.added))
	}
}

// An item taken by hand while a file is fetched or TMDB read: the hand
// wins, its state stays, whether the file came or not.
func TestAnItemTakenMeanwhileIsLeft(t *testing.T) {
	for name, ferr := range map[string]error{"file had": nil, "file not had": errors.New("site answered 500")} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.tmdb.seasons[1] = season(1, 3, "2025-01-05")
			m, s := e.movieRequest(t), e.showRequest(t, 1)
			for _, tc := range []struct {
				id    int64
				seas  int
				title string
			}{{m.ID, 0, movieA}, {s.ID, 1, "Serie.Finta.S01.ITA.1080p.WEB-DL.x264-GRP"}} {
				e.finds(rel(tc.title, gibs(4), 9))
				e.svc.Indexer = &hookIndexer{Indexer: e.ix, file: func(context.Context, indexer.Release) error {
					e.takeByHand(t, tc.id, tc.seas, 0)
					return ferr
				}}
				if _, err := e.svc.ProcessItem(ctx, tc.id, tc.seas, 0, false); !errors.Is(err, ErrItemCovered) {
					t.Errorf("%s: err = %v, want ErrItemCovered", tc.title, err)
				}
				if it := e.states(t, tc.id)[0]; it.State != store.StateSent || it.Note != "a mano" {
					t.Errorf("%s: item %+v", tc.title, it)
				}
			}
			if len(e.qbt.added) != 0 {
				t.Errorf("sent %v", e.qbt.added)
			}
		})
	}
	t.Run("TMDB", func(t *testing.T) {
		e := newEnv(t)
		m := e.movieRequest(t)
		e.finds(rel(movieA, gibs(8), 9))
		e.onTMDB(func(context.Context, string) error { e.takeByHand(t, m.ID, 0, 0); return nil })
		if _, err := e.svc.ProcessItem(ctx, m.ID, 0, 0, false); !errors.Is(err, ErrAlreadySent) {
			t.Errorf("err = %v, want ErrAlreadySent", err)
		}
		if len(e.ix.queries) != 0 || len(e.qbt.added) != 0 {
			t.Error("searched or sent for an item taken")
		}
	})
}

// A file that takes too long is one not had: the next release is tried;
// when the files took all the time of the item the others are not asked.
func TestFilesHaveALimit(t *testing.T) {
	wait := func(asked *int, slow ...string) func(context.Context, indexer.Release) error {
		return func(ctx context.Context, r indexer.Release) error {
			*asked++
			if !slices.Contains(slow, r.Title) {
				return nil
			}
			<-ctx.Done()
			return ctx.Err()
		}
	}
	t.Run("one file", func(t *testing.T) {
		e := newEnv(t)
		m := e.movieRequest(t)
		e.finds(rel(movieA, gibs(8), 90), rel(movieB, gibs(8), 1))
		e.svc.FileTimeout = 20 * time.Millisecond
		asked := 0
		e.onFile(wait(&asked, movieA))
		res, err := e.svc.ProcessItem(ctx, m.ID, 0, 0, false)
		if err != nil || res.Status != ItemSent || res.Pick.Release.Title != movieB || asked != 2 {
			t.Fatalf("%+v, %v, asked %d", res, err, asked)
		}
	})
	t.Run("the item", func(t *testing.T) {
		e := newEnv(t)
		m := e.movieRequest(t)
		e.finds(rel(movieA, gibs(8), 90), rel(movieB, gibs(8), 50), rel(movieC, gibs(8), 1))
		e.svc.ItemFilesTimeout = 20 * time.Millisecond
		asked := 0
		e.onFile(wait(&asked, movieA, movieB, movieC))
		res, err := e.svc.ProcessItem(ctx, m.ID, 0, 0, false)
		if err != nil || res.Status != ItemChosen || !errors.Is(res.Err, ErrNotFetched) || asked != 1 {
			t.Fatalf("%+v, %v, asked %d", res, err, asked)
		}
		if !strings.Contains(res.Note, "1 release accettata ma non scaricabile (fake non ha dato il file)") || !strings.HasSuffix(res.Note, "e si provano le successive") {
			t.Errorf("note %q", res.Note)
		}
	})
	t.Run("the retry", func(t *testing.T) {
		e := refusedMovie(t, qbtRejected, movieA, movieB)
		e.qbt.addErr = nil
		e.svc.ItemFilesTimeout = 20 * time.Millisecond
		asked := 0
		e.onFile(wait(&asked, movieA, movieB))
		res, err := e.svc.ProcessItem(ctx, e.req.ID, 0, 0, false)
		if err != nil || res.Status != ItemChosen || !errors.Is(res.Err, ErrNotFetched) || asked != 1 || e.searches() != 0 {
			t.Fatalf("%+v, %v, asked %d, %d searches", res, err, asked, e.searches())
		}
	})
}

// The queue of the copies goes on while a file is fetched, but never two
// requests at once to one indexer read through the solver: whichever is
// second waits.
func TestTheCopiesAndAFileOfTheSameSlowSite(t *testing.T) {
	short := func(t *testing.T) context.Context {
		c, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
		t.Cleanup(cancel)
		return c
	}
	q := NewCopyQueue()
	endFile, err := q.fetching(ctx, slowIx, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.quiet(short(t), slowIx); err == nil {
		t.Error("a hash asked to the site a file comes from")
	}
	for _, other := range []string{"", "Lento due"} {
		end, err := q.quiet(short(t), other)
		if err != nil {
			t.Errorf("the queue waits for a file of another site (%q): %v", other, err)
			continue
		}
		end()
	}
	endFile()
	endHash, err := q.quiet(short(t), slowIx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.fetching(short(t), slowIx, false); err == nil {
		t.Error("a file asked to the site a hash is being read from")
	}
	var got atomic.Bool
	done := make(chan struct{})
	go func() {
		defer close(done)
		if end, err := q.fetching(ctx, slowIx, false); err == nil {
			got.Store(true)
			end()
		}
	}()
	time.Sleep(20 * time.Millisecond)
	if got.Load() {
		t.Error("the file did not wait for the hash")
	}
	endHash()
	<-done
	if !got.Load() || q.files[slowIx] != 0 {
		t.Errorf("file had %v, %d still counted", got.Load(), q.files[slowIx])
	}
}

// The file of a search from a slow site tells the queue (run.fetch).
func TestAFileFromASlowSiteIsTold(t *testing.T) {
	r := noHash(slowIx, "b", movieA, gibs(8))
	e, _, req, _ := queueEnv(t, nil, nil)
	told := 0
	ci := e.svc.Indexer.(*copyIndexer)
	e.svc.Indexer = &slowFile{copyIndexer: ci, on: func() {
		e.svc.Copies.mu.Lock()
		defer e.svc.Copies.mu.Unlock()
		told = e.svc.Copies.files[slowIx]
	}}
	held, err := e.svc.lockRequest(ctx, req.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer held.close()
	ru := &run{Service: e.svc, req: req, held: held, items: e.states(t, req.ID)}
	if _, err := ru.fetch(ctx, &Pick{Release: r}); err != nil || told != 1 {
		t.Errorf("told %d, %v", told, err)
	}
}

type slowFile struct {
	*copyIndexer
	on func()
}

func (s *slowFile) Download(ctx context.Context, r indexer.Release) (indexer.Payload, error) {
	s.on()
	return s.copyIndexer.Download(ctx, r)
}

// The other paths of a search: the retry from the saved list, the search of
// a blocked download and the one for the library (message 521, 2).
func TestNoLockInTheOtherSearches(t *testing.T) {
	hook := func(t *testing.T, s *Service, id int64) (reads, files *int) {
		reads, files = new(int), new(int)
		s.TMDB = &hookTMDB{Metadata: s.TMDB, read: func(_ context.Context, what string) error { *reads++; unlocked(t, s, id, what); return nil }}
		s.Indexer = &hookIndexer{Indexer: s.Indexer, file: func(context.Context, indexer.Release) error { *files++; unlocked(t, s, id, "a file"); return nil }}
		return reads, files
	}
	t.Run("retry", func(t *testing.T) {
		e := refusedMovie(t, qbtRejected, movieA)
		e.qbt.addErr = nil
		_, files := hook(t, e.svc, e.req.ID)
		if res, err := e.svc.ProcessItem(ctx, e.req.ID, 0, 0, false); err != nil || res.Status != ItemSent || *files != 1 || e.searches() != 0 {
			t.Errorf("%+v, %v, %d files", res, err, *files)
		}
	})
	t.Run("blocked", func(t *testing.T) {
		e := newMonitorEnv(t)
		g := e.grab
		g.State = store.GrabStalled
		if err := e.st.UpdateGrab(ctx, g); err != nil {
			t.Fatal(err)
		}
		e.svc.TMDB = &fakeTMDB{movie: tmdb.Movie{Details: tmdb.Details{ID: e.req.TMDBID, Title: e.req.Title, Year: e.req.Year}, Runtime: 100}}
		e.ix.search = func(indexer.Query) []indexer.Release { return nil }
		profile, err := scoring.Load("", 1)
		if err != nil {
			t.Fatal(err)
		}
		e.svc.Profile = profile
		reads, _ := hook(t, e.svc, e.req.ID)
		if res, err := e.svc.RefreshBlocked(ctx, e.req.ID, g.ID); err != nil || res.Failed || *reads != 1 {
			t.Errorf("%+v, %v, %d reads", res, err, *reads)
		}
	})
	t.Run("library", func(t *testing.T) {
		uw := newUpgradeWorld(t)
		reads, _ := hook(t, uw.svc, uw.req.ID)
		if _, err := uw.svc.UpgradeItem(ctx, uw.req.ID, 0, 0); err != nil || *reads != 1 {
			t.Errorf("%v, %d reads", err, *reads)
		}
	})
}

// While the file of a film is fetched: a round of the monitor ends, and
// whoever comes for the same film wins once, with one torrent sent.
func TestWhatComesWhileAFileIsFetched(t *testing.T) {
	for name, tc := range map[string]struct {
		during func(t *testing.T, e *env, id int64)
		want   error
		sent   string
	}{
		"a round of the monitor": {func(t *testing.T, e *env, _ int64) {
			if _, err := e.svc.Check(ctx, false); err != nil {
				t.Error(err)
			}
		}, nil, movieA},
		"a choice by hand": {func(t *testing.T, e *env, id int64) {
			found, err := e.st.Found(ctx, id, 0, 0)
			if err != nil {
				t.Fatal(err)
			}
			i := slices.IndexFunc(found, func(f store.FoundRelease) bool { return f.Title == filmAlt })
			plan, err := e.svc.PlanChoose(ctx, ChooseRequest{RequestID: id, ReleaseID: found[i].ReleaseID})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := e.svc.Adopt(ctx, plan); err != nil {
				t.Fatal(err)
			}
		}, ErrItemCovered, filmAlt},
		"another search of the film": {func(t *testing.T, e *env, id int64) {
			if res, err := e.svc.ProcessItem(ctx, id, 0, 0, false); err != nil || res.Status != ItemSent {
				t.Errorf("%+v, %v", res, err)
			}
		}, ErrItemCovered, movieA},
		"the torrent discarded elsewhere": {func(t *testing.T, e *env, id int64) {
			if err := e.st.Discard(ctx, id, rel(movieA, 0, 0).InfoHash, movieA, "annullata dall'utente"); err != nil {
				t.Error(err)
			}
		}, nil, filmAlt},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			m := e.movieRequest(t)
			first := noHash("fake", "http://site/1", movieA, gibs(8))
			first.Seeders = 50
			e.finds(first, rel(filmAlt, gibs(8), 1))
			var began atomic.Bool
			e.onFile(func(context.Context, indexer.Release) error {
				if !began.Swap(true) {
					tc.during(t, e, m.ID)
				}
				return nil
			})
			if _, err := e.svc.ProcessItem(ctx, m.ID, 0, 0, false); !errors.Is(err, tc.want) {
				t.Errorf("err = %v, want %v", err, tc.want)
			}
			grabs, _ := e.st.Grabs(ctx, m.ID)
			if len(e.qbt.added) != 1 || len(grabs) != 1 || grabs[0].Title != tc.sent {
				t.Errorf("sent %d, grabs %+v; want only %s", len(e.qbt.added), grabs, tc.sent)
			}
		})
	}
}

// The service stops while a file is fetched: nothing is left halfway, and
// the search of the next start sends the release.
func TestAStopDuringAFileAndTheNextStart(t *testing.T) {
	e := newEnv(t)
	m := e.movieRequest(t)
	e.finds(rel(movieA, gibs(8), 9))
	rctx, cancel := context.WithCancel(ctx)
	e.svc.Indexer = &hookIndexer{Indexer: e.ix, file: func(c context.Context, _ indexer.Release) error { cancel(); <-c.Done(); return c.Err() }}
	if _, err := e.svc.ProcessItem(rctx, m.ID, 0, 0, false); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v", err)
	}
	if grabs, _ := e.st.Grabs(ctx, m.ID); len(grabs) != 0 {
		t.Errorf("left %+v", grabs)
	}
	e.svc.Indexer = e.ix
	if res, err := e.svc.ProcessItem(ctx, m.ID, 0, 0, false); err != nil || res.Status != ItemSent || len(e.qbt.added) != 1 {
		t.Errorf("%+v, %v", res, err)
	}
}

// The queue of the copies compares the search just saved while the file of
// its best release is still being fetched.
func TestTheCopiesGoOnWhileAFileIsFetched(t *testing.T) {
	e := newEnv(t)
	m := e.movieRequest(t)
	ci := &copyIndexer{fakeIndexer: e.ix, hashes: map[string]string{"a": copyHash, "b": copyHash}}
	e.svc.Copies = NewCopyQueue()
	e.finds(copyPair()...)
	e.svc.Indexer = &slowFile{copyIndexer: ci, on: func() {
		if settled(t, e, m.ID); len(ci.guids()) != 2 {
			t.Errorf("asked %q while the file is fetched", ci.guids())
		}
	}}
	runCopies(t, e)
	if _, err := e.svc.ProcessItem(ctx, m.ID, 0, 0, false); err != nil {
		t.Fatal(err)
	}
}
