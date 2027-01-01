package embedded

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/svcerr"
)

// blockReads makes every reading of the engine wait until the returned
// function is called, as a library holding its lock would, and counts the
// readings started by key.
func blockReads(t *testing.T, e *Engine) (release func(), started func(key string) int) {
	t.Helper()
	gate := make(chan struct{})
	var mu sync.Mutex
	counts := map[string]int{}
	e.readHook = func(key string) {
		mu.Lock()
		counts[key]++
		mu.Unlock()
		<-gate
	}
	var once sync.Once
	release = func() { once.Do(func() { close(gate) }) }
	t.Cleanup(release)
	started = func(key string) int {
		mu.Lock()
		defer mu.Unlock()
		return counts[key]
	}
	return release, started
}

// wantTimedOut fails unless err is the error of an engine that did not
// answer before the deadline.
func wantTimedOut(t *testing.T, what string, err error) {
	t.Helper()
	var se *svcerr.Error
	if !errors.As(err, &se) || se.Kind != svcerr.Unreachable || !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("%s with a blocked engine: %v, want an unreachable engine past the deadline", what, err)
	}
}

// A reading that stays blocked does not keep its caller past its context:
// List, ListAll and Get return at the deadline with an error of an engine
// that does not answer. The callers that come meanwhile, many and at once as
// the pages polling every second, join the reading running instead of
// starting one each; once the engine answers again the next reading is a new
// one and gives the torrents.
func TestReadsReturnWhenTheEngineIsBlocked(t *testing.T) {
	t.Parallel()
	s, _, hs := seeder(t, "Film", map[string]int{"film.mkv": 1 << 20})
	release, started := blockReads(t, s)

	const callers = 20
	const wait = 200 * time.Millisecond
	begin := time.Now()
	var wg sync.WaitGroup
	var late atomic.Int64
	for i := 0; i < callers; i++ {
		wg.Add(3)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), wait)
			defer cancel()
			_, err := s.List(ctx)
			wantTimedOut(t, "List", err)
			if time.Since(begin) > wait+2*time.Second {
				late.Add(1)
			}
		}()
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), wait)
			defer cancel()
			_, err := s.ListAll(ctx)
			wantTimedOut(t, "ListAll", err)
		}()
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), wait)
			defer cancel()
			_, err := s.Get(ctx, hs.V1)
			wantTimedOut(t, "Get", err)
		}()
	}
	wg.Wait()
	if n := late.Load(); n > 0 {
		t.Errorf("%d callers of List waited well past their deadline", n)
	}
	// A second round while the same readings are still blocked.
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	_, err := s.List(ctx)
	cancel()
	wantTimedOut(t, "List again", err)
	for _, key := range []string{"list", "list all", "get " + hs.V1} {
		if n := started(key); n != 1 {
			t.Errorf("readings %q started while blocked = %d, want 1 shared by all the callers", key, n)
		}
	}

	// Every caller has gone at its deadline; the readings still end and
	// leave nothing behind.
	release()
	waitNoReads(t, s)
	deadline := time.Now().Add(10 * time.Second)
	for {
		list, err := s.List(context.Background())
		if err == nil && len(list) == 1 && list[0].Has(hs.V1) && list[0].Progress == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("List after the engine answers again = %+v, %v; want the torrent", list, err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if got, err := s.Get(context.Background(), hs.V1); err != nil || got.Progress != 1 {
		t.Errorf("Get after the engine answers again = %+v, %v; want the complete torrent", got, err)
	}
}

// A context already ended starts no reading.
func TestReadWithAnEndedContext(t *testing.T) {
	t.Parallel()
	s, _, hs := seeder(t, "Film", map[string]int{"film.mkv": 1 << 20})
	_, started := blockReads(t, s)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.List(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("List with an ended context = %v, want canceled", err)
	}
	if _, err := s.Get(ctx, hs.V1); !errors.Is(err, context.Canceled) {
		t.Errorf("Get with an ended context = %v, want canceled", err)
	}
	if n := started("list") + started("get "+hs.V1); n != 0 {
		t.Errorf("readings started with an ended context = %d, want 0", n)
	}
}

// The errors of a reading reach every caller that joined it: a hash the
// engine does not have is ErrNoTorrent, not a timeout.
func TestReadErrorsReachTheCallers(t *testing.T) {
	t.Parallel()
	s, _, _ := seeder(t, "Film", map[string]int{"film.mkv": 1 << 20})
	const other = "0123456789abcdef0123456789abcdef01234567"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := s.Get(ctx, other); !errors.Is(err, download.ErrNoTorrent) {
		t.Errorf("Get of a hash not in the engine = %v, want ErrNoTorrent", err)
	}
}

// readsRunning returns the keys of the readings running.
func readsRunning(e *Engine) []string {
	e.reads.mu.Lock()
	defer e.reads.mu.Unlock()
	var keys []string
	for k := range e.reads.runs {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// joinedTo returns how many callers joined the reading of the key running,
// -1 when none runs.
func joinedTo(e *Engine, key string) int {
	e.reads.mu.Lock()
	defer e.reads.mu.Unlock()
	if f := e.reads.runs[key]; f != nil {
		return f.joined
	}
	return -1
}

// waitNoReads waits until no reading of the engine runs.
func waitNoReads(t *testing.T, e *Engine) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for len(readsRunning(e)) > 0 {
		if time.Now().After(deadline) {
			t.Fatalf("readings still running after they were released: %q, want none", readsRunning(e))
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Two callers joined to one reading of List (and of ListAll) get a slice
// each: what one changes in its own (the Download page sorts it) the other
// does not see, and the race detector sees no race.
func TestJoinedReadersGetTheirOwnSlice(t *testing.T) {
	t.Parallel()
	s, _, hs := seeder(t, "Film", map[string]int{"film.mkv": 1 << 20})
	for _, c := range []struct {
		key  string
		read func(context.Context) ([]download.Torrent, error)
	}{{"list", s.List}, {"list all", s.ListAll}} {
		release, started := blockReads(t, s)
		got := make(chan []download.Torrent, 2)
		for i := 0; i < 2; i++ {
			go func() {
				list, err := c.read(context.Background())
				if err != nil {
					t.Errorf("%s: %v", c.key, err)
				}
				got <- list
			}()
		}
		deadline := time.Now().Add(10 * time.Second)
		for started(c.key) != 1 || joinedTo(s, c.key) != 1 {
			if time.Now().After(deadline) {
				t.Fatalf("%s: readings started %d, callers joined %d; want 1 and 1", c.key, started(c.key), joinedTo(s, c.key))
			}
			time.Sleep(5 * time.Millisecond)
		}
		release()
		a, b := <-got, <-got
		if len(a) != 1 || len(b) != 1 || !a[0].Has(hs.V1) || !b[0].Has(hs.V1) {
			t.Fatalf("%s: got %+v and %+v, want the torrent in both", c.key, a, b)
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			a[0].Name = "changed"
			a[0].Progress = 0.5
		}()
		name, progress := b[0].Name, b[0].Progress
		<-done
		if b[0].Name != "Film" || name != "Film" || progress != 1 {
			t.Errorf("%s: the other caller sees %q at %v, want Film at 1: the slice is shared", c.key, b[0].Name, b[0].Progress)
		}
		waitNoReads(t, s)
	}
}

// Close does not wait for a reading that is blocked: it ends in time. Once
// the reading goes on after Close, nothing panics and its callers still
// there get a value or an error, never a wait without end. Both where the
// reading can be blocked: before it looks at the engine (the library's lock
// in snapshot), and after, reading torrents of a library already closed.
func TestCloseWithABlockedReading(t *testing.T) {
	t.Parallel()
	for _, past := range []bool{false, true} {
		name := map[bool]string{false: "before the snapshot", true: "past the snapshot"}[past]
		t.Run(name, func(t *testing.T) {
			s, _, hs := seeder(t, "Film", map[string]int{"film.mkv": 1 << 20})
			gate := make(chan struct{})
			var once sync.Once
			release := func() { once.Do(func() { close(gate) }) }
			t.Cleanup(release)
			inside := make(chan struct{})
			type result struct {
				list []download.Torrent
				err  error
			}
			res := make(chan result, 1)
			go func() {
				// A caller with no deadline, waiting for the reading to end.
				list, err := shared(context.Background(), s, "test", "test", func() ([]download.Torrent, error) {
					if !past {
						close(inside)
						<-gate
					}
					entries, err := s.snapshot("test")
					if err != nil {
						return nil, err
					}
					if past {
						close(inside)
						<-gate
					}
					var out []download.Torrent
					for _, en := range entries {
						out = append(out, s.torrentOf(en))
					}
					return out, nil
				})
				res <- result{list, err}
			}()
			<-inside
			// A caller that leaves at its deadline meanwhile.
			ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
			_, err := shared(ctx, s, "test", "test", func() ([]download.Torrent, error) { return nil, nil })
			cancel()
			wantTimedOut(t, "a joined caller", err)

			closed := make(chan error, 1)
			go func() { closed <- s.Close() }()
			select {
			case err := <-closed:
				if err != nil {
					t.Errorf("Close: %v", err)
				}
			case <-time.After(30 * time.Second):
				t.Fatal("Close waits for the blocked reading")
			}
			release()
			select {
			case r := <-res:
				switch {
				case !past && r.err == nil:
					t.Errorf("reading started after Close = %+v, want the error of a closed engine", r.list)
				case past && r.err != nil:
					t.Errorf("reading of a closed library = %v, want the torrents it had", r.err)
				case past && (len(r.list) != 1 || !r.list[0].Has(hs.V1)):
					t.Errorf("reading of a closed library = %+v, want the torrent", r.list)
				}
			case <-time.After(30 * time.Second):
				t.Fatal("the caller of the reading still waits after Close and the release")
			}
			waitNoReads(t, s)
			if _, err := s.List(context.Background()); err == nil {
				t.Error("List after Close answered, want the error of a closed engine")
			}
		})
	}
}

// List and ListAll give every caller a copy of the slice of a shared
// reading (slices.Clone): a copy of the values, enough while a Torrent holds
// no reference. A field that holds one (slice, map, pointer, channel,
// function, interface), in Torrent or in a struct inside it, would be shared
// again by the callers joined to one reading. A time.Time is a value: its
// pointer is to its zone, which nothing changes through it.
func TestTorrentHoldsNoReference(t *testing.T) {
	t.Parallel()
	var walk func(typ reflect.Type, path string)
	walk = func(typ reflect.Type, path string) {
		for i := 0; i < typ.NumField(); i++ {
			f := typ.Field(i)
			name := path + "." + f.Name
			if f.Type == reflect.TypeOf(time.Time{}) {
				continue
			}
			switch k := f.Type.Kind(); k {
			case reflect.Slice, reflect.Map, reflect.Pointer, reflect.Chan, reflect.Func, reflect.Interface, reflect.UnsafePointer:
				t.Errorf("%s is a %s: the callers joined to a shared reading would share it; review the copy of the shared readings (slices.Clone in List and ListAll, reads.go)", name, k)
			case reflect.Struct:
				walk(f.Type, name)
			case reflect.Array:
				if e := f.Type.Elem(); e.Kind() != reflect.Struct {
					walk(reflect.StructOf([]reflect.StructField{{Name: "Elem", Type: e}}), name+"[]")
				} else {
					walk(e, name+"[]")
				}
			}
		}
	}
	walk(reflect.TypeOf(download.Torrent{}), "download.Torrent")
}
