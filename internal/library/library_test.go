package library

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
)

func naming(t *testing.T) Naming {
	t.Helper()
	n, err := ParseNaming("", "")
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestDefaultNames(t *testing.T) {
	n := naming(t)
	for _, c := range []struct {
		m    Media
		want string
	}{
		{Media{Title: "Il nome della rosa", Year: 1986, TMDBID: 192}, "Il nome della rosa (1986) [tmdbid-192]/Il nome della rosa (1986)"},
		{Media{Title: "Chernobyl", Year: 2019, TMDBID: 87108, Season: 1, Episodes: []int{5}},
			"Chernobyl (2019) [tmdbid-87108]/Season 01/Chernobyl (2019) - S01E05"},
		{Media{Title: "Il Gattopardo", Year: 2025, TMDBID: 1, Season: 1, Episodes: []int{1, 2}},
			"Il Gattopardo (2025) [tmdbid-1]/Season 01/Il Gattopardo (2025) - S01E01-E02"},
		// Characters not allowed on Windows and Samba.
		{Media{Title: `Mission: Impossible? "Dead*Reckoning" <1/2> | \`, Year: 2023, TMDBID: 2},
			"Mission - Impossible DeadReckoning 1-2 - (2023) [tmdbid-2]/Mission - Impossible DeadReckoning 1-2 - (2023)"},
		// A title ending with a dot, and one with no year.
		{Media{Title: "Gli anni più belli...", TMDBID: 3}, "Gli anni più belli... [tmdbid-3]/Gli anni più belli"},
		{Media{Title: "...e tutti a casa.", Year: 1960, TMDBID: 4}, "e tutti a casa. (1960) [tmdbid-4]/e tutti a casa. (1960)"},
	} {
		got, err := n.Path(c.m)
		if err != nil || got != c.want {
			t.Errorf("Path(%q) = %q, %v\n                want %q", c.m.Title, got, err, c.want)
		}
		for _, part := range strings.Split(got, "/") {
			if strings.HasSuffix(part, ".") || strings.HasPrefix(part, ".") || strings.ContainsAny(part, `:?*"<>|\`) {
				t.Errorf("Path(%q): bad part %q", c.m.Title, part)
			}
		}
	}
}

func TestCustomAndInvalidFormats(t *testing.T) {
	n, err := ParseNaming("{title} [{quality}]/{title}", "{title}/S{season}/{title} {season}x{episode:00}")
	if err != nil {
		t.Fatal(err)
	}
	got, _ := n.Path(Media{Title: "Rosa", Quality: "Bluray-1080p"})
	if got != "Rosa [Bluray-1080p]/Rosa" {
		t.Errorf("movie = %q", got)
	}
	got, _ = n.Path(Media{Title: "Serie", Season: 2, Episodes: []int{3}})
	if got != "Serie/S2/Serie 2x03" {
		t.Errorf("episode = %q", got)
	}
	for _, c := range [][2]string{
		{"{title}/{nome}", ""},
		{"{title} {season}", ""},
		{"/{title}", ""},
		{"{title}/", ""},
		{"{title} {year", ""},
		{"", "{title}/S{season}"}, // no {episode}
	} {
		if _, err := ParseNaming(c[0], c[1]); err == nil {
			t.Errorf("ParseNaming(%q, %q) accepted", c[0], c[1])
		}
	}
}

// write creates the files of a fake download and returns them.
func write(t *testing.T, dir string, sizes map[string]int) []File {
	t.Helper()
	var out []File
	for name, size := range sizes {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(strings.Repeat("x", size)), 0o644); err != nil {
			t.Fatal(err)
		}
		out = append(out, File{Path: p, Size: int64(size)})
	}
	return out
}

func importer(t *testing.T) (*Importer, string) {
	t.Helper()
	root := t.TempDir()
	return &Importer{MoviesDir: filepath.Join(root, "movies"), TVDir: filepath.Join(root, "series"), Naming: naming(t)}, root
}

func dests(items []Item) map[string]string {
	out := map[string]string{}
	for _, it := range items {
		out[filepath.Base(it.Source)] = it.Dest
	}
	return out
}

