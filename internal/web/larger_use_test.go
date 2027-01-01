package web

import (
	"context"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/download/downloadtest"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/library"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/store"
)

// fileIndexer gives one .torrent for any release.
type fileIndexer struct {
	magnetIndexer
	torrent []byte
}

func (f fileIndexer) Download(context.Context, indexer.Release) (indexer.Payload, error) {
	return indexer.Payload{Torrent: f.torrent}, nil
}

// largerUse is a show with a library: episodes there from their own downloads,
// and a release on the list of an item, chosen with the buttons of the page.
type largerUse struct {
	*env
	root   string
	client *downloadtest.Fake
	svc    *requests.Service
	req    store.Request
}

func newLargerUse(t *testing.T, title string, files ...string) *largerUse {
	t.Helper()
	return newLargerUseWith(t, nil, title, files...)
}

func newLargerUseWith(t *testing.T, mutate func(*Options), title string, files ...string) *largerUse {
	t.Helper()
	l := &largerUse{root: t.TempDir()}
	save := filepath.Join(l.root, "downloads")
	l.client = &downloadtest.Fake{Root: save}
	naming, err := library.ParseNaming("", "")
	if err != nil {
		t.Fatal(err)
	}
	profile, err := scoring.Load("", 1)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	b.WriteString("d8:announce3:foo4:infod5:filesl")
	for _, f := range files {
		fmt.Fprintf(&b, "d6:lengthi3e4:pathl%d:%see", len(f), f)
	}
	fmt.Fprintf(&b, "e4:name%d:%see", len(title), title)
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	l.env = newEnvWith(t, func(o *Options) {
		l.svc = &requests.Service{Store: o.Store, TMDB: o.TMDB, Torrents: l.client, Indexer: fileIndexer{torrent: []byte(b.String())}, SavePath: save, Profile: profile,
			Library: &library.Importer{MoviesDir: filepath.Join(l.root, "movies"), TVDir: filepath.Join(l.root, "series"), Naming: naming, Log: quiet}, Log: quiet}
		o.Adopter = l.svc
		if mutate != nil {
			o.Torrents = l.client
			mutate(o)
		}
	})
	l.req = l.addShow()
	return l
}

// there puts an episode in the library, from a download of its own.
func (l *largerUse) there(episode int, quality, method string) store.Grab {
	l.t.Helper()
	ctx := context.Background()
	title := fmt.Sprintf("Chernobyl.S01E%02d.%s.WEB-DL.x264.ITA-OLD%d", episode, quality, episode)
	hash := fmt.Sprintf("%040d", episode)
	g, err := l.st.AddGrab(ctx, store.Grab{RequestID: l.req.ID, Season: 1, Episode: episode, ReleaseID: hash, InfoHash: hash, Title: title, Method: method, State: store.GrabImported})
	if err != nil {
		l.t.Fatal(err)
	}
	dest := filepath.Join(l.root, "series", "Chernobyl (2019)", "Season 01", fmt.Sprintf("Chernobyl (2019) - S01E%02d.avi", episode))
	l.write(dest, "OLD")
	if err := l.st.AddImport(ctx, store.Import{RequestID: l.req.ID, GrabID: g.ID, Season: 1, Episode: episode, Source: "/x", Dest: dest, Method: "hardlink", Size: 3}); err != nil {
		l.t.Fatal(err)
	}
	if err := l.st.SetItem(ctx, l.req.ID, 1, episode, store.StateSent, ""); err != nil {
		l.t.Fatal(err)
	}
	l.client.Seed(download.Torrent{Hash: hash, InfoHashV1: hash, Name: title, Progress: 1, State: download.StateActive, SavePath: l.client.SaveRoot(), ContentPath: filepath.Join(l.client.SaveRoot(), title)}, true)
	return g
}

func (l *largerUse) write(path, content string) {
	l.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		l.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		l.t.Fatal(err)
	}
}

// use presses «Usa questa» on the only release of the item, says to replace,
// and confirms the plan, each time with the form the page has. It returns the
// page of the plan.
func (l *largerUse) use(episode int, title string) string {
	l.t.Helper()
	if err := l.st.ReplaceFound(context.Background(), l.req.ID, 1, episode, []store.FoundRelease{
		{ReleaseID: "grande", Status: store.FoundAccepted, Title: title, Indexer: "Uno", Indexers: "Uno", Score: 100, Quality: "WEBDL-1080p", FoundAt: l.now}}); err != nil {
		l.t.Fatal(err)
	}
	path := fmt.Sprintf("/richieste/%d/release?stagione=1&episodio=%d", l.req.ID, episode)
	page := body(l.get(path))
	var use *sentForm
	for _, f := range formsIn(page, path, page) {
		if f.label == "Usa questa" {
			use = &f
		}
	}
	if use == nil {
		l.t.Fatalf("no «Usa questa» in the list:\n%s", page)
	}
	w := l.post(use.action, use.values)
	mustStatus(l.t, w, http.StatusOK)
	mustContain(l.t, w, "La voce ha già un download")
	action, form := formOf(l.t, body(w))
	w = l.post(action, form)
	mustStatus(l.t, w, http.StatusOK)
	plan := body(w)
	action, form = formOf(l.t, plan)
	mustStatus(l.t, l.post(action, form), http.StatusOK)
	return html.UnescapeString(plan)
}

