package requests

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"modernc.org/sqlite"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/store"
)

// A service that falls at a point of its work (messages 570 and 624). What lasts
// changes only at the commits of the database, at the calls that change the
// client and at the operations on the files: each is a point, counted here
// while the service works, and it falls at one of them, before it is done.
//
//   - stopped, as at a deploy: the context is cancelled there, and the service
//     goes on along its error paths. What it was doing may be done all the same,
//     with no answer.
//   - killed: from there on nothing is written, whatever the code still running
//     does, the deferred functions too. The commits are refused by SQLite, the
//     client does not answer, and the folder of the library and of the downloads
//     is moved away until the restart.
//
// The code in service knows nothing of it: the points are the hooks of SQLite,
// the fake client, Importer.Link and swapStep, which the tests had already.
// Between two removals with no commit in between, outside a swap, there is no
// point.
type falls struct {
	t      *testing.T
	e      *swapEnv
	kill   bool   // how it falls: killed, or stopped
	copies bool   // the library is on another disk: files are copied, not linked
	only   string // when set, the points whose name begins with it are the only ones

	mu     sync.Mutex
	on     bool // the service is at work
	left   int  // points to the fall, that one included; 0: none
	down   bool
	killed bool
	cancel context.CancelFunc

	// With rnd it falls again and again, once every mean points on average,
	// stopped or killed (TestRandomFallsKeepTheRules).
	rnd  *rand.Rand
	mean int
	told func(string)
	// sentIn are the torrents sent by a piece of work that fell: taken back, or
	// never recorded, they may be sent once more; byHand those of a work that
	// sends before it records, killed: with no row they are among the orphans
	// (adopt.go, «Orfani»).
	sentIn, byHand map[string]int

	at     []string // where it fell, each time
	points int      // passed in all
}

// fallsOf are the worlds that fall, by the path of their database.
var fallsOf sync.Map

func init() {
	sqlite.RegisterConnectionHook(func(conn sqlite.ExecQuerierContext, dsn string) error {
		path, _, _ := strings.Cut(strings.TrimPrefix(dsn, "file:"), "?")
		f, ok := fallsOf.Load(path)
		if !ok {
			return nil
		}
		conn.(sqlite.HookRegisterer).RegisterCommitHook(func() int32 {
			if f.(*falls).point("commit") {
				return 1 // SQLite rolls it back
			}
			return 0
		})
		return nil
	})
}

// falling makes the service of w ready to fall: nothing falls until left is set.
func (w *swapEnv) falling(t *testing.T, kill, copies bool) *falls {
	t.Helper()
	f := &falls{t: t, e: w, kill: kill, copies: copies, sentIn: map[string]int{}, byHand: map[string]int{}}
	w.svc.Torrents = &silentClient{w.svc.Torrents}
	fallsOf.Store(w.path, f)
	t.Cleanup(func() { fallsOf.Delete(w.path) })
	w.falls = f
	w.im.Link = func(from, to string) error {
		if f.point("link") {
			return syscall.EIO
		}
		if f.copies && !strings.HasSuffix(from, ".partial") {
			return syscall.EXDEV
		}
		return os.Link(from, to)
	}
	w.qbt.Dead = func(op string) (dead bool) {
		if op == "add" || op == "delete" {
			return f.point("client " + op)
		}
		return f.dead()
	}
	// The first download of the world, of another request, is no part of this.
	if err := w.st.DeleteGrab(ctx, w.monitorEnv.grab.ID); err != nil {
		t.Fatal(err)
	}
	f.restart()
	return f
}

// point is a point where the service may fall; dead: what it was to do does not
// happen, and nothing after it.
func (f *falls) point(name string) (dead bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case !f.on:
		return false
	case f.down:
		return f.killed
	case !strings.HasPrefix(name, f.only):
		return false
	}
	f.points++
	if f.left == 0 {
		return false
	}
	if f.left--; f.left > 0 {
		return false
	}
	f.down, f.killed = true, f.kill
	how := "stopped at "
	if f.killed {
		how = "killed at "
		if err := os.Rename(f.e.root, f.e.root+".kept"); err != nil {
			f.t.Errorf("fall: %v", err)
		}
	} else {
		f.cancel()
	}
	f.at = append(f.at, how+name)
	if f.told != nil {
		f.told(how + name)
	}
	return f.killed
}

func (f *falls) dead() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.on && f.down && f.killed
}

// serve runs one piece of work of the service, and starts a new service when it
// fell: fell says so, and the error is of who was there no more.
func (e *monitorEnv) serve(work func(ctx context.Context) error) (err error, fell bool) {
	return e.serves(false, work)
}