func TestPlanMovie(t *testing.T) {
	im, root := importer(t)
	files := write(t, filepath.Join(root, "downloads"), map[string]int{
		"Rosa/Il.Nome.Della.Rosa.1986.1080p.mkv": 900,
		"Rosa/Sample/rosa-sample.mkv":            50,
		"Rosa/rosa.sample.mkv":                   60,
		"Rosa/Extras/Intervista.mkv":             300,
		"Rosa/Il.Nome.Della.Rosa.1986.nfo":       1,
		"Rosa/Subs/Il.Nome.Della.Rosa.ITA.srt":   2,
		"Rosa/Subs/English.forced.srt":           2,
		"Rosa/Subs/other.srt":                    2,
		"Rosa/Il.Nome.Della.Rosa.1986.1080p.r00": 5,
		"Rosa/Screens/Il.Nome.Della.Rosa.jpg":    3,
	})
	items, err := im.PlanMovie(Media{Title: "Il nome della rosa", Year: 1986, TMDBID: 192}, files)
	if err != nil {
		t.Fatal(err)
	}
	base := filepath.Join(im.MoviesDir, "Il nome della rosa (1986) [tmdbid-192]", "Il nome della rosa (1986)")
	want := map[string]string{
		"Il.Nome.Della.Rosa.1986.1080p.mkv": base + ".mkv",
		"Il.Nome.Della.Rosa.ITA.srt":        base + ".it.srt",
		"English.forced.srt":                base + ".en.forced.srt",
		"other.srt":                         base + ".srt",
	}
	got := dests(items)
	if len(got) != len(want) {
		t.Errorf("planned %v", got)
	}
	for src, dst := range want {
		if got[src] != dst {
			t.Errorf("%s → %q, want %q", src, got[src], dst)
		}
	}
}

func TestPlanMovieNoVideo(t *testing.T) {
	im, root := importer(t)
	files := write(t, root, map[string]int{"Rosa/rosa.rar": 10, "Rosa/rosa.nfo": 1, "Rosa/sample.mkv": 5})
	if _, err := im.PlanMovie(Media{Title: "Rosa"}, files); err == nil || !strings.Contains(err.Error(), "solo archivi") {
		t.Errorf("err = %v", err)
	}
	im.MoviesDir = ""
	if _, err := im.PlanMovie(Media{Title: "Rosa"}, files); err == nil || !strings.Contains(err.Error(), "MOVIES_DIR non impostata") {
		t.Errorf("err = %v", err)
	}
}

func TestPlanSeasonPack(t *testing.T) {
	im, root := importer(t)
	files := write(t, filepath.Join(root, "downloads"), map[string]int{
		"Chernobyl.S01.2160p/Chernobyl.S01E01.2160p.mkv":    100,
		"Chernobyl.S01.2160p/Chernobyl.S01E02.2160p.mkv":    100,
		"Chernobyl.S01.2160p/Chernobyl.S01E03E04.2160p.mkv": 200,
		"Chernobyl.S01.2160p/Chernobyl.S01E05.2160p.mkv":    100,
		"Chernobyl.S01.2160p/Chernobyl.S01E05.ita.srt":      1,
		"Chernobyl.S01.2160p/Chernobyl.S01E01.sample.mkv":   5,
		"Chernobyl.S01.2160p/Featurette.mkv":                30,
	})
	items, err := im.PlanEpisodes(Media{Title: "Chernobyl", Year: 2019, TMDBID: 87108, Season: 1}, nil, files)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(im.TVDir, "Chernobyl (2019) [tmdbid-87108]", "Season 01")
	want := map[string]string{
		"Chernobyl.S01E01.2160p.mkv":    filepath.Join(dir, "Chernobyl (2019) - S01E01.mkv"),
		"Chernobyl.S01E02.2160p.mkv":    filepath.Join(dir, "Chernobyl (2019) - S01E02.mkv"),
		"Chernobyl.S01E03E04.2160p.mkv": filepath.Join(dir, "Chernobyl (2019) - S01E03-E04.mkv"),
		"Chernobyl.S01E05.2160p.mkv":    filepath.Join(dir, "Chernobyl (2019) - S01E05.mkv"),
		"Chernobyl.S01E05.ita.srt":      filepath.Join(dir, "Chernobyl (2019) - S01E05.it.srt"),
	}
	got := dests(items)
	if len(got) != len(want) {
		t.Errorf("planned %v", got)
	}
	for src, dst := range want {
		if got[src] != dst {
			t.Errorf("%s → %q, want %q", src, got[src], dst)
		}
	}
}

