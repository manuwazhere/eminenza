package embedded

import (
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"

	"github.com/manuwazhere/eminenza/internal/download"
)

// validPaths reports whether every file of a torrent stays in its own
// folder under DOWNLOAD_DIR, with the name as the library and the engine
// read it. The library joins the name and the path of a file as they come
// (File.Path), the storage writes wherever the result stays under
// DOWNLOAD_DIR, and a removal cleans the path (filepath.Join): with a
// component "..", "X/../Y/f" writes, and on a removal deletes, the file of
// the folder Y; with no name (NoName) the storage writes in DOWNLOAD_DIR
// itself and a removal looks in DOWNLOAD_DIR/-. So a torrent is refused
// for a name or a component of a path empty, ".", ".." or with a "/" or a
// NUL, in every form the metadata give (Name and NameUtf8, Path and
// PathUtf8 of every v1 file, the v2 file tree), and for no name at all.
// A path of no component (a v1 file with an empty path) is refused too.
// A "\" is taken on Linux and macOS: there the library (filepath.Join,
// Clean and Rel in storage/file-client.go and file-paths.go) and
// storagePath see only "/" as a separator, so "Extras\Making of.mkv" is one
// file of that name in the folder of the torrent, as torrents made on
// Windows sometimes have. On Windows "\" is a separator too, and
// "..\Y\f" would go outside the folder: refused there.
//
// Then the files must have distinct places (conflictingPaths): the file
// storage of the library refuses them otherwise, and a refusal of a magnet's
// metadata there would only make the library ask for them again.
func validPaths(info *metainfo.Info) error {
	return validPathsFor(info, runtime.GOOS)
}

// validPathsFor is validPaths for the system goos (runtime.GOOS; a test
// gives another).
func validPathsFor(info *metainfo.Info, goos string) error {
	valid := func(s string) bool { return validComponent(s, goos) }
	bad := func(what, s string) error {
		return fmt.Errorf("%s %q: %w", what, s, download.ErrUnsafePaths)
	}
	if name := info.BestName(); name == "" || name == metainfo.NoName {
		return bad("name", name)
	}
	for _, name := range []string{info.Name, info.NameUtf8} {
		if name != "" && (name == metainfo.NoName || !valid(name)) {
			return bad("name", name)
		}
	}
	checkPath := func(path []string) error {
		if len(path) == 0 {
			return bad("file path", "")
		}
		for _, c := range path {
			if !valid(c) {
				return bad("file path", strings.Join(path, "/"))
			}
		}
		return nil
	}
	for _, f := range info.Files {
		if err := checkPath(f.Path); err != nil {
			return err
		}
		if len(f.PathUtf8) != 0 {
			if err := checkPath(f.PathUtf8); err != nil {
				return err
			}
		}
	}
	if info.HasV2() {
		if err := validTree(info.FileTree, nil, valid, bad); err != nil {
			return err
		}
	}
	return conflictingPaths(info)
}

// errPathsConflict is the refusal of a torrent two of whose files would be
// at the same place (always with ErrUnsafePaths).
var errPathsConflict = errors.New("two files of the torrent at the same place")

// conflictingPaths refuses a torrent whose files, at the paths the storage
// gives them (storagePath), are not distinct files under DOWNLOAD_DIR, with
// the rules of the library's file storage (checkTorrentFilePaths in
// storage/file-paths.go, v1.63.0, part files off as in the engine): two
// files at the same path, a file at the path another one needs as a folder,
// or a file at DOWNLOAD_DIR itself. Padding files (BEP 47) of the same
// length may share a path: they hold the same zeroes. Their writes would
// overwrite each other's data; the storage would refuse the torrent when it
// opens it.
func conflictingPaths(info *metainfo.Info) error {
	type claim struct {
		file int
		dir  bool
	}
	files := info.UpvertedFiles()
	claims := make(map[string]claim)
	add := func(rel string, i int, dir bool) error {
		prev, ok := claims[rel]
		switch {
		case !ok:
			claims[rel] = claim{i, dir}
			return nil
		case dir && prev.dir:
			return nil
		case !dir && !prev.dir && samePadding(&files[i], &files[prev.file]):
			return nil
		}
		return fmt.Errorf("file path %q: also the place of another file: %w: %w", filepath.ToSlash(rel), errPathsConflict, download.ErrUnsafePaths)
	}
	for i := range files {
		rel := filepath.Clean(storagePath(storage.FilePathMakerOpts{Info: info, File: &files[i]}))
		if rel == "." {
			return fmt.Errorf("file %d: at the folder of the downloads itself: %w: %w", i, errPathsConflict, download.ErrUnsafePaths)
		}
		if err := add(rel, i, false); err != nil {
			return err
		}
		for d := filepath.Dir(rel); d != "."; d = filepath.Dir(d) {
			if err := add(d, i, true); err != nil {
				return err
			}
		}
	}
	return nil
}

// samePadding reports whether two files are padding files (BEP 47) of the
// same length, which may share a path.
func samePadding(a, b *metainfo.FileInfo) bool {
	padding := func(f *metainfo.FileInfo) bool { return strings.ContainsRune(f.Attr, 'p') }
	return padding(a) && padding(b) && a.Length == b.Length
}

// validTree checks every name of a v2 file tree, the properties key of a
// file ("") aside.
func validTree(ft metainfo.FileTree, path []string, valid func(string) bool, bad func(what, s string) error) error {
	for name, sub := range ft.Dir {
		if name == metainfo.FileTreePropertiesKey {
			continue
		}
		p := append(path[:len(path):len(path)], name)
		if !valid(name) {
			return bad("file path", strings.Join(p, "/"))
		}
		if err := validTree(sub, p, valid, bad); err != nil {
			return err
		}
	}
	return nil
}

// validComponent reports whether a name can be one folder or file in a
// path on the system goos: not empty, not "." nor "..", with no "/" and no
// NUL, and on Windows no "\" either. Elsewhere a "\" is a character of the
// name (see validPaths).
func validComponent(s, goos string) bool {
	refused := "/\x00"
	if goos == "windows" {
		refused += `\`
	}
	return s != "" && s != "." && s != ".." && !strings.ContainsAny(s, refused)
}
