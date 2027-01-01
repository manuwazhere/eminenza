package requests

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/download/downloadtest"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/store/storetest"
)

func hash(c byte) string { return strings.Repeat(string(c), 40) }

const savePath = "/srv/media/downloads"

type deleteEnv struct {
	st  *store.Store
	qbt *fakeClient
	d   *Deleter
}

func newDeleteEnv(t *testing.T, torrents ...downloadtest.Entry) *deleteEnv {
	t.Helper()
	st := storetest.Open(t)
	t.Cleanup(func() { st.Close() })
	f := newFakeClient(torrents...)
	return &deleteEnv{st: st, qbt: f, d: &Deleter{
		Store: st, Torrents: f, SavePath: savePath,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}}
}

// request adds a movie request with one grab per hash.
func (e *deleteEnv) request(t *testing.T, tmdbID int, hashes ...string) int64 {
	t.Helper()
	ctx := context.Background()
	r, _, err := e.st.AddRequest(ctx, store.Request{Kind: "movie", TMDBID: tmdbID, Title: "Film"}, []store.Item{{}})
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range hashes {
		if _, err := e.st.AddGrab(ctx, store.Grab{RequestID: r.ID, ReleaseID: h, InfoHash: h, Title: "Release " + h[:1], Method: "torrent"}); err != nil {
			t.Fatal(err)
		}
	}
	return r.ID
}

func (e *deleteEnv) exists(t *testing.T, id int64) bool {
	t.Helper()
	_, err := e.st.Request(context.Background(), id)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	return err == nil
}

func planFor(t *testing.T, plan DeletePlan, h string) TorrentPlan {
	t.Helper()
	for _, tp := range plan.Torrents {
		if tp.Hash == h {
			return tp
		}
	}
	t.Fatalf("no plan for torrent %s", h[:1])
	return TorrentPlan{}
}