func TestPlanEpisodes(t *testing.T) {
	im, root := importer(t)
	m := Media{Title: "Serie", Year: 2024, TMDBID: 7, Season: 2}

	// One video without an episode in its name: the release's episode.
	files := write(t, filepath.Join(root, "a"), map[string]int{"Serie.S02E03/video.mkv": 10, "Serie.S02E03/video.srt": 1})
	items, err := im.PlanEpisodes(m, []int{3}, files)
	if err != nil || len(items) != 2 || !strings.HasSuffix(items[0].Dest, "Serie (2024) - S02E03.mkv") || !strings.HasSuffix(items[1].Dest, "Serie (2024) - S02E03.srt") {
		t.Errorf("items = %+v, %v", items, err)
	}

	// Two videos for one episode: nothing is guessed.
	files = write(t, filepath.Join(root, "b"), map[string]int{"p/Serie.S02E01.720p.mkv": 10, "p/Serie.S02E01.1080p.mkv": 20})
	if _, err := im.PlanEpisodes(m, nil, files); err == nil || !strings.Contains(err.Error(), "episodio 1 in due file") {
		t.Errorf("err = %v", err)
	}

	// A pack whose names give no episode.
	files = write(t, filepath.Join(root, "c"), map[string]int{"p/uno.mkv": 10, "p/due.mkv": 10})
	if _, err := im.PlanEpisodes(m, nil, files); err == nil {
		t.Error("pack without episode numbers imported")
	}

	// Episodes of another season are left out.
	files = write(t, filepath.Join(root, "d"), map[string]int{"p/Serie.S02E01.mkv": 10, "p/Serie.S03E01.mkv": 10})
	items, err = im.PlanEpisodes(m, nil, files)
	if err != nil || len(items) != 1 || !strings.HasSuffix(items[0].Source, "S02E01.mkv") {
		t.Errorf("items = %+v, %v", items, err)
	}
}

func TestPlaceHardlink(t *testing.T) {
	im, root := importer(t)
	files := write(t, filepath.Join(root, "downloads"), map[string]int{"Rosa/rosa.1986.mkv": 100})
	items, _ := im.PlanMovie(Media{Title: "Il nome della rosa", Year: 1986, TMDBID: 192}, files)
	method, err := im.Place(t.Context(), items[0])
	if err != nil || method != "hardlink" {
		t.Fatalf("Place = %q, %v", method, err)
	}
	src, _ := os.Stat(items[0].Source)
	dst, _ := os.Stat(items[0].Dest)
	if !os.SameFile(src, dst) {
		t.Error("destination is not a hardlink of the download")
	}
	// Again: the same file is there already.
	if method, err := im.Place(t.Context(), items[0]); err != nil || method != "existing" {
		t.Errorf("second Place = %q, %v", method, err)
	}
}

