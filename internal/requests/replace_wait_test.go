package requests

import (
	"bytes"
	"context"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/download/downloadtest"
	"github.com/manuwazhere/eminenza/internal/store"
)

// pausingService is a downloader that can pause a torrent, as the embedded
// engine can: it records the pauses.
type pausingService struct {
	Torrents
	mu     *sync.Mutex
	paused *[]string
}

func (p pausingService) Pause(_ context.Context, hash string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	*p.paused = append(*p.paused, hash)
	return nil
}

// waitEnv is a replacement by hand of a torrent at 25% by a magnet with no
// metadata yet: before, the old torrent went at once
// and its files (the folder ESTA) stayed on the disk with no torrent
// (keptUnknown). With D38 the old one waits, paused, for the new one to
// have its folder.
type waitEnv struct {
	*adoptEnv
	old     store.Grab
	newHash string
	paused  []string
	mu      sync.Mutex
	logs    bytes.Buffer
}

const oldPath = savePath + "/" + movieName

func newWaitEnv(t *testing.T) *waitEnv {
	t.Helper()
	w := &waitEnv{adoptEnv: newAdoptEnv(t)}
	ctx := context.Background()
	oldHash := w.ours(movieName, 0.25)
	var err error
	w.old, err = w.st.AddGrab(ctx, store.Grab{RequestID: w.movie.ID, ReleaseID: oldHash, InfoHash: oldHash, Title: movieName, Method: "torrent"})
	if err != nil {
		t.Fatal(err)
	}
	w.st.SetItem(ctx, w.movie.ID, 0, 0, store.StateSent, "")
	w.svc.Torrents = pausingService{Torrents: w.svc.Torrents, mu: &w.mu, paused: &w.paused}
	w.svc.Log = slog.New(slog.NewTextHandler(&w.logs, nil))
	w.newHash = hash('9')
	w.qbt.Lock()
	w.qbt.Entries = append(w.qbt.Entries, downloadtest.Ours(download.Torrent{Hash: w.newHash, Name: movieName, State: download.StateMeta,
		Progress: 0, SavePath: savePath})) // a magnet: no content path yet
	w.qbt.Unlock()
	res := w.mustAdopt(t, AdoptRequest{RequestID: w.movie.ID, Hash: w.newHash, Replace: true})
	if !slices.Equal(res.Waiting, []string{w.old.InfoHash}) {
		t.Fatalf("waiting = %v, want the old torrent", res.Waiting)
	}
	return w
}

// setNewPath gives the new torrent its content path, as its metadata does.
func (w *waitEnv) setNewPath(path string) { w.setPath(w.newHash, path) }

// removeNew takes the new torrent away, as a person or the monitor would.
func (w *waitEnv) removeNew() {
	w.qbt.Lock()
	defer w.qbt.Unlock()
	w.qbt.Entries = slices.DeleteFunc(w.qbt.Entries, func(t downloadtest.Entry) bool { return t.Hash == w.newHash })
}

func (w *waitEnv) round(t *testing.T) {
	t.Helper()
	if _, err := w.svc.Check(context.Background(), false); err != nil {
		t.Fatal(err)
	}
}

func (w *waitEnv) deletes() []string {
	w.qbt.Lock()
	defer w.qbt.Unlock()
	return slices.Clone(w.qbt.deletes)
}