func TestDeleteAll(t *testing.T) {
	t.Parallel()
	e := newDeleteEnv(t,
		downloadtest.Ours(download.Torrent{Hash: hash('a'), Name: "Inside", ContentPath: savePath + "/Inside"}),
		downloadtest.Ours(download.Torrent{Hash: hash('b'), Name: "Outside", ContentPath: "/srv/media/movies/Outside"}),
		downloadtest.Theirs(download.Torrent{Hash: hash('c'), Name: "Other category", ContentPath: savePath + "/Other"}),
		downloadtest.Ours(download.Torrent{Hash: hash('e'), Name: "Escape", ContentPath: savePath + "/../movies/Escape"}),
		downloadtest.Ours(download.Torrent{Hash: hash('f'), Name: "Save path itself", ContentPath: savePath}),
	)
	id := e.request(t, 1, hash('a'), hash('b'), hash('c'), hash('d'), hash('e'), hash('f'))
	ctx := context.Background()

	plan, err := e.d.Plan(ctx, id, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	if len(e.qbt.deletes) != 0 || !e.exists(t, id) {
		t.Fatal("Plan changed something")
	}
	for _, c := range []struct {
		h             byte
		remove, files bool
		note          string
	}{
		{'a', true, true, ""},
		{'b', true, false, "i file NON vengono toccati: si trovano in /srv/media/movies/Outside, fuori da " + savePath},
		{'c', false, false, "altra categoria"},
		{'d', false, false, "non è più fra i download"},
		{'e', true, false, "i file NON vengono toccati"},
		{'f', true, false, "cartella dei download stessa"},
	} {
		tp := planFor(t, plan, hash(c.h))
		if tp.Remove != c.remove || tp.DeleteFiles != c.files || !strings.Contains(tp.Note, c.note) {
			t.Errorf("torrent %c: plan %+v, want remove=%v files=%v note ~ %q", c.h, tp, c.remove, c.files, c.note)
		}
	}

	out, err := e.d.Execute(ctx, plan)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	want := []string{hash('a') + " true", hash('b') + " false", hash('e') + " false", hash('f') + " false"}
	if strings.Join(e.qbt.deletes, ",") != strings.Join(want, ",") {
		t.Errorf("deletes = %v, want %v", e.qbt.deletes, want)
	}
	if len(e.qbt.Entries) != 1 || e.qbt.Entries[0].Ours {
		t.Errorf("torrents left = %+v, want only the one of the other category", e.qbt.Entries)
	}
	if len(out.Torrents) != 6 || !out.Torrents[0].Removed || !out.Torrents[0].FilesDeleted || out.Torrents[2].Removed {
		t.Errorf("outcomes = %+v", out)
	}
	if e.exists(t, id) {
		t.Error("request still in the database")
	}
}

func TestDeleteKeepFiles(t *testing.T) {
	t.Parallel()
	e := newDeleteEnv(t, downloadtest.Ours(download.Torrent{Hash: hash('a'), ContentPath: savePath + "/Film"}))
	id := e.request(t, 1, hash('a'))
	ctx := context.Background()
	plan, err := e.d.Plan(ctx, id, KeepFiles)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.d.Execute(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if len(e.qbt.deletes) != 1 || e.qbt.deletes[0] != hash('a')+" false" || e.exists(t, id) {
		t.Errorf("deletes = %v, request exists = %v", e.qbt.deletes, e.exists(t, id))
	}
}

func TestDeleteDBOnly(t *testing.T) {
	t.Parallel()
	e := newDeleteEnv(t, downloadtest.Ours(download.Torrent{Hash: hash('a'), ContentPath: savePath + "/Film"}))
	id := e.request(t, 1, hash('a'))
	ctx := context.Background()
	plan, err := e.d.Plan(ctx, id, DBOnly)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.d.Execute(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if e.qbt.Calls != 0 {
		t.Errorf("qBittorrent called %d times with DBOnly", e.qbt.Calls)
	}
	if e.exists(t, id) || len(e.qbt.Entries) != 1 {
		t.Error("want the request gone and the torrent kept")
	}
}

func TestDeleteWithoutSavePathKeepsFiles(t *testing.T) {
	t.Parallel()
	e := newDeleteEnv(t, downloadtest.Ours(download.Torrent{Hash: hash('a'), ContentPath: savePath + "/Film"}))
	e.d.SavePath = ""
	id := e.request(t, 1, hash('a'))
	plan, err := e.d.Plan(context.Background(), id, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	if tp := plan.Torrents[0]; !tp.Remove || tp.DeleteFiles || !strings.Contains(tp.Note, "QBT_SAVE_PATH non impostata") {
		t.Errorf("plan = %+v", tp)
	}
}

func TestDeleteSharedTorrentKept(t *testing.T) {
	t.Parallel()
	e := newDeleteEnv(t, downloadtest.Ours(download.Torrent{Hash: hash('a'), ContentPath: savePath + "/Pack"}))
	id := e.request(t, 1, hash('a'))
	other := e.request(t, 2, hash('a'))
	ctx := context.Background()
	plan, err := e.d.Plan(ctx, id, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.d.Execute(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if len(e.qbt.deletes) != 0 || !strings.Contains(plan.Torrents[0].Note, "richiesta 2") {
		t.Errorf("deletes = %v, note = %q", e.qbt.deletes, plan.Torrents[0].Note)
	}
	if e.exists(t, id) || !e.exists(t, other) {
		t.Error("want only the first request gone")
	}
}

func TestDeleteRechecksBeforeRemoving(t *testing.T) {
	t.Parallel()
	e := newDeleteEnv(t, downloadtest.Ours(download.Torrent{Hash: hash('a'), ContentPath: savePath + "/Film"}))
	id := e.request(t, 1, hash('a'))
	ctx := context.Background()
	plan, err := e.d.Plan(ctx, id, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	// Between the plan and the confirmation the torrent moves to another
	// category: it must not be touched.
	e.qbt.Entries[0].Ours = false
	out, err := e.d.Execute(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	if len(e.qbt.deletes) != 0 || out.Torrents[0].Removed {
		t.Errorf("deletes = %v, outcome = %+v", e.qbt.deletes, out.Torrents[0])
	}
}

func TestDeleteFailureKeepsRequest(t *testing.T) {
	t.Parallel()
	e := newDeleteEnv(t, downloadtest.Ours(download.Torrent{Hash: hash('a'), ContentPath: savePath + "/Film"}))
	e.qbt.DeleteErr = errClient
	id := e.request(t, 1, hash('a'))
	ctx := context.Background()
	plan, err := e.d.Plan(ctx, id, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	out, err := e.d.Execute(ctx, plan)
	if err == nil || out.Torrents[0].Err == nil {
		t.Fatalf("Execute err = %v, outcome = %+v, want a failure", err, out)
	}
	if !e.exists(t, id) {
		t.Error("request deleted although its torrent is still there")
	}
}

func TestDeleteMissingRequest(t *testing.T) {
	t.Parallel()
	e := newDeleteEnv(t)
	if _, err := e.d.Plan(context.Background(), 42, DeleteAll); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("err = %v, want store.ErrNotFound", err)
	}
}

// withImports gives the env a movie library with two imported files of the
// request (hardlinks of the downloads) and one import recorded outside it.
func (e *deleteEnv) withImports(t *testing.T, id int64) (movies string, inLib []string, outside string) {
	t.Helper()
	root := t.TempDir()
	movies = filepath.Join(root, "movies")
	e.d.MoviesDir = movies
	dir := filepath.Join(movies, "Film (1986) [tmdbid-1]")
	os.MkdirAll(dir, 0o755)
	os.MkdirAll(filepath.Join(root, "downloads"), 0o755)
	for _, name := range []string{"Film (1986).mkv", "Film (1986).it.srt"} {
		src := filepath.Join(root, "downloads", name)
		os.WriteFile(src, []byte("x"), 0o644)
		dst := filepath.Join(dir, name)
		if err := os.Link(src, dst); err != nil {
			t.Fatal(err)
		}
		inLib = append(inLib, dst)
	}
	outside = filepath.Join(root, "elsewhere.mkv")
	os.WriteFile(outside, []byte("x"), 0o644)
	ctx := context.Background()
	for _, p := range append(inLib, outside) {
		if err := e.st.AddImport(ctx, store.Import{RequestID: id, Source: "/dl/x", Dest: p, Method: "hardlink"}); err != nil {
			t.Fatal(err)
		}
	}
	return movies, inLib, outside
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func TestDeleteLibraryFiles(t *testing.T) {
	t.Parallel()
	e := newDeleteEnv(t, downloadtest.Ours(download.Torrent{Hash: hash('a'), ContentPath: savePath + "/Film"}))
	id := e.request(t, 1, hash('a'))
	movies, inLib, outside := e.withImports(t, id)
	ctx := context.Background()

	plan, err := e.d.Plan(ctx, id, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Library) != 3 || !plan.Library[0].Remove || !plan.Library[1].Remove || plan.Library[2].Remove ||
		!strings.Contains(plan.Library[2].Note, "non è dentro MOVIES_DIR") {
		t.Fatalf("library plan = %+v", plan.Library)
	}
	if !exists(inLib[0]) {
		t.Fatal("Plan removed a file")
	}
	out, err := e.d.Execute(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range inLib {
		if exists(p) {
			t.Errorf("%s still in the library", p)
		}
	}
	if exists(filepath.Dir(inLib[0])) || !exists(movies) {
		t.Error("want the empty movie folder gone and the library folder kept")
	}
	if !exists(outside) {
		t.Error("file outside the library removed")
	}
	// The downloads (the other names of the hardlinks) are qBittorrent's to remove.
	if !exists(filepath.Join(filepath.Dir(movies), "downloads", "Film (1986).mkv")) {
		t.Error("download removed by the app")
	}
	if len(e.qbt.deletes) != 1 || e.qbt.deletes[0] != hash('a')+" true" {
		t.Errorf("deletes = %v", e.qbt.deletes)
	}
	if len(out.Library) != 3 || !out.Library[0].Removed || out.Library[2].Removed || e.exists(t, id) {
		t.Errorf("outcome = %+v", out.Library)
	}
}

func TestDeleteLibraryKeptWithFlags(t *testing.T) {
	t.Parallel()
	for _, mode := range []DeleteMode{KeepFiles, DBOnly} {
		e := newDeleteEnv(t, downloadtest.Ours(download.Torrent{Hash: hash('a'), ContentPath: savePath + "/Film"}))
		id := e.request(t, 1, hash('a'))
		_, inLib, _ := e.withImports(t, id)
		ctx := context.Background()
		plan, err := e.d.Plan(ctx, id, mode)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.d.Execute(ctx, plan); err != nil {
			t.Fatal(err)
		}
		for _, p := range inLib {
			if !exists(p) {
				t.Errorf("mode %d: %s removed", mode, p)
			}
		}
	}
}

func TestDeleteLibraryUnsetOrFailing(t *testing.T) {
	t.Parallel()
	e := newDeleteEnv(t)
	id := e.request(t, 1)
	_, inLib, _ := e.withImports(t, id)
	ctx := context.Background()

	movies := e.d.MoviesDir
	e.d.MoviesDir = ""
	plan, _ := e.d.Plan(ctx, id, DeleteAll)
	if plan.Library[0].Remove || !strings.Contains(plan.Library[0].Note, "MOVIES_DIR non impostata") {
		t.Errorf("plan = %+v", plan.Library[0])
	}

	// A folder where a file was recorded: not removed, request kept.
	e.d.MoviesDir = movies
	os.Remove(inLib[0])
	os.Mkdir(inLib[0], 0o755)
	plan, _ = e.d.Plan(ctx, id, DeleteAll)
	if _, err := e.d.Execute(ctx, plan); err == nil {
		t.Fatal("Execute succeeded")
	}
	if !e.exists(t, id) || !exists(inLib[0]) {
		t.Error("want the request and the folder kept")
	}
}

// TestDeleteNeverRemovesDownloadsItself checks the rule for a save path
// with no subfolder per app (QBT_SAVE_PATH=/srv/media/downloads, shared
// with other torrents): the app removes downloads only through qBittorrent
// (torrents/delete with deleteFiles, for torrents of its category), never by
// path; it removes by path only the files it recorded as imported into the
// library. The fake qBittorrent leaves the disk alone, so every download
// must still be there afterwards.
func TestDeleteNeverRemovesDownloadsItself(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	downloads := filepath.Join(root, "downloads")
	movies := filepath.Join(root, "movies")
	ours := filepath.Join(downloads, "Film.1986.1080p.ITA.mkv")
	e := newDeleteEnv(t,
		downloadtest.Ours(download.Torrent{Hash: hash('a'), Name: "Film.1986.1080p.ITA.mkv", SavePath: downloads, ContentPath: ours}),
		downloadtest.Theirs(download.Torrent{Hash: hash('b'), Name: "Altro.mkv", SavePath: downloads, ContentPath: filepath.Join(downloads, "Altro.mkv")}))
	e.d.SavePath, e.d.MoviesDir = downloads, movies
	id := e.request(t, 1, hash('a'), hash('b'))

	write := func(p string) string {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	dls := []string{write(ours), write(filepath.Join(downloads, "Altro.mkv")), write(filepath.Join(downloads, "sciolto.mkv"))}
	movieDir := filepath.Join(movies, "Film (1986) [tmdbid-1]")
	imported := filepath.Join(movieDir, "Film (1986).mkv")
	os.MkdirAll(movieDir, 0o755)
	if err := os.Link(ours, imported); err != nil {
		t.Fatal(err)
	}
	notOurs := []string{write(filepath.Join(movieDir, "movie.nfo")), write(filepath.Join(movies, "Altro (2000)", "Altro (2000).mkv"))}
	ctx := context.Background()
	if err := e.st.AddImport(ctx, store.Import{RequestID: id, Source: ours, Dest: imported, Method: "hardlink"}); err != nil {
		t.Fatal(err)
	}

	plan, err := e.d.Plan(ctx, id, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.d.Execute(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if len(e.qbt.deletes) != 1 || e.qbt.deletes[0] != hash('a')+" true" {
		t.Errorf("deletes = %v, want only our torrent, with its files, through qBittorrent", e.qbt.deletes)
	}
	for _, p := range dls {
		if !exists(p) {
			t.Errorf("%s removed by the app: downloads go only through qBittorrent", p)
		}
	}
	if exists(imported) {
		t.Error("recorded import still in the library")
	}
	for _, p := range notOurs {
		if !exists(p) {
			t.Errorf("%s removed although the app never imported it", p)
		}
	}
	if e.exists(t, id) {
		t.Error("request still in the database")
	}
}

// TestDeleteSymlinkedSavePath: QBT_SAVE_PATH=/downloads is a symlink in the
// app container; the content path qBittorrent reports under it counts as
// inside, so its files are deleted (by qBittorrent).
func TestDeleteSymlinkedSavePath(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	real := filepath.Join(root, "media", "downloads")
	os.MkdirAll(filepath.Join(real, "Film"), 0o755)
	link := filepath.Join(root, "downloads")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	e := newDeleteEnv(t, downloadtest.Ours(download.Torrent{Hash: hash('a'), SavePath: link, ContentPath: filepath.Join(link, "Film")}))
	e.d.SavePath = link
	id := e.request(t, 1, hash('a'))
	ctx := context.Background()
	plan, err := e.d.Plan(ctx, id, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	if tp := planFor(t, plan, hash('a')); !tp.Remove || !tp.DeleteFiles {
		t.Fatalf("plan = %+v", tp)
	}
	if _, err := e.d.Execute(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if len(e.qbt.deletes) != 1 || e.qbt.deletes[0] != hash('a')+" true" {
		t.Errorf("deletes = %v", e.qbt.deletes)
	}
}

// Deleting a show takes the empty folders of the library with it: the season
// folder and the folder of the title; a folder with files of the media
// server in it stays, and so does the library folder.
func TestDeleteLibraryEmptyFolders(t *testing.T) {
	t.Parallel()
	for _, withNFO := range []bool{false, true} {
		name := "empty title folder"
		if withNFO {
			name = "title folder with a file of the media server"
		}
		t.Run(name, func(t *testing.T) {
			e := newDeleteEnv(t)
			ctx := context.Background()
			r, _, err := e.st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 87108, Title: "Chernobyl"}, []store.Item{{Season: 1}, {Season: 2}})
			if err != nil {
				t.Fatal(err)
			}
			series := filepath.Join(t.TempDir(), "series")
			e.d.TVDir = series
			title := filepath.Join(series, "Chernobyl (2019) [tmdbid-87108]")
			var files []string
			for _, season := range []string{"Season 01", "Season 02"} {
				dir := filepath.Join(title, season)
				os.MkdirAll(dir, 0o755)
				p := filepath.Join(dir, "Chernobyl (2019) - S01E01.mkv")
				os.WriteFile(p, []byte("x"), 0o644)
				files = append(files, p)
				if err := e.st.AddImport(ctx, store.Import{RequestID: r.ID, Source: "/dl/x", Dest: p, Method: "hardlink"}); err != nil {
					t.Fatal(err)
				}
			}
			if withNFO {
				os.WriteFile(filepath.Join(title, "tvshow.nfo"), []byte("x"), 0o644)
			}
			plan, err := e.d.Plan(ctx, r.ID, DeleteAll)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := e.d.Execute(ctx, plan); err != nil {
				t.Fatal(err)
			}
			for _, f := range files {
				if exists(f) || exists(filepath.Dir(f)) {
					t.Errorf("%s or its season folder is still there", f)
				}
			}
			if !exists(series) {
				t.Error("the library folder was removed")
			}
			if exists(title) != withNFO {
				t.Errorf("title folder exists = %v, want %v", exists(title), withNFO)
			}
		})
	}
}

// A grab that was replaced and whose torrent is already out of qBittorrent is
// "già rimosso": it is not something that stays. The log counts only the
// torrents really removed.
func TestDeletePlanReplacedAlreadyGone(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newDeleteEnv(t,
		downloadtest.Ours(download.Torrent{Hash: hash('b'), Name: "Current", ContentPath: savePath + "/Current"}),
		downloadtest.Ours(download.Torrent{Hash: hash('s'), Name: "Shared", ContentPath: savePath + "/Shared"}),
	)
	var logs bytes.Buffer
	e.d.Log = slog.New(slog.NewTextHandler(&logs, nil))
	id := e.request(t, 1, hash('a'), hash('b'), hash('d'), hash('s'))
	other := e.request(t, 2, hash('s'))
	_ = other
	grabs, _ := e.st.Grabs(ctx, id)
	for i := range grabs {
		switch grabs[i].InfoHash {
		case hash('a'):
			grabs[i].State, grabs[i].Note = store.GrabReplaced, "sostituito a mano da un torrent adottato: Current"
		case hash('d'):
			grabs[i].State = store.GrabMissing
		default:
			continue
		}
		e.st.UpdateGrab(ctx, grabs[i])
	}

	plan, err := e.d.Plan(ctx, id, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	a := planFor(t, plan, hash('a'))
	if !a.Gone || a.Remove || a.Note != "sostituito a mano e già tolto" {
		t.Errorf("replaced and gone: %+v", a)
	}
	d := planFor(t, plan, hash('d'))
	if !d.Gone || d.Remove || d.Note != "non è più fra i download" {
		t.Errorf("missing: %+v", d)
	}
	if s := planFor(t, plan, hash('s')); s.Gone || s.Remove || !strings.Contains(s.Note, "serve anche alla richiesta") {
		t.Errorf("shared: %+v, it really stays", s)
	}
	if b := planFor(t, plan, hash('b')); b.Gone || !b.Remove {
		t.Errorf("current: %+v", b)
	}

	if _, err := e.d.Execute(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logs.String(), "torrents=1 ") {
		t.Errorf("log = %s, want torrents=1 (only the current one was removed)", logs.String())
	}
}

// A series with two imported seasons (one with a single episode) and a file
// the app did not create: the folders without it go, the others stay and the
// plan says what keeps them.
func TestDeleteSeriesPrunesFoldersUpToTVDir(t *testing.T) {
	t.Parallel()
	e := newDeleteEnv(t)
	ctx := context.Background()
	r, _, err := e.st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 67070, Title: "Fleabag"}, []store.Item{{Season: 1}, {Season: 2}})
	if err != nil {
		t.Fatal(err)
	}
	tv := filepath.Join(t.TempDir(), "series-test")
	e.d.TVDir = tv
	show := filepath.Join(tv, "Fleabag (2016) [tmdbid-67070]")
	var files []string
	for _, rel := range []string{"Season 01/Fleabag - S01E01.mkv", "Season 01/Fleabag - S01E02.mkv", "Season 02/Fleabag - S02E01.mkv"} {
		p := filepath.Join(show, rel)
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte("x"), 0o644)
		files = append(files, p)
		if err := e.st.AddImport(ctx, store.Import{RequestID: r.ID, Source: "/dl/x", Dest: p, Method: "hardlink"}); err != nil {
			t.Fatal(err)
		}
	}
	run := func(id int64) (DeletePlan, DeleteOutcome) {
		plan, err := e.d.Plan(ctx, id, DeleteAll)
		if err != nil {
			t.Fatal(err)
		}
		out, err := e.d.Execute(ctx, plan)
		if err != nil {
			t.Fatal(err)
		}
		return plan, out
	}

	// Foreign file in the series folder: it and its folder stay, the seasons go.
	stray := filepath.Join(show, "tvshow.nfo")
	os.WriteFile(stray, []byte("x"), 0o644)
	plan, out := run(r.ID)
	if len(plan.Leftovers) != 1 || plan.Leftovers[0].Dir != show || strings.Join(plan.Leftovers[0].Names, ",") != "tvshow.nfo" {
		t.Errorf("plan leftovers = %+v", plan.Leftovers)
	}
	if len(out.Leftovers) != 1 || out.Leftovers[0].Dir != show {
		t.Errorf("outcome leftovers = %+v", out.Leftovers)
	}
	if !exists(stray) || !exists(tv) {
		t.Error("the foreign file or TV_DIR was removed")
	}
	for _, rel := range []string{"Season 01", "Season 02"} {
		if exists(filepath.Join(show, rel)) {
			t.Errorf("%s still there", rel)
		}
	}

	// Without foreign files the whole show folder goes, TV_DIR stays.
	r2, _, err := e.st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 67071, Title: "Fleabag bis"}, []store.Item{{Season: 1}})
	if err != nil {
		t.Fatal(err)
	}
	os.Remove(stray)
	p := filepath.Join(show, "Season 01", "x.mkv")
	os.MkdirAll(filepath.Dir(p), 0o755)
	os.WriteFile(p, []byte("x"), 0o644)
	if err := e.st.AddImport(ctx, store.Import{RequestID: r2.ID, Source: "/dl/x", Dest: p, Method: "hardlink"}); err != nil {
		t.Fatal(err)
	}
	plan, out = run(r2.ID)
	if len(plan.Leftovers) != 0 || len(out.Leftovers) != 0 {
		t.Errorf("leftovers = %+v / %+v, want none", plan.Leftovers, out.Leftovers)
	}
	if exists(show) || !exists(tv) {
		t.Errorf("show folder exists = %v, TV_DIR exists = %v", exists(show), exists(tv))
	}
}

// A torrent without metadata has no path: nothing to delete, and the plan
// does not print an empty path.
func TestDeleteTorrentWithoutContentPath(t *testing.T) {
	t.Parallel()
	e := newDeleteEnv(t, downloadtest.Ours(download.Torrent{Hash: hash('a'), Name: "Magnet", State: download.StateMeta}))
	id := e.request(t, 1, hash('a'))
	ctx := context.Background()
	plan, err := e.d.Plan(ctx, id, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	tp := planFor(t, plan, hash('a'))
	if !tp.Remove || tp.DeleteFiles || tp.Note != "il torrent non ha ancora ricevuto i metadati: non c'è nessun file da togliere" {
		t.Errorf("plan = %+v", tp)
	}
	if _, err := e.d.Execute(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if len(e.qbt.deletes) != 1 || e.qbt.deletes[0] != hash('a')+" false" {
		t.Errorf("deletes = %v, want the torrent removed without files", e.qbt.deletes)
	}
}

// System junk next to our files goes with the folders, inside the library
// only; the plan lists it first.
func TestDeleteRemovesSystemJunkWithFolders(t *testing.T) {
	t.Parallel()
	e := newDeleteEnv(t)
	ctx := context.Background()
	r, _, err := e.st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 67070, Title: "Fleabag"}, []store.Item{{Season: 1}})
	if err != nil {
		t.Fatal(err)
	}
	tv := filepath.Join(t.TempDir(), "series-test")
	e.d.TVDir = tv
	show := filepath.Join(tv, "Fleabag (2016) [tmdbid-67070]")
	ep := filepath.Join(show, "Season 01", "Fleabag - S01E01.mkv")
	os.MkdirAll(filepath.Dir(ep), 0o755)
	os.WriteFile(ep, []byte("x"), 0o644)
	junk := []string{filepath.Join(show, ".DS_Store"), filepath.Join(show, "Season 01", "._Fleabag - S01E01.mkv"), filepath.Join(show, "Season 01", "Thumbs.db")}
	for _, p := range junk {
		os.WriteFile(p, []byte("x"), 0o644)
	}
	if err := e.st.AddImport(ctx, store.Import{RequestID: r.ID, Source: "/dl/x", Dest: ep, Method: "hardlink"}); err != nil {
		t.Fatal(err)
	}
	plan, err := e.d.Plan(ctx, r.ID, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Junk) != 3 || len(plan.Leftovers) != 0 {
		t.Errorf("plan junk = %v, leftovers = %+v", plan.Junk, plan.Leftovers)
	}
	for _, p := range junk {
		if !exists(p) {
			t.Fatalf("Plan removed %s", p)
		}
	}
	out, err := e.d.Execute(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Junk) != 3 || len(out.Leftovers) != 0 || exists(show) || !exists(tv) {
		t.Errorf("junk = %v, leftovers = %+v, show exists = %v, TV_DIR exists = %v", out.Junk, out.Leftovers, exists(show), exists(tv))
	}
}

// failedRows says which files and torrents of a delete failed, and why.
func failedRows(res DeleteOutcome) string {
	var b strings.Builder
	for _, o := range res.Library {
		if o.Err != nil {
			fmt.Fprintf(&b, "; library %s: %v", o.Path, o.Err)
		}
	}
	for _, o := range res.Torrents {
		if o.Err != nil {
			fmt.Fprintf(&b, "; torrent %s: %v", o.Hash, o.Err)
		}
	}
	return b.String()
}