func TestPlaceCopyOnLinkError(t *testing.T) {
	for _, tc := range []struct {
		errno syscall.Errno
		name  string
	}{{syscall.EXDEV, "EXDEV"}, {syscall.EPERM, "EPERM"}, {syscall.EACCES, "EACCES"}} {
		t.Run(tc.name, func(t *testing.T) {
			im, root := importer(t)
			var logs bytes.Buffer
			im.Log = slog.New(slog.NewTextHandler(&logs, nil))
			var calls int
			im.Link = func(oldname, newname string) error {
				calls++
				return &os.LinkError{Op: "link", Old: oldname, New: newname, Err: tc.errno}
			}
			files := write(t, filepath.Join(root, "downloads"), map[string]int{"Rosa/rosa.1986.mkv": 4096})
			items, _ := im.PlanMovie(Media{Title: "Rosa", Year: 1986, TMDBID: 192}, files)
			method, err := im.Place(t.Context(), items[0])
			// The second call publishes the copy; refused here as well (a
			// filesystem with no hardlinks), it is renamed instead.
			if err != nil || method != "copy" || calls != 2 {
				t.Fatalf("Place = %q, %v (link calls %d)", method, err, calls)
			}
			data, err := os.ReadFile(items[0].Dest)
			if err != nil || len(data) != 4096 {
				t.Errorf("copy has %d bytes, %v", len(data), err)
			}
			src, _ := os.Stat(items[0].Source)
			dst, _ := os.Stat(items[0].Dest)
			if os.SameFile(src, dst) {
				t.Error("copy is the same file")
			}
			if _, err := os.Stat(items[0].Dest + ".partial"); !errors.Is(err, os.ErrNotExist) {
				t.Error(".partial file left behind")
			}
			if !strings.Contains(logs.String(), "hardlink failed, copying instead") || !strings.Contains(logs.String(), "reason="+tc.name) {
				t.Errorf("log does not name the cause:\n%s", logs.String())
			}
		})
	}
}

// A file that appears at the destination while the copy runs (it can last
// minutes for a big file) is never overwritten: the copy is published with a
// link, which fails when the name is taken, and the partial file goes.
func TestPlaceCopyNeverOverwritesAFileThatAppeared(t *testing.T) {
	im, root := importer(t)
	files := write(t, filepath.Join(root, "downloads"), map[string]int{"Rosa/rosa.1986.mkv": 4096})
	items, _ := im.PlanMovie(Media{Title: "Rosa", Year: 1986, TMDBID: 192}, files)
	im.Link = func(oldname, newname string) error {
		if oldname == items[0].Source {
			// After the check that the destination is free: someone puts a
			// file there, and the hardlink fails across filesystems.
			if err := os.WriteFile(newname, []byte("someone else's"), 0o644); err != nil {
				t.Fatal(err)
			}
			return &os.LinkError{Op: "link", Old: oldname, New: newname, Err: syscall.EXDEV}
		}
		return os.Link(oldname, newname)
	}
	if _, err := im.Place(t.Context(), items[0]); !errors.Is(err, ErrExists) {
		t.Errorf("Place err = %v, want ErrExists", err)
	}
	if data, _ := os.ReadFile(items[0].Dest); string(data) != "someone else's" {
		t.Errorf("the file that appeared was overwritten: %d bytes", len(data))
	}
	if _, err := os.Stat(items[0].Dest + ".partial"); !errors.Is(err, os.ErrNotExist) {
		t.Error(".partial file left behind")
	}
}

func TestPlaceOtherLinkErrorNotCopied(t *testing.T) {
	im, root := importer(t)
	im.Link = func(string, string) error { return syscall.ENOSPC }
	files := write(t, filepath.Join(root, "downloads"), map[string]int{"Rosa/rosa.mkv": 10})
	items, _ := im.PlanMovie(Media{Title: "Rosa", TMDBID: 1}, files)
	if _, err := im.Place(t.Context(), items[0]); err == nil {
		t.Error("Place succeeded")
	}
	if _, err := os.Stat(items[0].Dest); !errors.Is(err, os.ErrNotExist) {
		t.Error("file placed despite the error")
	}
}

func TestPlaceNeverOverwrites(t *testing.T) {
	im, root := importer(t)
	files := write(t, filepath.Join(root, "downloads"), map[string]int{"Rosa/rosa.mkv": 10})
	items, _ := im.PlanMovie(Media{Title: "Rosa", TMDBID: 1}, files)
	os.MkdirAll(filepath.Dir(items[0].Dest), 0o755)
	os.WriteFile(items[0].Dest, []byte("mine"), 0o644)
	if _, err := im.Place(t.Context(), items[0]); !errors.Is(err, ErrExists) {
		t.Errorf("err = %v, want ErrExists", err)
	}
	if data, _ := os.ReadFile(items[0].Dest); string(data) != "mine" {
		t.Error("existing file overwritten")
	}
}

