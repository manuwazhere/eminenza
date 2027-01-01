package library

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
)

// The swap of library files (D36). Place never overwrites a file: an
// existing different file is ErrExists. Swap is the single exception, and
// only inside a journalled swap: it renames a hidden temporary file (made by
// PlaceTemp, named by TempName) onto a dest that holds one of the old files
// the swap replaces, which the caller passes in allowed. Nothing else in this
// package replaces a file.

var (
	// ErrTempMissing: Swap found no temporary file. The swap may already be
	// done: the caller compares the dest with the journal by FileID.
	ErrTempMissing = errors.New("the temporary file is missing")
	// ErrFileIDUnknown: this system gives no device and inode.
	ErrFileIDUnknown = errors.New("device and inode are not available on this system")
)

// TempName gives the hidden temporary path of dest in swap swapID, file n:
// ".<name>.eminenza-<swapid>-<n><ext>" in the same folder, so that the rename
// onto dest is atomic. Naming.Path never gives a name that starts with a dot
// (tidy strips them), so no library file has this name.
func TempName(dest string, swapID int64, n int) string {
	base := filepath.Base(dest)
	e := filepath.Ext(base)
	return filepath.Join(filepath.Dir(dest), fmt.Sprintf(".%s.eminenza-%d-%d%s", strings.TrimSuffix(base, e), swapID, n, e))
}

// PlaceTemp puts source at temp, inside root: a hardlink, or a copy (written
// as temp+".partial" and published) when the hardlink fails as in Place.
// method is "hardlink" or "copy". A file already at temp is ErrExists, or
// "existing" when it is the same file as source. It never touches a dest.
func (im *Importer) PlaceTemp(root, source, temp string) (method string, err error) {
	if !Inside(root, temp) {
		return "", fmt.Errorf("temporary file %q outside the library folder %q", temp, root)
	}
	src, err := os.Stat(source)
	if err != nil {
		return "", fmt.Errorf("read downloaded file: %w", err)
	}
	if dst, err := os.Lstat(temp); err == nil {
		if os.SameFile(src, dst) {
			return "existing", nil
		}
		return "", fmt.Errorf("%s: %w", temp, ErrExists)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("check temporary file: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(temp), 0o755); err != nil {
		return "", fmt.Errorf("create library folder: %w", err)
	}
	link := im.Link
	if link == nil {
		link = os.Link
	}
	err = link(source, temp)
	if err == nil {
		return "hardlink", nil
	}
	reason := fallbackReason(err)
	if reason == "" {
		return "", fmt.Errorf("hardlink: %w", err)
	}
	log := im.Log
	if log == nil {
		log = slog.Default()
	}
	log.Warn("hardlink failed, copying instead", "reason", reason, "err", err, "source", source, "dest", temp)
	if err := copyFile(source, temp, link, log); err != nil {
		return "", err
	}
	return "copy", nil
}

// Swap renames the temporary file onto dest. Unlike Place it may replace an
// existing dest, but only a regular file that is one of allowed (the old
// files of the journalled swap); any other existing dest is ErrExists and
// stays untouched, and so does one that is not a regular file. temp and dest
// must be inside root and in the same folder. When temp is missing the
// result is ErrTempMissing (nothing is changed). When dest already is the
// same file as temp (a hardlink of the same source) temp is just removed.
func Swap(root, temp, dest string, allowed []string) error {
	if !Inside(root, temp) || !Inside(root, dest) {
		return fmt.Errorf("swap %q onto %q: outside the library folder %q", temp, dest, root)
	}
	if filepath.Clean(temp) == filepath.Clean(dest) || filepath.Dir(temp) != filepath.Dir(dest) {
		return fmt.Errorf("swap %q onto %q: not in the same folder", temp, dest)
	}
	tst, err := os.Lstat(temp)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s: %w", temp, ErrTempMissing)
	}
	if err != nil {
		return fmt.Errorf("check temporary file: %w", err)
	}
	if !tst.Mode().IsRegular() {
		return fmt.Errorf("%s: not a regular file", temp)
	}
	dst, err := os.Lstat(dest)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return fmt.Errorf("check destination: %w", err)
	case !dst.Mode().IsRegular():
		return fmt.Errorf("%s: not a regular file: %w", dest, ErrExists)
	case os.SameFile(tst, dst):
		// rename would do nothing and leave temp behind.
		if err := os.Remove(temp); err != nil {
			return fmt.Errorf("remove temporary file: %w", err)
		}
		return nil
	default:
		ok := false
		for _, a := range allowed {
			ok = ok || filepath.Clean(a) == filepath.Clean(dest)
		}
		if !ok {
			return fmt.Errorf("%s: %w", dest, ErrExists)
		}
	}
	if err := os.Rename(temp, dest); err != nil {
		return fmt.Errorf("swap %s: %w", dest, err)
	}
	return nil
}

// RemoveTemp removes the temporary file and its ".partial" (a missing file
// is fine). Only inside root.
func RemoveTemp(root, temp string) error {
	if !Inside(root, temp) {
		return fmt.Errorf("temporary file %q outside the library folder %q", temp, root)
	}
	for _, p := range []string{temp, temp + ".partial"} {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("remove temporary file: %w", err)
		}
	}
	return nil
}

// SameFileID reports whether the file at path has the given device and
// inode. A missing file is false with an error that is fs.ErrNotExist. A
// copy has another inode than its source: files are compared by this, never
// by name.
func SameFileID(path string, dev, ino uint64) (bool, error) {
	d, i, err := FileID(path)
	if err != nil {
		return false, err
	}
	return d == dev && i == ino, nil
}