// arrive completes the torrent sent and runs the monitor.
func (l *largerUse) arrive() {
	l.t.Helper()
	l.client.Lock()
	e := &l.client.Entries[len(l.client.Entries)-1]
	e.Progress, e.State, e.SavePath, e.ContentPath = 1, download.StateActive, l.client.Root, filepath.Join(l.client.Root, e.Name)
	for i := range e.Files {
		e.Files[i].Progress = 1
		l.write(filepath.Join(l.client.Root, filepath.FromSlash(e.Files[i].Name)), "NEW")
	}
	l.client.Unlock()
	for range 2 {
		if _, err := l.svc.Check(context.Background(), false); err != nil {
			l.t.Fatal(err)
		}
	}
}

// library is the content of the files of the library, by name.
func (l *largerUse) library() map[string]string {
	l.t.Helper()
	out := map[string]string{}
	filepath.WalkDir(filepath.Join(l.root, "series"), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			b, _ := os.ReadFile(p)
			out[strings.TrimSuffix(d.Name(), filepath.Ext(p))] = string(b)
		}
		return nil
	})
	return out
}

// A whole season in single episodes of different releases, one better than the
// pack and one chosen by hand: «Usa questa» on a pack in the list of the season
// takes the place of all of them, with the plan shown (message 540, 5).
func TestAPackByHandTakesThePlaceOfAWholeSeason(t *testing.T) {
	t.Parallel()
	const pack = "Chernobyl.S01.1080p.WEB-DL.x264.ITA-PACK"
	var files []string
	for e := 1; e <= 5; e++ {
		files = append(files, fmt.Sprintf("Chernobyl.S01E%02d.mkv", e))
	}
	l := newLargerUse(t, pack, files...)
	var olds []store.Grab
	for e, q := range []string{"1080p", "2160p", "720p", "1080p", "1080p"} {
		method := "torrent"
		if e == 2 {
			method = requests.MethodManual
		}
		olds = append(olds, l.there(e+1, q, method))
	}
	if err := l.st.SetItem(context.Background(), l.req.ID, 1, 0, store.StateSent, ""); err != nil {
		t.Fatal(err)
	}
	plan := l.use(0, pack)
	for _, o := range olds {
		if !strings.Contains(plan, o.Title) {
			t.Errorf("the plan does not name %s", o.Title)
		}
	}
	if got := l.library(); len(got) != 5 || got["Chernobyl (2019) - S01E02"] != "OLD" {
		t.Errorf("before the pack arrives the library changed: %v", got)
	}
	l.arrive()
	got := l.library()
	for name, content := range got {
		if content != "NEW" {
			t.Errorf("%s = %q", name, content)
		}
	}
	if len(got) != 5 {
		t.Errorf("library = %v, want the five episodes of the pack", got)
	}
	gs, _ := l.st.Grabs(context.Background(), l.req.ID)
	for _, g := range gs {
		want := store.GrabReplaced
		if g.Title == pack {
			want = store.GrabImported
		}
		if g.State != want {
			t.Errorf("%s = %s, want %s", g.Title, g.State, want)
		}
	}
}

// A release the search leaves, one file with the missing episode and a better
// one: «Usa questa» works, and takes the place of the better one too, so that
// no other action is needed.
func TestADoubleInOneFileByHand(t *testing.T) {
	t.Parallel()
	const double = "Chernobyl.S01E01E02.720p.WEB-DL.x264.ITA-DUE"
	l := newLargerUse(t, double, "Chernobyl.S01E01E02.mkv")
	old := l.there(2, "2160p", "torrent")
	if err := l.st.SetItem(context.Background(), l.req.ID, 1, 1, store.StateNotFound, ""); err != nil {
		t.Fatal(err)
	}
	plan := l.use(1, double)
	if !strings.Contains(plan, old.Title) {
		t.Errorf("the plan does not name %s", old.Title)
	}
	l.arrive()
	if got := l.library(); len(got) != 1 || got["Chernobyl (2019) - S01E01-E02"] != "NEW" {
		t.Errorf("library = %v, want the one file of both", got)
	}
}

// «Usa questa» on a release of four episodes, three of them there, whose files
// do not name the show (message 544): each episode has its own file, or, when
// no name says which is which, nothing goes away.
func TestAReleaseByHandWhoseFilesDoNotNameTheShow(t *testing.T) {
	t.Parallel()
	const title = "Chernobyl.S01E01-E04.1080p.WEB-DL.x264.ITA-PACK"
	for file, read := range map[string]bool{"1x%02d Titolo.avi": true, "S01E%02d - Titolo.mkv": true, "%02d - Titolo.avi": false} {
		t.Run(file, func(t *testing.T) {
			var files []string
			for e := 1; e <= 4; e++ {
				files = append(files, fmt.Sprintf(file, e))
			}
			l := newLargerUse(t, title, files...)
			for e := 1; e <= 3; e++ {
				l.there(e, "720p", "torrent")
			}
			l.use(2, title)
			l.arrive()
			content, n := "OLD", 3
			if read {
				content, n = "NEW", 4
			}
			got := l.library()
			for e := 1; e <= n; e++ {
				if name := fmt.Sprintf("Chernobyl (2019) - S01E%02d", e); got[name] != content {
					t.Errorf("%s = %q, want %q", name, got[name], content)
				}
			}
			if len(got) != n {
				t.Errorf("%d files, want %d: %v", len(got), n, got)
			}
		})
	}
}
