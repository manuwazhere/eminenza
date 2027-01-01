package requests

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/download/downloadtest"
	"github.com/manuwazhere/eminenza/internal/library"
	"github.com/manuwazhere/eminenza/internal/store"
)

// withLibrary gives the monitor env a library in a temporary folder and
// makes the blocked-name torrent complete, with its files on disk.
func withLibrary(t *testing.T, e *monitorEnv, files map[string]int) (*library.Importer, string) {
	t.Helper()
	root := t.TempDir()
	n, err := library.ParseNaming("", "")
	if err != nil {
		t.Fatal(err)
	}
	im := &library.Importer{MoviesDir: filepath.Join(root, "movies"), TVDir: filepath.Join(root, "series"), Naming: n}
	e.svc.Library = im
	save := filepath.Join(root, "downloads")
	var qf []download.File
	for name, size := range files {
		p := filepath.Join(save, filepath.FromSlash(name))
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(strings.Repeat("x", size)), 0o644); err != nil {
			t.Fatal(err)
		}
		qf = append(qf, download.File{Name: name, Size: int64(size), Progress: 1, Wanted: true})
	}
	tr := e.torrent(e.grab.InfoHash)
	tr.Progress, tr.State, tr.SavePath = 1, download.StateActive, save
	e.qbt.files = map[string][]download.File{e.grab.InfoHash: qf}
	return im, root
}

func TestCheckImportsCompletedMovie(t *testing.T) {
	t.Parallel()
	e := newMonitorEnv(t)
	im, _ := withLibrary(t, e, map[string]int{
		blockedName + "/" + blockedName + ".mkv": 100,
		blockedName + "/Sample/sample.mkv":       5,
		blockedName + "/" + blockedName + ".nfo": 1,
		blockedName + "/ita.srt":                 1,
	})
	rep := e.check(t)
	g := rep.Checks[0].Grab
	if g.State != store.GrabImported || !strings.Contains(g.Note, "2 file importati (2 hardlink)") {
		t.Fatalf("grab = %+v", g)
	}
	dest := filepath.Join(im.MoviesDir, "Il nome della rosa (1986) [tmdbid-192]", "Il nome della rosa (1986).mkv")
	if _, err := os.Stat(dest); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(strings.TrimSuffix(dest, ".mkv") + ".it.srt"); err != nil {
		t.Error(err)
	}
	imports, _ := e.st.Imports(context.Background(), e.req.ID)
	if len(imports) != 2 || imports[0].GrabID != g.ID || imports[0].Method != "hardlink" {
		t.Errorf("imports = %+v", imports)
	}
	if gs, _ := e.st.ActiveGrabs(context.Background()); len(gs) != 0 {
		t.Errorf("imported grab still followed: %+v", gs)
	}
	if got := e.events(t); got != "completed,imported,finished" { // the movie is "completata": sent and imported
		t.Errorf("events = %s", got)
	}
	// The torrent keeps seeding.
	e.untouched(t)
	if e.torrent(e.grab.InfoHash) == nil {
		t.Error("torrent removed after import")
	}
}

func TestCheckImportCopiesOnEXDEV(t *testing.T) {
	t.Parallel()
	e := newMonitorEnv(t)
	im, _ := withLibrary(t, e, map[string]int{"Rosa/rosa.1986.mkv": 100})
	im.Link = func(o, n string) error { return &os.LinkError{Op: "link", Old: o, New: n, Err: syscall.EXDEV} }
	g := e.check(t).Checks[0].Grab
	if g.State != store.GrabImported || !strings.Contains(g.Note, "(1 copia)") {
		t.Errorf("grab = %+v", g)
	}
}

func TestCheckImportFailureAndRetry(t *testing.T) {
	t.Parallel()
	e := newMonitorEnv(t)
	im, _ := withLibrary(t, e, map[string]int{"Rosa/rosa.1986.mkv": 100})
	dest := filepath.Join(im.MoviesDir, "Il nome della rosa (1986) [tmdbid-192]", "Il nome della rosa (1986).mkv")
	os.MkdirAll(filepath.Dir(dest), 0o755)
	os.WriteFile(dest, []byte("someone else's"), 0o644)

	g := e.check(t).Checks[0].Grab
	if g.State != store.GrabImportFailed || !strings.Contains(g.Note, "import non riuscito") {
		t.Fatalf("grab = %+v", g)
	}
	if data, _ := os.ReadFile(dest); string(data) != "someone else's" {
		t.Error("existing file overwritten")
	}
	// Not retried on its own.
	if rep := e.check(t); len(rep.Checks) != 0 {
		t.Errorf("failed import checked again: %+v", rep.Checks)
	}
	// Retried on request, once the file is out of the way.
	os.Remove(dest)
	if n, err := e.svc.RetryImports(context.Background(), e.req.ID); err != nil || n != 1 {
		t.Fatalf("RetryImports = %d, %v", n, err)
	}
	if g := e.check(t).Checks[0].Grab; g.State != store.GrabImported {
		t.Errorf("grab after retry = %+v", g)
	}
	if _, err := e.svc.RetryImports(context.Background(), e.req.ID); err == nil {
		t.Error("RetryImports with nothing to retry succeeded")
	}
}