// A copy whose import was interrupted before its row was written is its own file:
// the same bytes, and only those. Nothing is written, and a comparison under way
// stops with the service.
func TestPlaceFindsItsOwnCopy(t *testing.T) {
	im, root := importer(t)
	var logs bytes.Buffer
	im.Log = slog.New(slog.NewTextHandler(&logs, nil))
	big := strings.Repeat("0123456789abcdef", 3<<16) // 3 MiB: more than a read
	src, dst := filepath.Join(root, "downloads", "rosa.mkv"), filepath.Join(im.MoviesDir, "Rosa", "Rosa.mkv")
	os.MkdirAll(filepath.Dir(src), 0o755)
	os.MkdirAll(filepath.Dir(dst), 0o755)
	os.WriteFile(src, []byte(big), 0o644)
	it := Item{Source: src, Dest: dst}
	for _, c := range []struct {
		name, there string
		same        bool
	}{{"the copy", big, true}, {"last byte", big[:len(big)-1] + "x", false}, {"shorter", big[1:], false}, {"empty", "", false}} {
		os.WriteFile(dst, []byte(c.there), 0o644)
		method, err := im.Place(t.Context(), it)
		if c.same && (method != "existing" || err != nil) || !c.same && !errors.Is(err, ErrExists) {
			t.Errorf("%s: %q, %v", c.name, method, err)
		}
		if data, _ := os.ReadFile(dst); string(data) != c.there {
			t.Errorf("%s: the file there was written", c.name)
		}
	}
	if !strings.Contains(logs.String(), "level=INFO msg=\"comparison with the file at the destination ended\"") || !strings.Contains(logs.String(), "took=") {
		t.Errorf("log:\n%s", logs.String())
	}
	os.WriteFile(dst, []byte(big), 0o644)
	stopped, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := im.Place(stopped, it); !errors.Is(err, context.Canceled) || errors.Is(err, ErrExists) {
		t.Errorf("stopped: %v", err)
	}
	// Killed after the copy was published and before its first name went: only
	// that very file goes.
	os.WriteFile(dst+".partial", []byte("of someone"), 0o644)
	if _, err := im.Place(t.Context(), it); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dst + ".partial"); err != nil {
		t.Errorf("another file: %v", err)
	}
	os.Remove(dst + ".partial")
	os.Link(dst, dst+".partial")
	if _, err := im.Place(t.Context(), it); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dst + ".partial"); !errors.Is(err, os.ErrNotExist) {
		t.Error("the first name of the copy is still there")
	}
}

func TestPlaceOutsideLibraryRefused(t *testing.T) {
	im, root := importer(t)
	files := write(t, root, map[string]int{"rosa.mkv": 10})
	it := Item{Source: files[0].Path, Dest: filepath.Join(im.MoviesDir, "..", "elsewhere.mkv")}
	if _, err := im.Place(t.Context(), it); err == nil {
		t.Error("placed outside MOVIES_DIR")
	}
}

func TestRemoveAndPrune(t *testing.T) {
	root := t.TempDir()
	lib := filepath.Join(root, "series")
	season := filepath.Join(lib, "Serie (2024) [tmdbid-7]", "Season 01")
	files := write(t, season, map[string]int{"e1.mkv": 1, "e2.mkv": 1})
	other := write(t, root, map[string]int{"downloads/e1.mkv": 1})

	if err := Remove(lib, other[0].Path); err == nil {
		t.Error("removed a file outside the library")
	}
	if err := Remove(lib, filepath.Join(season, "..", "..", "..", "downloads", "e1.mkv")); err == nil {
		t.Error("removed a file outside the library through ..")
	}
	if err := Remove(lib, season); err == nil {
		t.Error("removed a folder")
	}
	if err := Remove(lib, files[0].Path); err != nil {
		t.Fatal(err)
	}
	if err := Remove(lib, files[0].Path); err != nil {
		t.Errorf("removing twice: %v", err)
	}

	// e2 still there: nothing pruned.
	PruneDirs(lib, season)
	if _, err := os.Stat(season); err != nil {
		t.Fatal("non-empty folder removed")
	}
	Remove(lib, files[1].Path)
	PruneDirs(lib, season)
	if _, err := os.Stat(filepath.Dir(season)); !errors.Is(err, os.ErrNotExist) {
		t.Error("empty show folder left")
	}
	if _, err := os.Stat(lib); err != nil {
		t.Error("library root removed")
	}
	if _, err := os.Stat(other[0].Path); err != nil {
		t.Error("download touched")
	}
}

