package library

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// A hidden temporary name can never be a library name: Naming.Path strips
// leading dots from every part, whatever the title.
func TestNamingNeverGivesAHiddenName(t *testing.T) {
	n := naming(t)
	for _, title := range []string{".Rosa", "...Rosa", ". .", "..", ".hidden.eminenza-1-0"} {
		for _, m := range []Media{
			{Title: title, Year: 1986, TMDBID: 1},
			{Title: title, Year: 1986, TMDBID: 1, Season: 1, Episodes: []int{1}},
		} {
			p, err := n.Path(m)
			if err != nil {
				continue // refused is fine too
			}
			for _, part := range strings.Split(p, "/") {
				if strings.HasPrefix(part, ".") {
					t.Errorf("title %q gives %q: part %q is hidden", title, p, part)
				}
			}
		}
	}
}

func TestTempName(t *testing.T) {
	got := TempName("/lib/Rosa (1986)/Rosa (1986).it.srt", 12, 3)
	want := "/lib/Rosa (1986)/.Rosa (1986).it.eminenza-12-3.srt"
	if got != want {
		t.Errorf("TempName = %q, want %q", got, want)
	}
	if TempName("/lib/a.mkv", 1, 0) == TempName("/lib/a.mkv", 1, 1) || TempName("/lib/a.mkv", 1, 0) == TempName("/lib/a.mkv", 2, 0) {
		t.Error("names of different files or swaps collide")
	}
	if !strings.HasPrefix(filepath.Base(TempName("/lib/a.mkv", 1, 0)), ".") {
		t.Error("temporary name is not hidden")
	}
}

func swapSetup(t *testing.T) (im *Importer, root, src string) {
	t.Helper()
	im, base := importer(t)
	root = im.MoviesDir
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	files := write(t, filepath.Join(base, "downloads"), map[string]int{"new.mkv": 64})
	return im, root, files[0].Path
}

func put(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestPlaceTempHardlink(t *testing.T) {
	im, root, src := swapSetup(t)
	temp := TempName(filepath.Join(root, "Rosa", "Rosa.mkv"), 1, 0)
	method, err := im.PlaceTemp(root, src, temp)
	if err != nil || method != "hardlink" {
		t.Fatalf("PlaceTemp = %q, %v", method, err)
	}
	a, _ := os.Stat(src)
	b, err := os.Stat(temp)
	if err != nil || !os.SameFile(a, b) {
		t.Errorf("temp is not a hardlink: %v", err)
	}
	// Again: the same file is already there.
	if m, err := im.PlaceTemp(root, src, temp); err != nil || m != "existing" {
		t.Errorf("second PlaceTemp = %q, %v", m, err)
	}
	// Another file at temp is never replaced.
	other := TempName(filepath.Join(root, "Rosa", "Other.mkv"), 1, 1)
	put(t, other, "different")
	if _, err := im.PlaceTemp(root, src, other); !errors.Is(err, ErrExists) {
		t.Errorf("PlaceTemp over another file = %v, want ErrExists", err)
	}
	if data, _ := os.ReadFile(other); string(data) != "different" {
		t.Error("the file at temp was changed")
	}
}

func TestPlaceTempCopyFallbackLeavesNoPartial(t *testing.T) {
	for _, errno := range []syscall.Errno{syscall.EXDEV, syscall.EPERM, syscall.EACCES} {
		im, root, src := swapSetup(t)
		im.Link = func(oldname, newname string) error {
			return &os.LinkError{Op: "link", Old: oldname, New: newname, Err: errno}
		}
		temp := TempName(filepath.Join(root, "Rosa.mkv"), 1, 0)
		method, err := im.PlaceTemp(root, src, temp)
		if err != nil || method != "copy" {
			t.Fatalf("%v: PlaceTemp = %q, %v", errno, method, err)
		}
		a, _ := os.Stat(src)
		b, err := os.Stat(temp)
		if err != nil || os.SameFile(a, b) || b.Size() != 64 {
			t.Errorf("%v: copy is wrong: %v", errno, err)
		}
		if _, err := os.Stat(temp + ".partial"); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%v: .partial left: %v", errno, err)
		}
	}
}

