package requests

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/download/downloadtest"
	"github.com/manuwazhere/eminenza/internal/store"
)

// refillClient is the fake client with what the engine has besides: a torrent
// with a file missing is in error until its data are asked again.
type refillClient struct {
	*fakeClient
	download.Controller // nil: what is not below is never called
	content             map[string]map[string]string
	again, resumed      []string
	listing             func() // what happens while the torrents are read, once
	refuses             error  // of Redownload
}

func (c *refillClient) ListAll(ctx context.Context) ([]download.Torrent, error) {
	if f := c.listing; f != nil {
		c.listing = nil
		f()
	}
	return c.List(ctx)
}
func (c *refillClient) FilesOf(ctx context.Context, h string) ([]download.File, error) {
	return c.Files(ctx, h)
}
func (c *refillClient) SeedRatios() (float64, float64)       { return 1, 0 }
func (c *refillClient) Retire(context.Context, string) error { return nil }

func (c *refillClient) set(hash string, change func(*download.Torrent)) {
	c.Lock()
	defer c.Unlock()
	for i := range c.Entries {
		if c.Entries[i].Hash == hash {
			change(&c.Entries[i].Torrent)
		}
	}
}

func (c *refillClient) Redownload(_ context.Context, h string) (err error) {
	if c.refuses != nil {
		return c.refuses
	}
	c.again = append(c.again, h)
	c.set(h, func(t *download.Torrent) {
		if t.State != download.StateError {
			err = errors.New("no file is missing")
			return
		}
		t.State, t.Progress, t.Detail = download.StateActive, 0.1, "downloading"
	})
	return err
}

func (c *refillClient) Resume(_ context.Context, h string) error {
	c.resumed = append(c.resumed, h)
	c.set(h, func(t *download.Torrent) { t.State = download.StateActive })
	return nil
}

// refillWorld is a library made of downloads, with the files in both places.
type refillWorld struct {
	*swapEnv
	c *refillClient
}