// serves is serve; first says that the work sends a torrent before it records it.
func (e *monitorEnv) serves(first bool, work func(ctx context.Context) error) (err error, fell bool) {
	f := e.falls
	if f == nil {
		return work(context.Background()), false
	}
	stop, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.mu.Lock()
	f.on, f.cancel = true, cancel
	f.mu.Unlock()
	before := len(e.qbt.added)
	err = work(stop)
	f.mu.Lock()
	f.on, fell = false, f.down
	f.mu.Unlock()
	if !fell {
		return err, false
	}
	for _, h := range e.qbt.added[before:] {
		f.sentIn[h]++
		if first && f.killed {
			f.byHand[h]++
		}
	}
	if f.killed {
		// What the code wrote after the end is where the folder was.
		if rerr := os.RemoveAll(f.e.root); rerr != nil {
			f.t.Fatal(rerr)
		}
		if rerr := os.Rename(f.e.root+".kept", f.e.root); rerr != nil {
			f.t.Fatal(rerr)
		}
	}
	f.restart()
	return nil, true
}

// restart is a new service on the same database, files and client.
func (f *falls) restart() {
	f.t.Helper()
	f.e.st.Close()
	st, err := store.OpenExisting(f.e.path)
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { st.Close() })
	next, old := &Service{}, reflect.ValueOf(f.e.svc).Elem()
	for i := range old.NumField() {
		if old.Type().Field(i).IsExported() {
			reflect.ValueOf(next).Elem().Field(i).Set(old.Field(i))
		}
	}
	next.Store, next.swapStep = st, func(step string, n int) error {
		if f.point("swap " + step) {
			return errors.New("the service is down")
		}
		return nil
	}
	f.e.st, f.e.svc = st, next
	f.down, f.killed = false, false
	if f.rnd != nil && f.left == 0 {
		f.left, f.kill = 1+f.rnd.IntN(2*f.mean), f.rnd.IntN(2) == 0
	}
}

// silentClient does what it was asked even when the service stops meanwhile, and
// then nobody hears its answer.
type silentClient struct{ Torrents }

func (c *silentClient) Add(ctx context.Context, opts download.AddOptions) error {
	return cmp.Or(c.Torrents.Add(context.WithoutCancel(ctx), opts), ctx.Err())
}

func (c *silentClient) Delete(ctx context.Context, hash string, files bool) error {
	return cmp.Or(c.Torrents.Delete(context.WithoutCancel(ctx), hash, files), ctx.Err())
}

// steady stops the falls until again is called.
func (f *falls) steady() (again func()) {
	left := f.left
	f.left = 0
	return func() { f.left = left }
}

// settled gives the service a few rounds with no other fall, past the time a send
// is left alone (reservedGrace).
func (f *falls) settled(t *testing.T) {
	t.Helper()
	defer f.steady()()
	for range 4 {
		f.e.now = f.e.now.Add(6 * time.Minute)
		f.e.svc.MatchPending(ctx)
		f.e.check(t)
	}
}

// follows says whether a download has the torrent of a hash.
func (w *swapEnv) follows(t *testing.T, hash string) bool {
	t.Helper()
	grabs, err := w.st.Grabs(ctx, w.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	return slices.ContainsFunc(grabs, func(g store.Grab) bool { return slices.Contains(g.IDs(), hash) })
}

// adrift are the torrents of the client nobody will ever take care of: no
// download has them, or only downloads replaced whose torrent was to go and that
// nobody marked. The ones a person put there (own), and those of byHand, are the
// orphans of the page.
func (f *falls) adrift(t *testing.T, own map[string]bool) (out []string) {
	t.Helper()
	grabs, err := f.e.st.Grabs(ctx, f.e.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, tr := range f.e.qbt.Entries {
		theirs := slices.DeleteFunc(slices.Clone(grabs), func(g store.Grab) bool { return !slices.Contains(g.IDs(), tr.Hash) })
		switch {
		case len(theirs) == 0 && !own[tr.Hash] && f.byHand[tr.Hash] == 0:
			out = append(out, tr.Hash+" "+tr.Name+": of no download")
		case len(theirs) > 0 && !slices.ContainsFunc(theirs, func(g store.Grab) bool { return g.State != store.GrabReplaced || g.RemovePending }):
			out = append(out, fmt.Sprintf("%s: replaced and never removed (%q)", theirs[0].Title, theirs[0].Note))
		}
	}
	return out
}

// noteless are the downloads that wait for a person and do not say why.
func (f *falls) noteless(t *testing.T) (out []string) {
	t.Helper()
	grabs, err := f.e.st.Grabs(ctx, f.e.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range grabs {
		switch g.State {
		case store.GrabImportFailed, store.GrabMissing, store.GrabStalled, store.GrabHeld:
			if strings.TrimSpace(g.Note) == "" {
				out = append(out, fmt.Sprintf("%s (%s)", g.Title, g.State))
			}
		}
	}
	return out
}