func (w *waitEnv) oldGrab(t *testing.T) store.Grab {
	t.Helper()
	gs, err := w.st.Grabs(context.Background(), w.movie.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range gs {
		if g.ID == w.old.ID {
			return g
		}
	}
	t.Fatalf("old grab gone: %+v", gs)
	return store.Grab{}
}

// The old torrent stays, paused, while the new one has no path, at the
// adoption and at every round of the monitor (told once); once the new one
// has its folder elsewhere, the monitor removes the old one with its files.
// Before, it went at once without them.
func TestReplacementWaitsForTheMetadataOfTheNew(t *testing.T) {
	t.Parallel()
	w := newWaitEnv(t)
	if d := w.deletes(); len(d) != 0 {
		t.Fatalf("deletes = %v at the adoption, want none", d)
	}
	if !slices.Equal(w.paused, []string{w.old.InfoHash}) {
		t.Errorf("paused = %v, want the old torrent", w.paused)
	}
	w.round(t)
	w.round(t)
	if d := w.deletes(); len(d) != 0 {
		t.Fatalf("deletes = %v while the new one has no path, want none", d)
	}
	if g := w.oldGrab(t); !g.RemovePending {
		t.Errorf("old grab = %+v, want its mark kept", g)
	}
	if n := strings.Count(w.logs.String(), "waits for the new one to have its metadata"); n != 1 {
		t.Errorf("told %d times that it waits, want once:\n%s", n, w.logs.String())
	}

	w.setNewPath(savePath + "/Altro")
	w.round(t)
	if want := w.old.InfoHash + " true"; !slices.Equal(w.deletes(), []string{want}) {
		t.Errorf("deletes = %v, want [%s]", w.deletes(), want)
	}
	g := w.oldGrab(t)
	if g.RemovePending || !strings.Contains(g.Note, "dopo l'attesa dei metadati del torrent nuovo") || !strings.Contains(g.Note, "tolto con i file") {
		t.Errorf("old grab = %+v", g)
	}
	w.round(t)
	if len(w.deletes()) != 1 {
		t.Errorf("deletes = %v after one more round", w.deletes())
	}
}

// The new torrent arrives in the same folder as the old one (the same
// release from another tracker): the old one goes without its files.
func TestReplacementWaitsThenKeepsTheSharedFiles(t *testing.T) {
	t.Parallel()
	w := newWaitEnv(t)
	w.setNewPath(oldPath)
	w.round(t)
	if want := w.old.InfoHash + " false"; !slices.Equal(w.deletes(), []string{want}) {
		t.Errorf("deletes = %v, want [%s]", w.deletes(), want)
	}
	if g := w.oldGrab(t); g.RemovePending || !strings.Contains(g.Note, keptShared) {
		t.Errorf("old grab = %+v, want the files kept because %q", g, keptShared)
	}
}

// The new torrent goes without ever having a path: it wrote nothing, so the
// old one goes as any torrent that goes, its files with it when no other
// torrent has files in the same place (message 105).
func TestReplacementWhoseNewNeverCame(t *testing.T) {
	t.Parallel()
	t.Run("files go", func(t *testing.T) {
		w := newWaitEnv(t)
		w.removeNew()
		w.round(t)
		if want := w.old.InfoHash + " true"; !slices.Equal(w.deletes(), []string{want}) {
			t.Errorf("deletes = %v, want [%s]", w.deletes(), want)
		}
		if g := w.oldGrab(t); g.RemovePending {
			t.Errorf("old grab = %+v, want the mark cleared", g)
		}
	})
	t.Run("another torrent in the same place keeps them", func(t *testing.T) {
		w := newWaitEnv(t)
		w.removeNew()
		w.qbt.Lock()
		w.qbt.Entries = append(w.qbt.Entries, downloadtest.Ours(download.Torrent{Hash: hash('7'), Name: "Altro", State: download.StateActive,
			Progress: 1, SavePath: savePath, ContentPath: oldPath + "/rosa.mkv"}))
		w.qbt.Unlock()
		w.round(t)
		if want := w.old.InfoHash + " false"; !slices.Equal(w.deletes(), []string{want}) {
			t.Errorf("deletes = %v, want [%s]", w.deletes(), want)
		}
		if g := w.oldGrab(t); g.RemovePending || !strings.Contains(g.Note, "li usa anche il torrent «Altro»") {
			t.Errorf("old grab = %+v", g)
		}
	})
}

// The plan says what happens: the old torrent stops and stays until the new
// one has its metadata.
func TestReplacePlanSaysTheOldWaits(t *testing.T) {
	t.Parallel()
	e := newAdoptEnv(t)
	ctx := context.Background()
	old := e.ours(movieName, 0.25)
	if _, err := e.st.AddGrab(ctx, store.Grab{RequestID: e.movie.ID, ReleaseID: old, InfoHash: old, Title: movieName, Method: "torrent"}); err != nil {
		t.Fatal(err)
	}
	e.st.SetItem(ctx, e.movie.ID, 0, 0, store.StateSent, "")
	e.qbt.Entries = append(e.qbt.Entries, downloadtest.Ours(download.Torrent{Hash: hash('9'), Name: movieName, State: download.StateMeta, SavePath: savePath}))
	for name, svc := range map[string]Torrents{"qbittorrent": e.svc.Torrents, "engine": seedingService{e.svc.Torrents}} {
		e.svc.Torrents = svc
		plan, err := e.svc.PlanAdopt(ctx, AdoptRequest{RequestID: e.movie.ID, Hash: hash('9'), Replace: true})
		if err != nil {
			t.Fatal(err)
		}
		if len(plan.Replaces) != 1 || !strings.Contains(plan.Replaces[0].Note, "finché il torrent nuovo riceve i metadati") {
			t.Errorf("%s: replaces = %+v", name, plan.Replaces)
		}
	}
}

// setPath gives the torrent hash its content path, as its metadata does.
func (w *waitEnv) setPath(hash, path string) {
	w.qbt.Lock()
	defer w.qbt.Unlock()
	for i := range w.qbt.Entries {
		if w.qbt.Entries[i].Hash == hash {
			w.qbt.Entries[i].ContentPath, w.qbt.Entries[i].State = path, download.StateActive
		}
	}
}

// A chain A→B→C: A at 25% replaced by B, a magnet that never gets its
// metadata, waits for it; then B is replaced by hand by C, another magnet
// with no metadata. B goes at once, with no files (it has no path: nothing
// to delete); A goes on waiting, now for C, and goes once C has its folder:
// with its files when C's folder is another, without them when it is the
// same as A's.
func TestReplacementChainWaitsForTheLast(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, cPath, aFiles string
	}{
		{"C elsewhere", savePath + "/Altro", "true"},
		{"C in the folder of A", oldPath, "false"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWaitEnv(t) // A waits for B
			bHash, cHash := w.newHash, hash('8')
			w.qbt.Lock()
			w.qbt.Entries = append(w.qbt.Entries, downloadtest.Ours(download.Torrent{Hash: cHash, Name: movieName, State: download.StateMeta, SavePath: savePath}))
			w.qbt.Unlock()
			res := w.mustAdopt(t, AdoptRequest{RequestID: w.movie.ID, Hash: cHash, Replace: true})
			if want := bHash + " false"; !slices.Equal(w.deletes(), []string{want}) {
				t.Fatalf("deletes = %v, want B at once with no files [%s]", w.deletes(), want)
			}
			if res.Waiting != nil || !slices.Equal(res.Removed, []string{bHash}) {
				t.Errorf("waiting = %v, removed = %v, want B removed and nothing waiting", res.Waiting, res.Removed)
			}
			gs, _ := w.st.Grabs(context.Background(), w.movie.ID)
			for _, g := range gs {
				if g.InfoHash == bHash && (g.State != store.GrabReplaced || g.RemovePending) {
					t.Errorf("grab of B = %+v, want replaced and no mark", g)
				}
			}
			if g := w.oldGrab(t); !g.RemovePending {
				t.Errorf("grab of A = %+v, want it still waiting", g)
			}

			w.round(t)
			if len(w.deletes()) != 1 {
				t.Fatalf("deletes = %v while C has no path, want B only", w.deletes())
			}
			w.setPath(cHash, c.cPath)
			w.round(t)
			if want := []string{bHash + " false", w.old.InfoHash + " " + c.aFiles}; !slices.Equal(w.deletes(), want) {
				t.Errorf("deletes = %v, want %v", w.deletes(), want)
			}
			if g := w.oldGrab(t); g.RemovePending {
				t.Errorf("grab of A = %+v, want the mark cleared", g)
			}
		})
	}
}