func newRefillWorld(t *testing.T, series bool) *refillWorld {
	t.Helper()
	w := &refillWorld{swapEnv: newSwapEnv(t, series)}
	if err := w.st.DeleteGrab(ctx, w.monitorEnv.grab.ID); err != nil {
		t.Fatal(err)
	}
	w.c = &refillClient{fakeClient: w.qbt, content: map[string]map[string]string{}}
	w.svc.Torrents, w.svc.SavePath = w.c, w.root+"/downloads"
	for _, d := range []string{"/downloads", "/movies", "/series"} {
		if err := os.MkdirAll(w.root+d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.st.SetItem(ctx, w.req.ID, w.season(), 0, store.StateSent, ""); err != nil {
		t.Fatal(err)
	}
	if series {
		var eps []store.Episode
		for e := 1; e <= 4; e++ {
			eps = append(eps, store.Episode{RequestID: w.req.ID, Season: 1, Episode: e, AirDate: time.Now().AddDate(-1, 0, e)})
		}
		if err := w.st.ReplaceSeason(ctx, w.req.ID, 1, time.Now().AddDate(-1, 0, 0), eps, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	return w
}

func (w *refillWorld) season() int {
	if w.req.Kind == "tv" {
		return 1
	}
	return 0
}

// imported makes a download imported, with these files (by name in the torrent):
// of a show the library names them by their episode.
func (w *refillWorld) imported(t *testing.T, method, title string, files ...string) store.Grab {
	t.Helper()
	g := w.grab(t, w.season(), 0, title, store.GrabImported)
	if err := w.st.SetGrabMethod(ctx, g.ID, method); err != nil {
		t.Fatal(err)
	}
	g.Method = method
	content := map[string]string{}
	for i, f := range files {
		content[title+"/"+f] = strings.Repeat(f+" ", 20+i)
	}
	w.torrent(t, g, content)
	w.c.content[g.InfoHash] = content
	for i, f := range files {
		name := title + "/" + f
		dest, ep := filepath.Join(movieDir(w.swapEnv), f), 0
		if w.season() > 0 {
			ep = i + 1
			dest = filepath.Join(w.root, "series", "Serie Finta", fmt.Sprintf("Serie Finta S01E%02d.mkv", ep))
		}
		source := filepath.Join(w.root, "downloads", name)
		if err := errors.Join(os.MkdirAll(filepath.Dir(dest), 0o755), os.Link(source, dest), w.st.AddImport(ctx, store.Import{RequestID: w.req.ID, GrabID: g.ID,
			Season: w.season(), Episode: ep, Source: source, Dest: dest, Method: "hardlink", Size: int64(len(content[name]))})); err != nil {
			t.Fatal(err)
		}
	}
	return g
}

func (w *refillWorld) rows(t *testing.T) []store.Import {
	t.Helper()
	l, err := w.st.Imports(ctx, w.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// lose removes the files of the episodes (none: all) from the library and from
// the downloads, as said; the client says then that they are missing.
func (w *refillWorld) lose(t *testing.T, fromLibrary, fromDownloads bool, eps ...int) {
	t.Helper()
	for _, im := range w.rows(t) {
		if len(eps) > 0 && !slices.Contains(eps, im.Episode) {
			continue
		}
		if fromLibrary {
			os.Remove(im.Dest)
		}
		if fromDownloads {
			os.Remove(im.Source)
			os.Remove(filepath.Dir(im.Source)) // when it is empty
		}
	}
	for h, files := range w.c.content {
		for name := range files {
			if _, err := os.Stat(filepath.Join(w.root, "downloads", name)); err != nil {
				w.c.set(h, func(t *download.Torrent) { t.State, t.Detail, t.Progress = download.StateError, "missing files", 0.2 })
			}
		}
	}
}

// arrive ends the download of every torrent asked again.
func (w *refillWorld) arrive(t *testing.T) {
	t.Helper()
	for _, h := range w.c.again {
		for name, text := range w.c.content[h] {
			if p := filepath.Join(w.root, "downloads", name); !fileThere(p) {
				write(t, p, text)
			}
		}
		w.c.set(h, func(t *download.Torrent) { t.State, t.Detail, t.Progress = download.StateActive, "uploading", 1 })
	}
}

func fileThere(p string) bool { _, err := os.Stat(p); return err == nil }

func (w *refillWorld) plan(t *testing.T) RefillPlan {
	t.Helper()
	p, err := w.svc.PlanRefill(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// start confirms the plan of now, with the yes to what it asks.
func (w *refillWorld) start(t *testing.T) RefillPlan {
	t.Helper()
	p := w.plan(t)
	if got, err := w.svc.StartRefill(ctx, p.Token, p.Ask != ""); err != nil {
		t.Fatalf("%v: %+v", err, got)
	}
	return p
}

func (w *refillWorld) mark(t *testing.T) refillMark {
	t.Helper()
	m, _, err := readRefill(ctx, w.st)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// whole fails unless every file of the library is there, a hardlink of the one
// among the downloads, and nothing is left to do.
func (w *refillWorld) whole(t *testing.T, n int) {
	t.Helper()
	rows := w.rows(t)
	if len(rows) != n {
		t.Errorf("%d rows, want %d: %+v", len(rows), n, rows)
	}
	for _, im := range rows {
		a, aerr := os.Stat(im.Source)
		b, berr := os.Stat(im.Dest)
		if aerr != nil || berr != nil || !os.SameFile(a, b) {
			t.Errorf("%s: %v, %v", im.Dest, aerr, berr)
		}
	}
	if m := w.mark(t); len(m.Entries) != 0 {
		t.Errorf("still to do: %+v", m)
	}
}

func (w *refillWorld) quiet(t *testing.T) {
	t.Helper()
	if len(w.qbt.added) != 0 || len(w.qbt.deletes) != 0 || len(w.ix.queries) != 0 {
		t.Errorf("added %v, removed %v, searched %v", w.qbt.added, w.qbt.deletes, w.ix.queries)
	}
}

const (
	refillFilm = "Il.nome.della.rosa.1986.1080p.BluRay.x264.ITA-GRP"
	refillPack = "Serie.Finta.S01.1080p.WEB-DL.ITA-GRP"
)

var refillEps = []string{"Serie.Finta.S01E01.mkv", "Serie.Finta.S01E02.mkv", "Serie.Finta.S01E03.mkv", "Serie.Finta.S01E04.mkv"}

// Both kinds of title, each with a download of its own.
func eachRefill(t *testing.T, f func(t *testing.T, w *refillWorld, g store.Grab, files int)) {
	t.Run("film", func(t *testing.T) {
		w := newRefillWorld(t, false)
		f(t, w, w.imported(t, "torrent", refillFilm, "Il nome della rosa (1986).mkv"), 1)
	})
	t.Run("show", func(t *testing.T) {
		w := newRefillWorld(t, true)
		f(t, w, w.imported(t, "torrent", refillPack, refillEps...), 4)
	})
}

// «Scarica di nuovo» alone: the file is among the downloads again and the library
// has nothing, at any round after, since a grab imported is not followed. What is
// missing is found by the plan then, and only linked.
func TestDownloadAgainAloneDoesNotFillTheLibrary(t *testing.T) {
	eachRefill(t, func(t *testing.T, w *refillWorld, g store.Grab, files int) {
		w.lose(t, true, true)
		if err := w.c.Redownload(ctx, g.InfoHash); err != nil {
			t.Fatal(err)
		}
		w.check(t)
		w.arrive(t)
		for range 3 {
			w.check(t)
		}
		for _, im := range w.rows(t) {
			if !fileThere(im.Source) || fileThere(im.Dest) {
				t.Errorf("among the downloads %v, in the library %v", fileThere(im.Source), fileThere(im.Dest))
			}
		}
		if now := w.grabNow(t, g.ID); now.State != store.GrabImported {
			t.Errorf("%+v", now)
		}
		if p := w.plan(t); p.Link != 1 || p.Fetch != 0 || p.Files != files || p.Bytes != 0 {
			t.Errorf("%+v", p)
		}
		w.start(t)
		w.check(t)
		w.whole(t, files)
		w.quiet(t)
	})
}

// The four cases, for a film and for a show.
func TestTheFourCasesOfTheMissingFiles(t *testing.T) {
	t.Run("link", func(t *testing.T) {
		eachRefill(t, func(t *testing.T, w *refillWorld, _ store.Grab, files int) {
			w.lose(t, true, false)
			if p := w.start(t); p.Link != 1 || p.Files != files || p.Fetch+p.Search != 0 || p.Ask == "" {
				t.Errorf("%+v", p)
			}
			w.check(t)
			w.whole(t, files)
			if len(w.c.again) != 0 {
				t.Errorf("downloaded %v", w.c.again)
			}
			w.quiet(t)
		})
	})
	t.Run("fetch", func(t *testing.T) {
		eachRefill(t, func(t *testing.T, w *refillWorld, g store.Grab, files int) {
			want := int64(0)
			for _, text := range w.c.content[g.InfoHash] {
				want += int64(len(text))
			}
			w.lose(t, true, true)
			if p := w.start(t); p.Fetch != 1 || p.Files != files || p.Bytes != want || len(p.Titles) != 1 || p.Titles[0].Bytes != want || p.Link+p.Search != 0 {
				t.Errorf("%+v", p)
			}
			w.check(t)
			w.check(t)
			if now := w.grabNow(t, g.ID); now.State != store.GrabImported || !slices.Equal(w.c.again, []string{g.InfoHash}) {
				t.Errorf("%s, asked %v", now.State, w.c.again)
			}
			if p := w.plan(t); len(p.Going) != 1 || !p.Nothing() {
				t.Errorf("while it comes: %+v", p)
			}
			w.arrive(t)
			w.check(t)
			w.whole(t, files)
			w.quiet(t)
			if p := w.plan(t); !p.Nothing() || len(p.Left)+len(p.Going) != 0 || p.Ask != "" {
				t.Errorf("after: %+v", p)
			}
		})
	})
	t.Run("search", func(t *testing.T) {
		eachRefill(t, func(t *testing.T, w *refillWorld, g store.Grab, files int) {
			w.lose(t, true, true)
			w.qbt.Entries = nil
			if p := w.start(t); p.Search != 1 || p.Choose != 0 || p.Files != files || p.Link+p.Fetch != 0 || p.Bytes != 0 || p.SearchBytes == 0 {
				t.Errorf("%+v", p)
			}
			w.check(t)
			if it := w.item(t, w.season(), 0); it.State != store.StateRequested && it.State != store.StatePartial || len(w.rows(t)) != 0 {
				t.Errorf("%+v, rows %+v", it, w.rows(t))
			}
			if gs, _ := w.st.Grabs(ctx, w.req.ID); len(gs) != 0 || len(w.mark(t).Entries) != 0 {
				t.Errorf("grabs %+v", gs)
			}
			if w.season() > 0 {
				for e := 1; e <= 4; e++ {
					if it := w.item(t, 1, e); it.State != store.StateRequested {
						t.Errorf("%+v", it)
					}
				}
			}
			w.quiet(t) // the search is of the scheduler
		})
	})
	t.Run("only the downloads", func(t *testing.T) {
		eachRefill(t, func(t *testing.T, w *refillWorld, _ store.Grab, _ int) {
			w.lose(t, false, true)
			p := w.plan(t)
			if !p.Nothing() || p.OnlyDownloads != 1 || p.Ask != "" || p.Blocked != "" {
				t.Errorf("%+v", p)
			}
			if _, err := w.svc.StartRefill(ctx, p.Token, true); !errors.Is(err, ErrRefillNothing) {
				t.Errorf("%v", err)
			}
		})
	})
}

func (w *refillWorld) item(t *testing.T, season, episode int) store.Item {
	t.Helper()
	items, err := w.st.Items(ctx, w.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		if it.Season == season && it.Episode == episode {
			return it
		}
	}
	return store.Item{}
}

// A pack with two episodes lost: the torrent once, the other files of the library
// not touched. With the torrent gone, those two alone are searched.
func TestAPackWithHalfOfItsEpisodesLost(t *testing.T) {
	for _, torrent := range []bool{true, false} {
		t.Run(fmt.Sprintf("torrent %v", torrent), func(t *testing.T) {
			w := newRefillWorld(t, true)
			g := w.imported(t, "torrent", refillPack, refillEps...)
			before := map[string]os.FileInfo{}
			for _, im := range w.rows(t)[:2] {
				before[im.Dest], _ = os.Stat(im.Dest)
			}
			w.lose(t, true, true, 3, 4)
			if !torrent {
				w.qbt.Entries = nil
			}
			p := w.start(t)
			if p.Ask != "" || p.Files != 2 || !strings.HasSuffix(p.Titles[0].Title, ", stagione 1: le puntate 3-4") {
				t.Errorf("%+v", p)
			}
			w.check(t)
			if torrent {
				w.arrive(t)
				w.check(t)
				w.whole(t, 4)
				if len(w.c.again) != 1 {
					t.Errorf("asked %v", w.c.again)
				}
			} else {
				if now := w.grabNow(t, g.ID); now.State != store.GrabPartial || len(w.rows(t)) != 2 {
					t.Errorf("%+v", now)
				}
				for e, want := range map[int]store.State{0: store.StatePartial, 1: store.StateSent, 2: store.StateSent, 3: store.StateRequested, 4: store.StateRequested} {
					if it := w.item(t, 1, e); it.State != want {
						t.Errorf("episode %d: %+v", e, it)
					}
				}
			}
			for dest, was := range before {
				if now, err := os.Stat(dest); err != nil || !os.SameFile(was, now) {
					t.Errorf("%s touched: %v", dest, err)
				}
			}
			w.quiet(t)
		})
	}
}

// A disk that is not there: without its folder nothing begins; with an empty one
// the plan names it and wants a yes more. Taken away after the yes, nothing goes on.
func TestADiskThatIsNotThere(t *testing.T) {
	for _, dir := range []string{"downloads", "movies"} {
		t.Run(dir+" not there", func(t *testing.T) {
			w := newRefillWorld(t, false)
			w.imported(t, "torrent", refillFilm, "Il nome della rosa (1986).mkv")
			w.lose(t, true, true)
			if err := os.RemoveAll(filepath.Join(w.root, dir)); err != nil {
				t.Fatal(err)
			}
			p := w.plan(t)
			if !strings.Contains(p.Blocked, filepath.Join(w.root, dir)) {
				t.Errorf("%q", p.Blocked)
			}
			if _, err := w.svc.StartRefill(ctx, p.Token, true); !errors.Is(err, ErrRefillBlocked) || len(w.mark(t).Entries) != 0 {
				t.Errorf("%v", err)
			}
		})
	}
	t.Run("empty", func(t *testing.T) {
		w := newRefillWorld(t, false)
		w.imported(t, "torrent", refillFilm, "Il nome della rosa (1986).mkv")
		w.lose(t, true, true)
		p := w.plan(t)
		if !strings.Contains(p.Ask, w.root+"/movies") || !strings.Contains(p.Ask, w.root+"/downloads") || strings.Contains(p.Ask, w.root+"/series") {
			t.Errorf("%q", p.Ask)
		}
		if _, err := w.svc.StartRefill(ctx, p.Token, false); !errors.Is(err, ErrRefillSure) || len(w.mark(t).Entries) != 0 {
			t.Errorf("%v", err)
		}
		w.check(t)
		if len(w.c.again) != 0 {
			t.Error("downloaded without the yes")
		}
	})
	t.Run("after the yes", func(t *testing.T) {
		w := newRefillWorld(t, true)
		w.imported(t, "torrent", refillPack, refillEps...)
		w.lose(t, true, true, 4)
		if p := w.start(t); p.Ask != "" {
			t.Fatalf("%q", p.Ask)
		}
		away := w.root + "/away"
		if err := errors.Join(os.Rename(w.root+"/series", away), os.Mkdir(w.root+"/series", 0o755)); err != nil {
			t.Fatal(err)
		}
		w.check(t)
		if m := w.mark(t); len(w.c.again) != 0 || len(m.Entries) != 1 || !strings.Contains(m.Entries[0].Note, "delle serie si è svuotata") {
			t.Errorf("asked %v, %+v", w.c.again, m)
		}
		if err := errors.Join(os.Remove(w.root+"/series"), os.Rename(away, w.root+"/series")); err != nil {
			t.Fatal(err)
		}
		w.check(t)
		w.arrive(t)
		w.check(t)
		w.whole(t, 4)
	})
}

func TestNoRoomForTheMissingFiles(t *testing.T) {
	w := newRefillWorld(t, false)
	w.imported(t, "torrent", refillFilm, "Il nome della rosa (1986).mkv")
	w.lose(t, true, true)
	w.svc.FreeSpace = func(string) (int64, error) { return 5, nil }
	p := w.plan(t)
	if !strings.HasPrefix(p.Blocked, "Non c'è abbastanza spazio") || p.Free != 5 {
		t.Errorf("%+v", p)
	}
	if _, err := w.svc.StartRefill(ctx, p.Token, true); !errors.Is(err, ErrRefillBlocked) || len(w.mark(t).Entries) != 0 {
		t.Errorf("%v", err)
	}
}

// What is on its way already needs its room too.
func TestTheRoomForTheMissingFilesAndThoseOnTheirWay(t *testing.T) {
	w := newRefillWorld(t, false)
	w.svc.FreeSpace = func(string) (int64, error) { return 10, nil }
	for going, blocked := range map[int64]bool{5: false, 6: true} {
		p := RefillPlan{Titles: []RefillTitle{{Kind: RefillFetch}}, Fetch: 1, Bytes: 5, going: going}
		if w.svc.judgeRefill(&p); (p.Blocked != "") != blocked {
			t.Errorf("%d on their way: %q", going, p.Blocked)
		}
	}
}

// A file that comes back by itself, before anything is asked or while it is
// downloaded: the same stays, and another is neither written over nor removed.
func TestAFileThatComesBackMeanwhile(t *testing.T) {
	const name = "Il nome della rosa (1986).mkv"
	for _, when := range []string{"before the plan is confirmed", "before the download", "during the download"} {
		for _, same := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, the same %v", when, same), func(t *testing.T) {
				w := newRefillWorld(t, false)
				g := w.imported(t, "torrent", refillFilm, name)
				w.lose(t, true, true)
				text := w.c.content[g.InfoHash][refillFilm+"/"+name]
				if !same {
					text = strings.ToUpper(text) // the weight is the same
				}
				dest := w.rows(t)[0].Dest
				shown := w.plan(t)
				if when == "before the plan is confirmed" {
					write(t, dest, text)
					if p, err := w.svc.StartRefill(ctx, shown.Token, true); !errors.Is(err, ErrRefillChanged) || !p.Nothing() || len(w.mark(t).Entries) != 0 {
						t.Errorf("%v: %+v", err, p)
					}
					return
				}
				w.start(t)
				if when == "before the download" {
					write(t, dest, text)
				}
				w.check(t)
				if when == "during the download" {
					write(t, dest, text)
					w.arrive(t)
					w.check(t)
				} else if len(w.c.again) != 0 {
					t.Error("downloaded all the same")
				}
				if got, _ := readFile(dest); got != text {
					t.Errorf("in the library %q", got)
				}
				if len(w.mark(t).Entries) != 0 {
					t.Errorf("%+v", w.mark(t))
				}
				evs, _ := w.st.Events(ctx, w.req.ID)
				said := slices.ContainsFunc(evs, func(e store.Event) bool { return strings.Contains(e.Message, "file diverso") })
				if when == "during the download" && said == same {
					t.Errorf("%+v", evs)
				}
				w.quiet(t)
			})
		}
	}
}

// A file with another weight is not missing: it is said, and it stays.
func TestAFileOfAnotherWeightIsNotMissing(t *testing.T) {
	w := newRefillWorld(t, false)
	w.imported(t, "torrent", refillFilm, "Il nome della rosa (1986).mkv")
	dest := w.rows(t)[0].Dest
	os.Remove(dest)
	write(t, dest, "un altro")
	p := w.plan(t)
	if !p.Nothing() || len(p.Left) != 1 || p.Left[0].Why != refillOther {
		t.Errorf("%+v", p)
	}
}

// The service falls at every step, one after the other, and another one goes on:
// the end is the same.
// A file changed in the library is the same file of the downloads: the torrent,
// downloaded again for another episode, would write it as it was (message 692).
func TestAFileChangedInTheLibraryIsNotWrittenAgain(t *testing.T) {
	change := func(t *testing.T, w *refillWorld) string {
		t.Helper()
		dest := w.rows(t)[0].Dest
		f, err := os.OpenFile(dest, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err := f.WriteString("edited"); err != nil {
			t.Fatal(err)
		}
		return dest
	}
	for name, after := range map[string]bool{"before the plan": false, "after the confirmation": true} {
		t.Run(name, func(t *testing.T) {
			w := newRefillWorld(t, true)
			w.imported(t, "torrent", refillPack, refillEps...)
			w.lose(t, true, true, 3)
			if after {
				w.start(t)
				change(t, w)
				w.check(t)
			} else {
				change(t, w)
				p := w.plan(t)
				if p.Fetch != 0 || len(p.Titles) != 0 || !slices.ContainsFunc(p.Left, func(l RefillLeft) bool { return l.Why == refillEdited }) {
					t.Errorf("plan = titles %+v, left %+v", p.Titles, p.Left)
				}
			}
			if len(w.c.again) != 0 {
				t.Errorf("downloaded again: %v", w.c.again)
			}
			if m := w.mark(t); len(m.Entries) != 0 {
				t.Errorf("still to do: %+v", m.Entries)
			}
			if n := len(w.rows(t)); n != len(refillEps) {
				t.Errorf("%d rows of the files, want %d", n, len(refillEps))
			}
		})
	}
}

func TestTheMissingFilesCutAtEveryStep(t *testing.T) {
	kinds := map[string]func(t *testing.T, w *refillWorld){
		"link":  func(t *testing.T, w *refillWorld) { w.lose(t, true, false) },
		"fetch": func(t *testing.T, w *refillWorld) { w.lose(t, true, true) },
		"search": func(t *testing.T, w *refillWorld) {
			w.lose(t, true, true)
			w.qbt.Entries = nil
		},
	}
	for name, lose := range kinds {
		for cut := 0; ; cut++ {
			w := newRefillWorld(t, true)
			g := w.imported(t, "torrent", refillPack, refillEps...)
			lose(t, w)
			w.start(t)
			n, did := 0, false
			for range 12 {
				w.svc = w.fresh() // a restart at each round, and one in the middle
				w.svc.refillStep = func(string) error {
					if n++; n == cut+1 {
						did = true
						return errors.New("cut")
					}
					return nil
				}
				if _, err := w.svc.Check(ctx, false); err != nil && !errors.Is(err, errRefillStop) {
					t.Fatal(err)
				}
				if len(w.c.again) > 0 {
					w.arrive(t)
				}
			}
			if name == "search" {
				if len(w.rows(t)) != 0 || w.item(t, 1, 2).State != store.StateRequested || len(w.mark(t).Entries) != 0 {
					t.Errorf("%s cut at %d: %+v", name, cut, w.mark(t))
				}
			} else {
				w.whole(t, 4)
				if st := w.grabNow(t, g.ID).State; st != store.GrabImported {
					t.Errorf("%s cut at %d: %s", name, cut, st)
				}
			}
			w.quiet(t)
			if !did {
				if cut == 0 {
					t.Errorf("%s: no step", name)
				}
				break
			}
		}
	}
}

// Two presses together have one effect.
func TestTheMissingFilesAskedTwice(t *testing.T) {
	w := newRefillWorld(t, false)
	w.imported(t, "torrent", refillFilm, "Il nome della rosa (1986).mkv")
	w.lose(t, true, true)
	p := w.plan(t)
	var wg sync.WaitGroup
	errs := make([]error, 8)
	for i := range errs {
		wg.Go(func() { _, errs[i] = w.svc.StartRefill(ctx, p.Token, true) })
	}
	wg.Wait()
	done := 0
	for _, err := range errs {
		if err == nil {
			done++
		} else if !errors.Is(err, ErrRefillChanged) {
			t.Error(err)
		}
	}
	if done != 1 || len(w.mark(t).Entries) != 1 {
		t.Errorf("%d done, %+v", done, w.mark(t))
	}
	w.check(t)
	if len(w.c.again) != 1 {
		t.Errorf("asked %v", w.c.again)
	}
}

// A title whose releases the person chooses: nothing is sent, and there is a
// release to choose, the lost one too.
func TestAMissingFilmOfATitleByHand(t *testing.T) {
	w := newRefillWorld(t, false)
	if err := w.st.SetByHand(ctx, w.req.ID, true); err != nil {
		t.Fatal(err)
	}
	g := w.imported(t, MethodManual, blockedName, "Il nome della rosa (1986).mkv")
	w.lose(t, true, true)
	w.qbt.Entries = nil
	if p := w.start(t); p.Search != 1 || p.Choose != 1 || !p.Titles[0].Choose {
		t.Errorf("%+v", p)
	}
	w.check(t)
	w.check(t)
	req, _ := w.st.Request(ctx, w.req.ID)
	c, err := w.svc.ToChoose(ctx, req)
	if err != nil || c[ItemKey{}].Fit != 1 {
		t.Errorf("%+v, %v; was %s", c, err, g.Title)
	}
	w.quiet(t)
}

// Nobody has the old torrent any more, and there is another release to take: for
// one of the program it is taken, by the monitor as for any blocked download; one
// that the person chose stays, says it, and comes back with its first source.
func TestAnOldTorrentWithoutSources(t *testing.T) {
	for name, c := range map[string]struct {
		method string
		byHand bool
		stays  bool
	}{
		"of the program":     {"torrent", false, false},
		"of a replacement":   {MethodUpgrade, false, false},
		"chosen":             {MethodManual, false, true},
		"linked":             {MethodAdopted, false, true},
		"of a title by hand": {"torrent", true, true},
	} {
		t.Run(name, func(t *testing.T) {
			w := newRefillWorld(t, false)
			other := rel(alt720, 4*gib, 10)
			if err := errors.Join(w.st.SetByHand(ctx, w.req.ID, c.byHand), w.st.ReplaceFound(ctx, w.req.ID, 0, 0, []store.FoundRelease{{ReleaseID: other.ID(), Status: store.FoundAccepted,
				Title: alt720, Indexer: other.Indexer, GUID: other.GUID, InfoHash: other.InfoHash, DownloadURL: other.DownloadURL, Size: other.Size, Score: 100, Quality: "Bluray-720p"}})); err != nil {
				t.Fatal(err)
			}
			g := w.imported(t, c.method, refillFilm, "Il nome della rosa (1986).mkv")
			w.lose(t, true, true)
			w.start(t)
			w.check(t)
			w.c.set(g.InfoHash, func(t *download.Torrent) { t.State, t.Availability = download.StateStalled, 0.1 })
			w.check(t)
			w.now = w.now.Add(5 * time.Hour)
			w.check(t)
			if m := w.mark(t); len(m.Entries) != 1 || m.Entries[0].Note != "" {
				t.Errorf("too soon: %+v", m)
			}
			w.quiet(t)
			w.now = w.now.Add(2 * time.Hour)
			w.check(t)
			w.check(t)
			now, m := w.grabNow(t, g.ID), w.mark(t)
			if !c.stays {
				if now.State != store.GrabReplaced || len(m.Entries) != 0 || len(w.rows(t)) != 0 || len(w.qbt.added) != 1 {
					t.Errorf("%+v, %+v, added %v", now, m, w.qbt.added)
				}
				return
			}
			if now.State != store.GrabImported || len(m.Entries) != 1 || m.Entries[0].Note != refillMine || len(w.rows(t)) != 1 {
				t.Errorf("%+v, %+v", now, m)
			}
			w.quiet(t)
			w.arrive(t)
			w.check(t)
			w.whole(t, 1)
			w.quiet(t)
		})
	}
}

// While the data of a copy wait nothing moves. After it the titles of the copy
// that the person confirmed come back, and no automatic replacement begins
// meanwhile.
func TestTheMissingFilesOfACopy(t *testing.T) {
	w := newRefillWorld(t, false)
	g := w.imported(t, "torrent", refillFilm, "Il nome della rosa (1986).mkv")
	fromCopy(t, w.st, time.Now().Add(time.Hour))
	if err := w.st.SetSetting(ctx, config.RestoredMark, "x"); err != nil {
		t.Fatal(err)
	}
	w.lose(t, true, true)
	w.start(t)
	w.check(t)
	if len(w.c.again) != 0 || len(w.mark(t).Entries) != 1 {
		t.Errorf("asked %v, %+v", w.c.again, w.mark(t))
	}
	if err := w.st.UnsetSetting(ctx, config.RestoredMark); err != nil {
		t.Fatal(err)
	}
	w.check(t)
	if going, err := w.svc.refilling(ctx, g.ID); err != nil || !going {
		t.Errorf("%v, %v", going, err)
	}
	w.arrive(t)
	w.check(t)
	w.whole(t, 1)
	if gone, err := w.svc.goneSinceCopy(ctx, g); err != nil || gone {
		t.Errorf("still gone: %v, %v", gone, err)
	}
}

// The automatic replacement of a file that is coming back waits.
func TestNoReplacementOfAMissingFile(t *testing.T) {
	uw := newUpgradeWorld(t)
	uw.offer(rel(upNew1080, 4*gib, 10))
	grabs := uw.grabsOf(t)
	err := uw.st.Tx(ctx, func(tx *store.Store) error {
		return changeRefill(ctx, tx, func(m *refillMark) { m.Entries = []refillEntry{{Grab: grabs[0].ID, Kind: RefillFetch}} })
	})
	if err != nil {
		t.Fatal(err)
	}
	if res := uw.upgrade(t); res.Status != UpgradeWaits || res.Note != upgradeRefilling || uw.searches() != 0 {
		t.Errorf("%+v", res)
	}
}

// With qBittorrent the same torrent cannot be downloaded again from here: the plan
// says it. The rest is the same.
func TestTheMissingFilesWithQBittorrent(t *testing.T) {
	w := newRefillWorld(t, false)
	w.imported(t, "torrent", refillFilm, "Il nome della rosa (1986).mkv")
	w.svc.Torrents = w.qbt
	w.lose(t, true, true)
	if p := w.plan(t); !p.Nothing() || len(p.Left) != 1 || p.Left[0].Why != refillQBT {
		t.Errorf("%+v", p)
	}
	w.c.again = []string{w.qbt.Entries[0].Hash}
	w.arrive(t)
	if p := w.start(t); p.Link != 1 {
		t.Errorf("%+v", p)
	}
	w.check(t)
	w.whole(t, 1)
}

// A file left among the downloads by a torrent that went: linked when it has the
// weight of the one imported, never while another torrent writes there.
func TestAFileLeftByATorrentThatWent(t *testing.T) {
	w := newRefillWorld(t, false)
	w.imported(t, "torrent", refillFilm, "Il nome della rosa (1986).mkv")
	w.lose(t, true, false)
	w.c.set(w.qbt.Entries[0].Hash, func(t *download.Torrent) { t.Hash, t.Progress = strings.Repeat("a", 40), 0.5 })
	if p := w.plan(t); p.Link != 0 || p.Search != 1 {
		t.Errorf("under another torrent: %+v", p)
	}
	w.qbt.Entries = nil
	if p := w.start(t); p.Link != 1 || p.Search != 0 {
		t.Errorf("%+v", p)
	}
	w.check(t)
	w.whole(t, 1)
}

// The torrent of two seasons is asked once, and both come back. Paused when its
// files were lost it goes again; a pause that comes later is of the person.
func TestAPackOfTwoSeasonsPaused(t *testing.T) {
	w := newRefillWorld(t, true)
	if err := w.st.SetItem(ctx, w.req.ID, 2, 0, store.StateSent, ""); err != nil {
		t.Fatal(err)
	}
	g := w.imported(t, "torrent", refillPack, refillEps...)
	rows := w.rows(t)
	two, err := w.st.AddGrab(ctx, store.Grab{RequestID: w.req.ID, Season: 2, ReleaseID: refillPack, InfoHash: g.InfoHash, Title: refillPack, Method: "torrent", State: store.GrabImported})
	if err != nil {
		t.Fatal(err)
	}
	// The third and the fourth file are of the second season.
	for i, im := range rows[2:] {
		dest := filepath.Join(w.root, "series", "Serie Finta", fmt.Sprintf("Serie Finta S02E%02d.mkv", i+1))
		if err := errors.Join(w.st.ForgetImport(ctx, im.ID), os.Rename(im.Dest, dest), w.st.AddImport(ctx, store.Import{RequestID: w.req.ID, GrabID: two.ID, Season: 2, Episode: i + 1,
			Source: im.Source, Dest: dest, Method: "hardlink", Size: im.Size})); err != nil {
			t.Fatal(err)
		}
	}
	w.lose(t, true, true)
	if p := w.start(t); len(p.Titles) != 2 || p.Fetch != 1 || p.Titles[0].Bytes == 0 || p.Titles[1].Bytes != 0 {
		t.Errorf("%+v", p)
	}
	w.check(t)
	pause := func() {
		w.c.set(g.InfoHash, func(t *download.Torrent) { t.State, t.Detail = download.StatePaused, "paused" })
	}
	pause()
	w.check(t)
	pause()
	w.check(t)
	if len(w.c.again) != 1 || len(w.c.resumed) != 1 {
		t.Errorf("asked %v, resumed %v", w.c.again, w.c.resumed)
	}
	w.arrive(t)
	w.check(t)
	w.whole(t, 4)
	w.quiet(t)
}

// An episode with a download of its own, its torrent gone: it alone is searched,
// and a show that was completed is open again.
func TestASingleEpisodeLost(t *testing.T) {
	w := newRefillWorld(t, true)
	for e := 1; e <= 4; e++ {
		title := fmt.Sprintf("Serie.Finta.S01E%02d.1080p.WEB-DL.ITA-GRP", e)
		g := w.grab(t, 1, e, title, store.GrabImported)
		dest := filepath.Join(w.root, "series", "Serie Finta", fmt.Sprintf("Serie Finta S01E%02d.mkv", e))
		write(t, dest, title)
		if err := w.st.AddImport(ctx, store.Import{RequestID: w.req.ID, GrabID: g.ID, Season: 1, Episode: e, Source: w.root + "/downloads/" + title, Dest: dest, Method: "hardlink", Size: int64(len(title))}); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.st.SetCompleted(ctx, w.req.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	w.lose(t, true, false, 3)
	if p := w.start(t); p.Search != 1 || p.Files != 1 || p.Titles[0].ByHand {
		t.Errorf("%+v", p)
	}
	w.check(t)
	for e, want := range map[int]store.State{0: store.StatePartial, 1: store.StateSent, 2: store.StateSent, 3: store.StateRequested, 4: store.StateSent} {
		if it := w.item(t, 1, e); it.State != want {
			t.Errorf("episode %d: %+v", e, it)
		}
	}
	if req, _ := w.st.Request(ctx, w.req.ID); !req.CompletedAt.IsZero() {
		t.Error("completed still: the scheduler does not look at it")
	}
	if gs, _ := w.st.Grabs(ctx, w.req.ID); len(gs) != 3 {
		t.Errorf("%+v", gs)
	}
	w.quiet(t)
}

// A file may have its whole length before its data: nothing is linked until the
// client has the torrent whole.
func TestAMissingFileIsLinkedOnlyWhole(t *testing.T) {
	w := newRefillWorld(t, false)
	g := w.imported(t, "torrent", refillFilm, "Il nome della rosa (1986).mkv")
	w.lose(t, true, true)
	w.start(t)
	w.check(t)
	im := w.rows(t)[0]
	write(t, im.Source, strings.Repeat("\x00", int(im.Size)))
	for _, half := range []func(*download.Torrent){
		func(t *download.Torrent) { t.Progress = 0.9 },
		func(t *download.Torrent) { t.Progress, t.Checking = 1, true },
		func(t *download.Torrent) { t.Checking, t.State = false, download.StateSettling },
	} {
		w.c.set(g.InfoHash, half)
		w.check(t)
		if fileThere(im.Dest) || len(w.mark(t).Entries) != 1 {
			t.Errorf("linked before it was whole: %+v", w.qbt.Entries[0].Torrent)
		}
	}
	w.arrive(t)
	w.check(t)
	w.whole(t, 1)
}

// A title with another download on its way is left to it, and so is a folder
// that goes after the yes to its being empty.
func TestTheMissingFilesLeftToOthers(t *testing.T) {
	t.Run("a replacement on its way", func(t *testing.T) {
		w := newRefillWorld(t, false)
		g := w.imported(t, "torrent", refillFilm, "Il nome della rosa (1986).mkv")
		w.lose(t, true, false)
		shown := w.start(t)
		w.replaced(t, g)
		n := w.grab(t, 0, 0, upNew1080, store.GrabDownloading)
		w.qbt.Entries = append(w.qbt.Entries, downloadtest.Ours(download.Torrent{Hash: n.InfoHash, Name: n.Title, State: download.StateActive, Progress: 0.5, SavePath: w.root + "/downloads"}))
		w.check(t)
		if fileThere(w.rows(t)[0].Dest) || len(w.mark(t).Entries) != 0 {
			t.Errorf("%+v", w.mark(t))
		}
		if p := w.plan(t); !p.Nothing() || len(p.Left) != 1 || p.Left[0].Why != refillComingNote || p.Token == shown.Token {
			t.Errorf("%+v", p)
		}
	})
	t.Run("the folder goes", func(t *testing.T) {
		w := newRefillWorld(t, false)
		w.imported(t, "torrent", refillFilm, "Il nome della rosa (1986).mkv")
		w.lose(t, true, true)
		w.start(t)
		if err := os.RemoveAll(w.root + "/movies"); err != nil {
			t.Fatal(err)
		}
		w.check(t)
		if m := w.mark(t); len(w.c.again) != 0 || len(m.Entries) != 1 || !strings.Contains(m.Entries[0].Note, "dei film non c'è") {
			t.Errorf("asked %v, %+v", w.c.again, m)
		}
	})
}

// After a start the client checks what it has: a file to link waits for the end of
// it.
func TestAMissingFileWaitsForTheCheck(t *testing.T) {
	w := newRefillWorld(t, false)
	g := w.imported(t, "torrent", refillFilm, "Il nome della rosa (1986).mkv")
	w.lose(t, true, false)
	w.start(t)
	w.c.set(g.InfoHash, func(t *download.Torrent) { t.Checking, t.Progress = true, 0.3 })
	w.check(t)
	if fileThere(w.rows(t)[0].Dest) || len(w.mark(t).Entries) != 1 {
		t.Errorf("%+v", w.mark(t))
	}
	w.c.set(g.InfoHash, func(t *download.Torrent) { t.Checking, t.Progress = false, 1 })
	w.check(t)
	w.whole(t, 1)
}

// subtitle gives a video of the library its subtitle, in both places.
func (w *refillWorld) subtitle(t *testing.T, video store.Import) store.Import {
	t.Helper()
	im := video
	im.Source, im.Dest, im.Size = strings.TrimSuffix(video.Source, ".mkv")+".it.srt", strings.TrimSuffix(video.Dest, ".mkv")+".it.srt", 7
	write(t, im.Source, "sub old")
	if err := errors.Join(os.Link(im.Source, im.Dest), w.st.AddImport(ctx, im)); err != nil {
		t.Fatal(err)
	}
	return im
}

// A video that is nowhere, its torrent gone, with its subtitle still there: the
// subtitle would hold the episode, or the place of the one of a new film. It is
// said, not searched; the other episodes of the pack are. Without the subtitle
// it is searched as any.
func TestAMissingVideoWithItsSubtitleLeft(t *testing.T) {
	for _, in := range []string{"library", "downloads"} {
		t.Run("film, in the "+in, func(t *testing.T) {
			w := newRefillWorld(t, false)
			w.imported(t, "torrent", refillFilm, "Il nome della rosa (1986).mkv")
			sub := w.subtitle(t, w.rows(t)[0])
			w.lose(t, true, true)
			write(t, map[string]string{"library": sub.Dest, "downloads": sub.Source}[in], "sub old")
			w.qbt.Entries = nil
			if p := w.plan(t); !p.Nothing() || len(p.Left) != 1 || p.Left[0].Why != refillSubLeft {
				t.Errorf("%+v", p)
			}
			os.Remove(sub.Dest)
			os.Remove(sub.Source)
			if p := w.start(t); p.Search != 1 || len(p.Left) != 0 {
				t.Errorf("%+v", p)
			}
			w.check(t)
			if it := w.item(t, 0, 0); it.State != store.StateRequested || len(w.rows(t)) != 0 {
				t.Errorf("%+v, %+v", it, w.rows(t))
			}
		})
	}
	t.Run("pack", func(t *testing.T) {
		w := newRefillWorld(t, true)
		w.imported(t, "torrent", refillPack, refillEps...)
		sub := w.subtitle(t, w.rows(t)[2])
		w.lose(t, true, true, 3, 4)
		write(t, sub.Dest, "sub old")
		w.qbt.Entries = nil
		p := w.start(t)
		if p.Search != 1 || p.Files != 1 || !strings.HasSuffix(p.Titles[0].Title, ": la puntata 4") || len(p.Left) != 1 || p.Left[0].Why != refillSubLeft || !strings.HasSuffix(p.Left[0].Title, ": la puntata 3") {
			t.Errorf("%+v", p)
		}
		w.check(t)
		if it := w.item(t, 1, 4); it.State != store.StateRequested {
			t.Errorf("%+v", it)
		}
		if p := w.plan(t); !p.Nothing() || len(p.Left) != 1 || len(w.rows(t)) != 4 {
			t.Errorf("after: %+v, %+v", p, w.rows(t))
		}
	})
	t.Run("back after the yes", func(t *testing.T) {
		w := newRefillWorld(t, true)
		w.imported(t, "torrent", refillPack, refillEps...)
		sub := w.subtitle(t, w.rows(t)[2])
		w.lose(t, true, true, 3)
		w.qbt.Entries = nil
		if p := w.start(t); p.Search != 1 {
			t.Errorf("%+v", p)
		}
		write(t, sub.Dest, "sub old")
		w.check(t)
		if len(w.rows(t)) != 5 || len(w.mark(t).Entries) != 0 {
			t.Errorf("%+v, %+v", w.rows(t), w.mark(t))
		}
		if evs, _ := w.st.Events(ctx, w.req.ID); !slices.ContainsFunc(evs, func(e store.Event) bool { return strings.Contains(e.Message, refillSubLeft) }) {
			t.Errorf("not said: %+v", evs)
		}
	})
}

// The disk of the downloads away with no torrent left in the client: the files
// that what is to come back was made from tell it. A title whole in the library
// whose torrent went long ago does not.
func TestTheDiskOfTheDownloadsAwayWithoutTorrents(t *testing.T) {
	w := newRefillWorld(t, true)
	w.imported(t, "torrent", refillPack, refillEps...)
	w.lose(t, true, false, 3)
	w.qbt.Entries = nil
	if p := w.start(t); p.Link != 1 || p.Ask != "" {
		t.Errorf("%+v", p)
	}
	away := w.root + "/away"
	if err := errors.Join(os.Rename(w.root+"/downloads", away), os.Mkdir(w.root+"/downloads", 0o755)); err != nil {
		t.Fatal(err)
	}
	w.check(t)
	if m := w.mark(t); len(m.Entries) != 1 || !strings.Contains(m.Entries[0].Note, "dei download si è svuotata") || len(w.rows(t)) != 4 {
		t.Errorf("%+v", m)
	}
	if p := w.plan(t); p.Search != 1 || !strings.Contains(p.Ask, w.root+"/downloads") || strings.Contains(p.Ask, w.root+"/series") {
		t.Errorf("%+v", p)
	}
	if err := errors.Join(os.Remove(w.root+"/downloads"), os.Rename(away, w.root+"/downloads")); err != nil {
		t.Fatal(err)
	}
	w.check(t)
	w.whole(t, 4)

	// A film lost, whose torrent is there, beside one whose torrent went with
	// its files: that one is not of the plan, and is not counted.
	w = newRefillWorld(t, false)
	w.imported(t, "torrent", refillFilm, "Il nome della rosa (1986).mkv")
	w.lose(t, false, true)
	w.qbt.Entries = nil
	folders, err := w.svc.refillFolders(ctx, nil, nil)
	if err != nil || folders[0].Files != 0 || folders[0].Empty() {
		t.Errorf("%+v, %v", folders, err)
	}
}

// An episode lost in the library alone and another among the downloads alone: the
// first is linked, though its torrent is not whole, and nothing is downloaded.
func TestAnEpisodeOfATorrentWithAnotherOneMissing(t *testing.T) {
	w := newRefillWorld(t, true)
	g := w.imported(t, "torrent", refillPack, refillEps...)
	w.lose(t, true, false, 3)
	w.lose(t, false, true, 4)
	if p := w.start(t); p.Link != 1 || p.Fetch != 0 || p.Bytes != 0 || p.Files != 1 {
		t.Errorf("%+v", p)
	}
	w.check(t)
	if im := w.rows(t)[2]; !fileThere(im.Dest) || len(w.c.again) != 0 || len(w.mark(t).Entries) != 0 {
		t.Errorf("back %v, asked %v, %+v", fileThere(im.Dest), w.c.again, w.mark(t))
	}
	// Of the right weight and without all of its pieces, it is downloaded.
	os.Remove(w.rows(t)[2].Dest)
	for i := range w.qbt.files[g.InfoHash] {
		w.qbt.files[g.InfoHash][i].Progress = 0.9
	}
	if p := w.plan(t); p.Link != 0 || p.Fetch != 1 {
		t.Errorf("%+v", p)
	}
}

// A torrent that the person paused says so, and neither it nor one that waits in
// the queue keeps the rounds close; one that goes, or is checked, does.
func TestTheMissingFilesPausedOrQueued(t *testing.T) {
	w := newRefillWorld(t, false)
	g := w.imported(t, "torrent", refillFilm, "Il nome della rosa (1986).mkv")
	w.lose(t, true, true)
	w.start(t)
	w.check(t)
	w.check(t)
	for _, c := range []struct {
		state    download.State
		checking bool
		note     string
		active   bool
	}{
		{download.StatePaused, false, refillPaused, false},
		{download.StatePaused, true, "", true},
		{download.StateQueued, false, "", false},
		{download.StateActive, false, "", true},
	} {
		w.c.set(g.InfoHash, func(t *download.Torrent) { t.State, t.Checking = c.state, c.checking })
		rep := w.check(t)
		if m := w.mark(t); Active(rep) != c.active || len(m.Entries) != 1 || m.Entries[0].Note != c.note {
			t.Errorf("%s, checking %v: active %v, %+v", c.state, c.checking, Active(rep), m)
		}
	}
	if len(w.c.resumed) != 0 {
		t.Errorf("resumed %v", w.c.resumed)
	}
}

// What the page shows is in Italian, without the words of the client or of an
// error.
func TestTheMissingFilesSayWhyInItalian(t *testing.T) {
	w := newRefillWorld(t, false)
	g := w.imported(t, "torrent", refillFilm, "Il nome della rosa (1986).mkv")
	w.lose(t, true, true)
	w.start(t)
	w.c.refuses = errors.New("dial tcp: refused")
	w.check(t)
	if note := w.mark(t).Entries[0].Note; !strings.HasPrefix(note, "non riuscito, riprovo") || strings.Contains(note, "refused") {
		t.Errorf("%q", note)
	}
	w.c.refuses = nil
	w.check(t)
	for _, detail := range []string{"missing files", "write failed", "check failed", "disk missing", "something new"} {
		w.c.set(g.InfoHash, func(t *download.Torrent) { t.State, t.Detail = download.StateError, detail })
		w.check(t)
		if note := w.mark(t).Entries[0].Note; note == "" || strings.Contains(note, detail) {
			t.Errorf("%s: %q", detail, note)
		}
	}
}

// What the person confirms while a round is on is not undone by it: the round
// writes only what it changed.
func TestTheMissingFilesConfirmedDuringARound(t *testing.T) {
	change := func(w *refillWorld, f func(m *refillMark)) func() {
		return func() {
			if err := w.st.Tx(ctx, func(tx *store.Store) error { return changeRefill(ctx, tx, f) }); err != nil {
				panic(err)
			}
		}
	}
	t.Run("the folders", func(t *testing.T) {
		w := newRefillWorld(t, false)
		w.imported(t, "torrent", refillFilm, "Il nome della rosa (1986).mkv")
		w.lose(t, true, true)
		w.start(t) // sure of the films and of the downloads
		write(t, w.root+"/downloads/"+refillFilm+"/x", "x")
		w.c.listing = change(w, func(m *refillMark) { m.Sure = append(m.Sure, FolderShows) })
		w.check(t)
		if m := w.mark(t); !slices.Equal(m.Sure, []string{FolderMovies, FolderShows}) {
			t.Errorf("%+v", m)
		}
	})
	t.Run("the files", func(t *testing.T) {
		w := newRefillWorld(t, true)
		w.imported(t, "torrent", refillPack, refillEps...)
		w.lose(t, true, true, 3)
		w.start(t)
		ids := []int64{w.rows(t)[2].ID, w.rows(t)[3].ID}
		more := change(w, func(m *refillMark) { m.Entries[0].Imports = ids })
		w.c.listing = more
		w.check(t)
		if m := w.mark(t); len(m.Entries) != 1 || !slices.Equal(m.Entries[0].Imports, ids) || !m.Entries[0].Asked {
			t.Errorf("%+v", m)
		}
		// Nor is it taken away with what the round has done.
		change(w, func(m *refillMark) { m.Entries[0].Imports = ids[:1] })()
		w.arrive(t)
		w.lose(t, true, false, 4)
		w.c.listing = more
		w.check(t)
		if m := w.mark(t); len(m.Entries) != 1 {
			t.Errorf("%+v", m)
		}
		w.check(t)
		w.whole(t, 4)
	})
}

// The time without sources counts only while the torrent could be downloaded:
// with the disk away, the torrent in error or paused, or the engine silent, it
// stops, and it starts again from nothing (message 695).
func TestTheTimeWithoutSourcesStopsWithTheTorrent(t *testing.T) {
	for name, stop := range map[string]func(*testing.T, *refillWorld, string) func(){
		"disk away": func(t *testing.T, w *refillWorld, _ string) func() {
			away := w.root + "/movies" + ".away"
			if err := os.Rename(w.root+"/movies", away); err != nil {
				t.Fatal(err)
			}
			return func() {
				if err := os.Rename(away, w.root+"/movies"); err != nil {
					t.Fatal(err)
				}
			}
		},
		"engine silent": func(_ *testing.T, w *refillWorld, _ string) func() {
			w.qbt.ListErr = errors.New("no answer")
			return func() { w.qbt.ListErr = nil }
		},
		"in error": func(_ *testing.T, w *refillWorld, hash string) func() {
			w.c.set(hash, func(t *download.Torrent) { t.State = download.StateError })
			return func() { w.c.set(hash, func(t *download.Torrent) { t.State = download.StateStalled }) }
		},
		"paused": func(_ *testing.T, w *refillWorld, hash string) func() {
			w.c.set(hash, func(t *download.Torrent) { t.State = download.StatePaused })
			return func() { w.c.set(hash, func(t *download.Torrent) { t.State = download.StateStalled }) }
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newRefillWorld(t, false)
			g := w.imported(t, "torrent", refillFilm, "Il nome della rosa (1986).mkv")
			w.lose(t, true, true)
			w.start(t)
			w.check(t)
			w.c.set(g.InfoHash, func(t *download.Torrent) { t.State, t.Availability = download.StateStalled, 0.1 })
			w.check(t)
			w.now = w.now.Add(time.Hour)
			back := stop(t, w, g.InfoHash)
			w.svc.Check(ctx, false) // the one of the engine silent fails
			w.now = w.now.Add(8 * time.Hour)
			w.svc.Check(ctx, false)
			back()
			w.check(t)
			w.now = w.now.Add(5 * time.Hour)
			w.check(t)
			if now := w.grabNow(t, g.ID); now.State != store.GrabImported || len(w.mark(t).Entries) != 1 {
				t.Fatalf("given up after 5 hours from the return: %+v", now)
			}
			w.now = w.now.Add(2 * time.Hour)
			w.check(t)
			if now := w.grabNow(t, g.ID); now.State == store.GrabImported || len(w.mark(t).Entries) != 0 {
				t.Errorf("after 7 hours still waiting: %+v", now)
			}
		})
	}
}

// The plan knows which torrents wait for ever, and which release lost was chosen.
func TestThePlanSaysWhatTheProgramWillDo(t *testing.T) {
	for _, c := range []struct {
		method        string
		waits, chosen bool
	}{{"torrent", false, false}, {MethodManual, true, true}} {
		w := newRefillWorld(t, false)
		w.imported(t, c.method, refillFilm, "Il nome della rosa (1986).mkv")
		w.lose(t, true, true)
		if p := w.plan(t); len(p.Titles) != 1 || p.Titles[0].Waits != c.waits || p.Titles[0].Chosen || p.StallAfter != w.svc.stallAfter() {
			t.Errorf("%s, with its torrent: %+v", c.method, p)
		}
		w.qbt.Entries = nil
		if p := w.plan(t); len(p.Titles) != 1 || p.Titles[0].Chosen != c.chosen || p.Titles[0].Choose {
			t.Errorf("%s, without: %+v", c.method, p)
		}
	}
}

// «Scarica di nuovo» asks the same judgement as the plan.
func TestRedownloadIsNotOverAFileChangedInTheLibrary(t *testing.T) {
	for _, edited := range []bool{false, true} {
		w := newRefillWorld(t, true)
		g := w.imported(t, "torrent", refillPack, refillEps...)
		if edited {
			f, err := os.OpenFile(w.rows(t)[0].Dest, os.O_APPEND|os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.WriteString("edited"); err != nil {
				t.Fatal(err)
			}
			f.Close()
		}
		w.lose(t, true, true, 3)
		err := Redownload(ctx, w.c, g.InfoHash)
		if errors.Is(err, ErrLibraryChanged) != edited || (len(w.c.again) == 0) != edited {
			t.Errorf("edited %v: %v, asked %v", edited, err, w.c.again)
		}
	}
}