func TestPlaceTempOutsideRoot(t *testing.T) {
	im, root, src := swapSetup(t)
	for _, temp := range []string{filepath.Join(filepath.Dir(root), ".x.eminenza-1-0.mkv"), root, "relative"} {
		if _, err := im.PlaceTemp(root, src, temp); err == nil {
			t.Errorf("PlaceTemp at %q worked", temp)
		}
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(root), ".x.eminenza-1-0.mkv")); err == nil {
		t.Error("a file was made outside the root")
	}
}

func TestSwapReplacesAnAllowedOldDest(t *testing.T) {
	_, root, _ := swapSetup(t)
	dest := filepath.Join(root, "Rosa", "Rosa.mkv")
	temp := TempName(dest, 1, 0)
	put(t, dest, "old")
	put(t, temp, "new")
	if err := Swap(root, temp, dest, []string{filepath.Join(root, "Other.mkv"), dest}); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(dest); string(data) != "new" {
		t.Errorf("dest = %q", data)
	}
	if _, err := os.Stat(temp); !errors.Is(err, fs.ErrNotExist) {
		t.Error("temp is still there")
	}
}

func TestSwapOntoAFreeDest(t *testing.T) {
	_, root, _ := swapSetup(t)
	dest := filepath.Join(root, "Rosa.mkv")
	temp := TempName(dest, 1, 0)
	put(t, temp, "new")
	if err := Swap(root, temp, dest, nil); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(dest); string(data) != "new" {
		t.Errorf("dest = %q", data)
	}
}

// The one exception to «a file is never overwritten» is limited to the old
// dests of the swap.
func TestSwapRefusesADestThatIsNotAllowed(t *testing.T) {
	_, root, _ := swapSetup(t)
	dest := filepath.Join(root, "Rosa.mkv")
	temp := TempName(dest, 1, 0)
	put(t, dest, "someone else's")
	put(t, temp, "new")
	for _, allowed := range [][]string{nil, {filepath.Join(root, "Altro.mkv")}} {
		err := Swap(root, temp, dest, allowed)
		if !errors.Is(err, ErrExists) {
			t.Errorf("Swap = %v, want ErrExists", err)
		}
	}
	if data, _ := os.ReadFile(dest); string(data) != "someone else's" {
		t.Errorf("dest was changed: %q", data)
	}
	if data, _ := os.ReadFile(temp); string(data) != "new" {
		t.Error("temp was touched")
	}
}