// A torrent in error (qBittorrent: missingFiles, error) is not complete and
// not imported, even at 100%: it stays followed with a note, the monitor does
// not look at it often, and once the error goes it is imported as usual.
func TestCheckErrorIsNotImported(t *testing.T) {
	t.Parallel()
	for _, state := range []string{"missingFiles", "error"} {
		t.Run(state, func(t *testing.T) {
			e := newMonitorEnv(t)
			im, _ := withLibrary(t, e, map[string]int{"Rosa/rosa.1986.mkv": 100})
			tell(e.torrent(e.grab.InfoHash), state)
			for range 2 {
				rep := e.check(t)
				g := rep.Checks[0].Grab
				if g.State != store.GrabDownloading || g.Note != "file mancanti o errore del client ("+state+")" {
					t.Fatalf("grab = %+v", g)
				}
				if Active(rep) {
					t.Error("a torrent in error counts as a download in progress")
				}
			}
			if imports, _ := e.st.Imports(context.Background(), e.req.ID); len(imports) != 0 {
				t.Errorf("imports = %+v", imports)
			}
			if _, err := os.Stat(im.MoviesDir); !os.IsNotExist(err) {
				t.Errorf("library folder: %v, want nothing imported", err)
			}
			if got := e.events(t); got != "" {
				t.Errorf("events = %s, want none", got)
			}
			if gs, _ := e.st.ActiveGrabs(context.Background()); len(gs) != 1 {
				t.Errorf("active grabs = %+v, want the one in error still followed", gs)
			}

			tell(e.torrent(e.grab.InfoHash), "stalledUP")
			if g := e.check(t).Checks[0].Grab; g.State != store.GrabImported {
				t.Errorf("grab once the error is gone = %+v", g)
			}
		})
	}
}

// Below 100% too, the error is what the note says; without the downloader's
// words the note has no empty brackets.
func TestCheckErrorWhileDownloading(t *testing.T) {
	t.Parallel()
	e := newMonitorEnv(t)
	tr := e.torrent(e.grab.InfoHash)
	tr.Progress = 0.4
	tell(tr, "error")
	g := e.check(t).Checks[0].Grab
	if g.State != store.GrabDownloading || g.Note != "file mancanti o errore del client (error)" {
		t.Errorf("grab = %+v", g)
	}

	e.svc.Torrents = &fakeTorrents{existing: []download.Torrent{{Hash: e.grab.InfoHash, State: download.StateError, Progress: 1}}}
	g = e.check(t).Checks[0].Grab
	if g.State != store.GrabDownloading || g.Note != "file mancanti o errore del client" {
		t.Errorf("grab without a detail = %+v", g)
	}
}

func TestCheckImportSeasonPack(t *testing.T) {
	t.Parallel()
	e := newMonitorEnv(t)
	ctx := context.Background()
	// Turn the request into a show with a season pack grab.
	sr, _, _ := e.st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 87108, Title: "Chernobyl", Year: 2019}, []store.Item{{Season: 1}})
	pack := rel("Chernobyl.S01.2160p.WEB-DL.HEVC.ITA-GRP", 10*gib, 5)
	g, _ := e.st.AddGrab(ctx, store.Grab{RequestID: sr.ID, Season: 1, ReleaseID: pack.ID(), InfoHash: pack.InfoHash, Title: pack.Title, Method: "torrent"})
	e.st.DeleteRequest(ctx, e.req.ID)
	e.grab, e.req = g, sr
	e.qbt.Entries = []downloadtest.Entry{downloadtest.Ours(download.Torrent{Hash: pack.InfoHash, Name: pack.Title})}
	im, _ := withLibrary(t, e, map[string]int{
		"Chernobyl.S01/Chernobyl.S01E01.2160p.mkv": 10,
		"Chernobyl.S01/Chernobyl.S01E02.2160p.mkv": 10,
	})
	got := e.check(t).Checks[0].Grab
	if got.State != store.GrabImported {
		t.Fatalf("grab = %+v", got)
	}
	for _, ep := range []string{"S01E01", "S01E02"} {
		p := filepath.Join(im.TVDir, "Chernobyl (2019) [tmdbid-87108]", "Season 01", "Chernobyl (2019) - "+ep+".mkv")
		if _, err := os.Stat(p); err != nil {
			t.Error(err)
		}
	}
}

