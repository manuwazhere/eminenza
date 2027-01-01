package requests

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/download/downloadtest"
)

// errClient is a failure of the client that is no refusal and no silence.
var errClient = errors.New("boom")

// fakeClient is the in-memory client of this package's tests: a
// downloadtest.Fake with what it was asked in a form easy to compare, and
// the hooks the tests set. Like the Fake's, its fields change under Lock.
type fakeClient struct {
	downloadtest.Fake
	deletes []string // the removals made, "hash deleteFiles"
	added   []string // info hashes
	// files are the files of the torrents, by the hash they are listed
	// under: a torrent added says none until the test gives them.
	files map[string][]download.File
	// beforeAdd, when set, runs at each Add before the fake does anything
	// (and without its lock): a test puts there what happens while a
	// torrent is being sent.
	beforeAdd func()
	// during, when set, runs at every other call, in the same way: what
	// happens while the client answers. op is "list", "get", "files" or
	// "delete".
	during func(op string)
	// addPath, when set, is the folder of the torrents added: their
	// content path is addPath/hash.
	addPath string
	// clock, when set, is when the torrents added are added.
	clock func() time.Time

	logged int // of Fake.Deletes, those in deletes
}

func newFakeClient(entries ...downloadtest.Entry) *fakeClient {
	f := &fakeClient{}
	f.Entries = entries
	f.During = f.call
	f.OnAdd = f.shape
	return f
}

// call is what happens at a call, before the fake answers.
func (f *fakeClient) call(op string) {
	switch {
	case op == "add" && f.beforeAdd != nil:
		f.beforeAdd()
	case op != "add" && f.during != nil:
		f.during(op)
	}
	if op == "files" {
		f.Lock()
		defer f.Unlock()
		for i := range f.Entries {
			f.Entries[i].Files = f.files[f.Entries[i].Hash]
		}
	}
}

// shape makes a torrent just added the one the test wants, and records it.
func (f *fakeClient) shape(e *downloadtest.Entry) {
	h := e.InfoHashV1
	if h == "" {
		h = e.Hash
	}
	f.added = append(f.added, h)
	if f.addPath != "" {
		e.ContentPath = f.addPath + "/" + e.Hash
	}
	if f.clock != nil {
		e.AddedAt = time.Unix(f.clock().Unix(), 0) // whole seconds, as qBittorrent says it
	}
}

// Delete is the Fake's, recorded in deletes, with an answer or without.
func (f *fakeClient) Delete(ctx context.Context, hash string, files bool) error {
	err := f.Fake.Delete(ctx, hash, files)
	f.Lock()
	defer f.Unlock()
	for ; f.logged < len(f.Deletes); f.logged++ {
		d := f.Deletes[f.logged]
		text := " false"
		if d.Files {
			text = " true"
		}
		f.deletes = append(f.deletes, d.Hash+text)
	}
	return err
}

// tell puts a torrent in the state qBittorrent calls word, as its adapter
// reads it (internal/qbt, stateOf and checking).
func tell(e *downloadtest.Entry, word string) {
	e.Detail, e.Checking = word, strings.HasPrefix(word, "checking")
	switch word {
	case "stalledUP":
		e.State = download.StateActive
	case "stalledDL":
		e.State = download.StateStalled
	case "metaDL":
		e.State = download.StateMeta
	case "stoppedDL", "pausedDL", "stoppedUP", "pausedUP":
		e.State = download.StatePaused
	case "moving", "allocating", "checkingUP", "checkingDL", "checkingResumeData":
		e.State = download.StateSettling
	case "missingFiles", "error":
		e.State = download.StateError
	default:
		panic("no state for " + word)
	}
}

// lastAnswer removes a torrent and answers, and the service is stopped right
// after: what follows the answer has its context over.
type lastAnswer struct {
	Torrents
	stop context.CancelFunc
}

func (l lastAnswer) Delete(ctx context.Context, hash string, files bool) error {
	err := l.Torrents.Delete(ctx, hash, files)
	l.stop()
	return err
}

// The service stopped right after the removal of the old torrent keeps the
// mark of the replacement, and the next round finds the torrent gone and
// clears it. The random falls passed here only by chance, when an answer over
// HTTP came before the end of its context.
func TestAStopAfterTheRemovalLeavesTheMark(t *testing.T) {
	t.Parallel()
	e := newAdoptEnv(t)
	_, oldHash := cutReplacement(t, e)
	all := e.svc.Torrents
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	e.svc.Torrents = lastAnswer{all, stop}
	e.svc.Check(ctx, false)
	if len(e.qbt.deletes) != 1 || e.qbt.deletes[0] != oldHash+" true" || len(e.pending(t)) != 1 {
		t.Fatalf("deletes %v, pending %+v; want the torrent gone and the mark still there", e.qbt.deletes, e.pending(t))
	}
	e.svc.Torrents = all
	if _, err := e.svc.Check(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if len(e.qbt.deletes) != 1 || len(e.pending(t)) != 0 {
		t.Errorf("deletes %v, pending %+v; want nothing left to do", e.qbt.deletes, e.pending(t))
	}
}