// symlinkedDownloads mirrors the app container: the whole disk mounted once
// (root/media), with root/downloads a symlink to root/media/downloads, the
// path qBittorrent reports.
func symlinkedDownloads(t *testing.T) (root, link, real string) {
	t.Helper()
	root = t.TempDir()
	real = filepath.Join(root, "media", "downloads")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}
	link = filepath.Join(root, "downloads")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	return root, link, real
}

// Inside compares names, without resolving symlinks: a file reported under
// the symlinked folder is inside it.
func TestInsideSymlinkedFolder(t *testing.T) {
	_, link, _ := symlinkedDownloads(t)
	p := filepath.Join(link, "Film", "film.mkv")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !Inside(link, p) || !Inside(link, filepath.Dir(p)) {
		t.Errorf("%s not inside %s", p, link)
	}
	if Inside(link, filepath.Join(link, "..", "media", "movies", "x.mkv")) {
		t.Error("path escaping the symlinked folder accepted")
	}
}

// The hardlink goes through the symlink to the real file, on the same disk.
func TestPlaceHardlinkThroughSymlink(t *testing.T) {
	root, link, real := symlinkedDownloads(t)
	im := &Importer{MoviesDir: filepath.Join(root, "media", "movies"), TVDir: filepath.Join(root, "media", "series"), Naming: naming(t)}
	files := write(t, link, map[string]int{"Rosa/rosa.1986.mkv": 64})
	items, err := im.PlanMovie(Media{Title: "Rosa", Year: 1986, TMDBID: 192}, files)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(items[0].Source, link+string(filepath.Separator)) {
		t.Fatalf("source %s not under the symlink", items[0].Source)
	}
	method, err := im.Place(t.Context(), items[0])
	if err != nil || method != "hardlink" {
		t.Fatalf("Place = %q, %v", method, err)
	}
	src, err := os.Stat(filepath.Join(real, "Rosa", "rosa.1986.mkv"))
	if err != nil {
		t.Fatal(err)
	}
	dst, err := os.Lstat(items[0].Dest)
	if err != nil {
		t.Fatal(err)
	}
	if !dst.Mode().IsRegular() || !os.SameFile(src, dst) {
		t.Error("library file is not a hardlink of the real download")
	}
}

func TestLeftoversSeriesFolders(t *testing.T) {
	tv := t.TempDir()
	show := filepath.Join(tv, "Fleabag (2016) [tmdbid-67070]")
	s1 := filepath.Join(show, "Season 01")
	s2 := filepath.Join(show, "Season 02")
	var removing []string
	for _, p := range []string{
		filepath.Join(s1, "Fleabag - S01E01.mkv"),
		filepath.Join(s1, "Fleabag - S01E02.mkv"),
		filepath.Join(s2, "Fleabag - S02E01.mkv"), // a season with a single episode
	} {
		mustWrite(t, p)
		removing = append(removing, p)
	}

	// Only our files: everything is prunable, nothing is reported.
	if got := Leftovers(tv, removing); len(got) != 0 {
		t.Fatalf("Leftovers = %+v, want none", got)
	}

	// A file we did not create, in the series folder and in a season.
	mustWrite(t, filepath.Join(show, ".DS_Store"))
	mustWrite(t, filepath.Join(s2, "Fleabag - S02E01.it.srt"))
	want := []Leftover{
		{Dir: show, Names: []string{".DS_Store"}},
		{Dir: s2, Names: []string{"Fleabag - S02E01.it.srt"}},
	}
	if got := Leftovers(tv, removing); !reflect.DeepEqual(got, want) {
		t.Fatalf("Leftovers before = %+v, want %+v", got, want)
	}

	for _, p := range removing {
		if err := Remove(tv, p); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []string{s1, s2} {
		PruneDirs(tv, d)
	}
	if got := Leftovers(tv, removing); !reflect.DeepEqual(got, want) {
		t.Fatalf("Leftovers after = %+v, want %+v", got, want)
	}
	// Season 01 went; the series folder, Season 02 and the root stay.
	for _, p := range []string{s1} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s still there", p)
		}
	}
	for _, p := range []string{tv, show, s2, filepath.Join(show, ".DS_Store"), filepath.Join(s2, "Fleabag - S02E01.it.srt")} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s should stay: %v", p, err)
		}
	}
}