// TestCheckImportThroughSymlinkedSavePath mirrors the containers:
// qBittorrent reports /downloads/..., which in the app container is a
// symlink into the single /srv/media mount. The files count as inside the
// torrent's folder and are hardlinked, not copied.
func TestCheckImportThroughSymlinkedSavePath(t *testing.T) {
	t.Parallel()
	e := newMonitorEnv(t)
	im, root := withLibrary(t, e, map[string]int{blockedName + "/" + blockedName + ".mkv": 100})
	link := filepath.Join(root, "dl-link")
	if err := os.Symlink(filepath.Join(root, "downloads"), link); err != nil {
		t.Fatal(err)
	}
	e.torrent(e.grab.InfoHash).SavePath = link
	g := e.check(t).Checks[0].Grab
	if g.State != store.GrabImported || !strings.Contains(g.Note, "1 hardlink") {
		t.Fatalf("grab = %+v", g)
	}
	imports, _ := e.st.Imports(context.Background(), e.req.ID)
	if len(imports) != 1 || !strings.HasPrefix(imports[0].Source, link+string(filepath.Separator)) {
		t.Fatalf("imports = %+v", imports)
	}
	src, _ := os.Stat(filepath.Join(root, "downloads", blockedName, blockedName+".mkv"))
	dst, _ := os.Stat(filepath.Join(im.MoviesDir, "Il nome della rosa (1986) [tmdbid-192]", "Il nome della rosa (1986).mkv"))
	if src == nil || dst == nil || !os.SameFile(src, dst) {
		t.Error("library file is not a hardlink of the download")
	}
}

// A torrent of one file kept as name/name, as the embedded engine keeps a
// v2 or hybrid one (spike, phase 2): the content path is a folder named like
// the file. The import goes by the list of files under the save path, not
// by the content path, and the files may still be deleted with it.
func TestCheckImportSingleFileInAFolderOfItsName(t *testing.T) {
	t.Parallel()
	e := newMonitorEnv(t)
	file := blockedName + ".mkv"
	im, root := withLibrary(t, e, map[string]int{file + "/" + file: 100})
	save := filepath.Join(root, "downloads")
	content := filepath.Join(save, file)
	e.torrent(e.grab.InfoHash).ContentPath = content
	g := e.check(t).Checks[0].Grab
	if g.State != store.GrabImported {
		t.Fatalf("grab = %+v", g)
	}
	imports, _ := e.st.Imports(context.Background(), e.req.ID)
	if len(imports) != 1 || imports[0].Source != filepath.Join(content, file) {
		t.Fatalf("imports = %+v, want the file inside the folder", imports)
	}
	dest := filepath.Join(im.MoviesDir, "Il nome della rosa (1986) [tmdbid-192]", "Il nome della rosa (1986).mkv")
	if _, err := os.Stat(dest); err != nil {
		t.Error(err)
	}
	if !download.FilesRemovable(save, content) {
		t.Errorf("FilesRemovable(%s, %s) = false, want true", save, content)
	}
}

// The note of an import is Italian, with the plural right.
func TestImportNoteItalian(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		files   int
		methods map[string]int
		want    string
	}{
		{2, map[string]int{"copy": 2}, "2 file importati (2 copie)"},
		{1, map[string]int{"hardlink": 1}, "1 file importato (1 hardlink)"},
		{1, map[string]int{"copy": 1}, "1 file importato (1 copia)"},
		{3, map[string]int{"hardlink": 1, "copy": 1, "existing": 1}, "3 file importati (1 hardlink, 1 copia, 1 già presente)"},
		{2, map[string]int{"hardlink": 2}, "2 file importati (2 hardlink)"},
	} {
		if got := importNote(c.files, c.methods); got != c.want {
			t.Errorf("%v: %q, want %q", c.methods, got, c.want)
		}
	}
	for method, want := range map[string]string{"copy": "copia", "hardlink": "hardlink", "existing": "già presente"} {
		if got := MethodLabel(method); got != want {
			t.Errorf("%s: %q", method, got)
		}
	}
}