func TestSwapRefusesWhatIsNotARegularFile(t *testing.T) {
	_, root, _ := swapSetup(t)
	dest := filepath.Join(root, "Rosa.mkv")
	temp := TempName(dest, 1, 0)
	put(t, temp, "new")
	if err := os.MkdirAll(dest, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := Swap(root, temp, dest, []string{dest}); !errors.Is(err, ErrExists) {
		t.Errorf("Swap onto a folder = %v", err)
	}
	if err := os.Remove(dest); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(temp, dest); err != nil {
		t.Skip("no symlinks")
	}
	if err := Swap(root, temp, dest, []string{dest}); !errors.Is(err, ErrExists) {
		t.Errorf("Swap onto a symlink = %v", err)
	}
	if _, err := os.Stat(temp); err != nil {
		t.Error("temp was lost")
	}
}

func TestSwapOutsideRootOrFolder(t *testing.T) {
	_, root, _ := swapSetup(t)
	outside := filepath.Join(filepath.Dir(root), "elsewhere")
	put(t, filepath.Join(outside, "a.mkv"), "old")
	put(t, filepath.Join(outside, ".a.eminenza-1-0.mkv"), "new")
	if err := Swap(root, filepath.Join(outside, ".a.eminenza-1-0.mkv"), filepath.Join(outside, "a.mkv"), []string{filepath.Join(outside, "a.mkv")}); err == nil {
		t.Error("Swap outside the root worked")
	}
	if data, _ := os.ReadFile(filepath.Join(outside, "a.mkv")); string(data) != "old" {
		t.Error("a file outside the root was changed")
	}
	put(t, filepath.Join(root, "x", ".b.eminenza-1-0.mkv"), "new")
	put(t, filepath.Join(root, "y", "b.mkv"), "old")
	if err := Swap(root, filepath.Join(root, "x", ".b.eminenza-1-0.mkv"), filepath.Join(root, "y", "b.mkv"), []string{filepath.Join(root, "y", "b.mkv")}); err == nil {
		t.Error("Swap across folders worked")
	}
	if err := Swap(root, filepath.Join(root, "..", "t"), filepath.Join(root, "t"), nil); err == nil {
		t.Error("Swap with a path that climbs out worked")
	}
}

func TestSwapMissingTempIsDistinct(t *testing.T) {
	_, root, _ := swapSetup(t)
	dest := filepath.Join(root, "Rosa.mkv")
	put(t, dest, "already new")
	err := Swap(root, TempName(dest, 1, 0), dest, []string{dest})
	if !errors.Is(err, ErrTempMissing) {
		t.Errorf("Swap = %v, want ErrTempMissing", err)
	}
	if data, _ := os.ReadFile(dest); string(data) != "already new" {
		t.Error("dest changed")
	}
}

// The new file is a hardlink of the file the old dest links to (the same
// torrent again): rename would do nothing, so the temp goes away.
func TestSwapOldAndNewAreTheSameFile(t *testing.T) {
	im, root, src := swapSetup(t)
	dest := filepath.Join(root, "Rosa.mkv")
	if err := os.Link(src, dest); err != nil {
		t.Fatal(err)
	}
	temp := TempName(dest, 1, 0)
	if _, err := im.PlaceTemp(root, src, temp); err != nil {
		t.Fatal(err)
	}
	if err := Swap(root, temp, dest, []string{dest}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(temp); !errors.Is(err, fs.ErrNotExist) {
		t.Error("temp left behind")
	}
	if a, b := mustID(t, dest), mustID(t, src); a != b {
		t.Error("dest is not the file anymore")
	}
}

// Old and new dest are the same name with different content (the usual
// movie swap): after the swap the dest is the temp file, found by inode.
func TestSwapSameNameKeepsTheNewFileByInode(t *testing.T) {
	_, root, _ := swapSetup(t)
	dest := filepath.Join(root, "Rosa.mkv")
	temp := TempName(dest, 1, 0)
	put(t, dest, "old")
	put(t, temp, "new")
	dev, ino, err := FileID(temp)
	if err != nil {
		t.Fatal(err)
	}
	if ok, _ := SameFileID(dest, dev, ino); ok {
		t.Fatal("dest has the id of the temp before the swap")
	}
	if err := Swap(root, temp, dest, []string{dest}); err != nil {
		t.Fatal(err)
	}
	if ok, err := SameFileID(dest, dev, ino); err != nil || !ok {
		t.Errorf("SameFileID after the swap = %v, %v", ok, err)
	}
	if _, err := SameFileID(temp, dev, ino); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("SameFileID of a missing file = %v", err)
	}
	// Running Swap again: temp is gone, the dest is the new one.
	if err := Swap(root, temp, dest, []string{dest}); !errors.Is(err, ErrTempMissing) {
		t.Errorf("second Swap = %v", err)
	}
}

func mustID(t *testing.T, path string) [2]uint64 {
	t.Helper()
	d, i, err := FileID(path)
	if err != nil {
		t.Fatal(err)
	}
	return [2]uint64{d, i}
}

func TestRemoveTemp(t *testing.T) {
	_, root, _ := swapSetup(t)
	temp := TempName(filepath.Join(root, "Rosa.mkv"), 1, 0)
	put(t, temp, "a")
	put(t, temp+".partial", "b")
	if err := RemoveTemp(root, temp); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{temp, temp + ".partial"} {
		if _, err := os.Stat(p); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s left: %v", p, err)
		}
	}
	if err := RemoveTemp(root, temp); err != nil {
		t.Errorf("RemoveTemp of nothing = %v", err)
	}
	outside := filepath.Join(filepath.Dir(root), "x.mkv")
	put(t, outside, "keep")
	if err := RemoveTemp(root, outside); err == nil {
		t.Error("RemoveTemp outside the root worked")
	}
	if _, err := os.Stat(outside); err != nil {
		t.Error("a file outside the root was removed")
	}
}