func mustWrite(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestIsJunk(t *testing.T) {
	for name, want := range map[string]bool{
		".DS_Store": true, "._Fleabag.mkv": true, "._": true, "Thumbs.db": true, "desktop.ini": true,
		"thumbs.db": false, "poster.jpg": false, "tvshow.nfo": false, ".hidden": false, "Fleabag._x": false,
	} {
		if IsJunk(name) != want {
			t.Errorf("IsJunk(%q) = %v, want %v", name, !want, want)
		}
	}
}

func TestJunkGoesWithItsFolderOnly(t *testing.T) {
	lib := t.TempDir()
	// Only junk next to the removed file: the folder is prunable, the junk is listed.
	a := filepath.Join(lib, "A (2000)")
	mustWrite(t, filepath.Join(a, "A.mkv"))
	mustWrite(t, filepath.Join(a, ".DS_Store"))
	mustWrite(t, filepath.Join(a, "._A.mkv"))
	mustWrite(t, filepath.Join(a, "Thumbs.db"))
	mustWrite(t, filepath.Join(a, "desktop.ini"))
	// Junk plus a foreign file: the folder stays and the junk is neither listed as removable nor removed.
	b := filepath.Join(lib, "B (2001)")
	mustWrite(t, filepath.Join(b, "B.mkv"))
	mustWrite(t, filepath.Join(b, ".DS_Store"))
	mustWrite(t, filepath.Join(b, "movie.nfo"))
	removing := []string{filepath.Join(a, "A.mkv"), filepath.Join(b, "B.mkv")}

	wantJunk := []string{filepath.Join(a, ".DS_Store"), filepath.Join(a, "._A.mkv"), filepath.Join(a, "Thumbs.db"), filepath.Join(a, "desktop.ini")}
	if got := Junk(lib, removing); !reflect.DeepEqual(got, wantJunk) {
		t.Fatalf("Junk = %v, want %v", got, wantJunk)
	}
	wantLeft := []Leftover{{Dir: b, Names: []string{".DS_Store", "movie.nfo"}}}
	if got := Leftovers(lib, removing); !reflect.DeepEqual(got, wantLeft) {
		t.Fatalf("Leftovers = %+v, want %+v", got, wantLeft)
	}

	// What the delete does with them.
	for _, p := range removing {
		if err := Remove(lib, p); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range Junk(lib, removing) {
		if err := Remove(lib, p); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []string{a, b} {
		PruneDirs(lib, d)
	}
	if _, err := os.Stat(a); !os.IsNotExist(err) {
		t.Error("folder with only junk is still there")
	}
	for _, p := range []string{lib, filepath.Join(b, ".DS_Store"), filepath.Join(b, "movie.nfo")} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s should stay: %v", p, err)
		}
	}
}

func TestJunkOutsideRootNotTouched(t *testing.T) {
	root := t.TempDir()
	other := t.TempDir()
	mustWrite(t, filepath.Join(other, "x.mkv"))
	mustWrite(t, filepath.Join(other, ".DS_Store"))
	if got := Junk(root, []string{filepath.Join(other, "x.mkv")}); len(got) != 0 {
		t.Errorf("Junk outside the root = %v", got)
	}
}
