package library

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Remove deletes a file the app placed in the library. It refuses anything
// outside root and anything that is not a regular file; a file already gone
// is fine. With a hardlink only this name goes: the space is freed once the
// download is removed too.
func Remove(root, path string) error {
	if !Inside(root, path) {
		return fmt.Errorf("%q is outside the library folder %q", path, root)
	}
	fi, err := os.Lstat(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return nil
	case err != nil:
		return fmt.Errorf("remove library file: %w", err)
	case !fi.Mode().IsRegular():
		return fmt.Errorf("%q is not a regular file", path)
	}
	if err := os.Remove(path); err != nil {
		return fmt.Errorf("remove library file: %w", err)
	}
	return nil
}

// PruneDirs removes dir and its parents while they are empty, stopping at
// root (never removed). A folder with anything left in it, even files of
// the media server, stays.
func PruneDirs(root, dir string) {
	for Inside(root, dir) {
		if err := os.Remove(dir); err != nil {
			return
		}
		dir = filepath.Dir(dir)
	}
}

// Leftover is a library folder that cannot be pruned because of files the
// app did not put there (subtitles, an nfo...).
type Leftover struct {
	Dir   string
	Names []string // everything that stays in Dir, sorted (system junk included)
}

// IsJunk says whether a file name is operating-system litter that goes away
// with its folder: .DS_Store, AppleDouble files (._*), Thumbs.db, desktop.ini.
// Nothing else is ever treated as junk.
func IsJunk(name string) bool {
	switch name {
	case ".DS_Store", "Thumbs.db", "desktop.ini":
		return true
	}
	return strings.HasPrefix(name, "._")
}

// folders is what Leftovers and Junk work out about the folders above the
// files in removing.
type folders struct {
	root     string
	gone     map[string]bool
	cands    map[string]bool
	prunable map[string]bool
}

// analyze walks up from each file to root (excluded). A folder is prunable
// when everything in it is a removed file, system junk or a prunable folder.
// It works before the removal (files still there) and after it.
func analyze(root string, removing []string) *folders {
	f := &folders{root: root, gone: map[string]bool{}, cands: map[string]bool{}, prunable: map[string]bool{}}
	for _, p := range removing {
		f.gone[filepath.Clean(p)] = true
		for dir := filepath.Dir(filepath.Clean(p)); Inside(root, dir); dir = filepath.Dir(dir) {
			f.cands[dir] = true
		}
	}
	seen := map[string]bool{}
	var check func(dir string) bool
	check = func(dir string) bool {
		if seen[dir] {
			return f.prunable[dir]
		}
		seen[dir] = true // a cycle (never expected) counts as not prunable
		entries, err := os.ReadDir(dir)
		if err != nil {
			f.prunable[dir] = errors.Is(err, os.ErrNotExist) // already gone: nothing keeps it
			return f.prunable[dir]
		}
		ok := true
		for _, e := range entries {
			p := filepath.Join(dir, e.Name())
			switch {
			case f.gone[p]:
			case e.Type().IsRegular() && IsJunk(e.Name()):
			case e.Type().IsDir() && f.cands[p] && check(p):
			default:
				ok = false
			}
		}
		f.prunable[dir] = ok
		return ok
	}
	for dir := range f.cands {
		check(dir)
	}
	return f
}

// Leftovers tells which folders above the files in removing would stay, and
// everything that is in them. System junk in a folder that stays is listed
// like the rest and not removed.
func Leftovers(root string, removing []string) []Leftover {
	f := analyze(root, removing)
	var out []Leftover
	for dir := range f.cands {
		if f.prunable[dir] {
			continue
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		l := Leftover{Dir: dir}
		for _, e := range entries {
			p := filepath.Join(dir, e.Name())
			if f.gone[p] || (e.Type().IsDir() && f.cands[p]) {
				continue // removed, or a folder pruned with its parent or reported on its own
			}
			l.Names = append(l.Names, e.Name())
		}
		if len(l.Names) > 0 {
			sort.Strings(l.Names)
			out = append(out, l)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Dir < out[j].Dir })
	return out
}

// Junk lists the system junk files that go with the folders that will be
// pruned (never one in a folder that stays).
func Junk(root string, removing []string) []string {
	f := analyze(root, removing)
	var out []string
	for dir := range f.cands {
		if !f.prunable[dir] {
			continue
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.Type().IsRegular() && IsJunk(e.Name()) {
				out = append(out, filepath.Join(dir, e.Name()))
			}
		}
	}
	sort.Strings(out)
	return out
}
