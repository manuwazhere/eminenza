package storage

import (
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/go-quicktest/qt"
)

// staleSetup opens a file for writing through a classic file IO, so that its
// handle is cached, and writes "old" in it.
func staleSetup(t *testing.T) (io_ *classicFileIo, name string) {
	io_ = newClassicFileIo().(*classicFileIo)
	t.Cleanup(func() { _ = io_.Close() })
	name = filepath.Join(t.TempDir(), "a")
	w, err := io_.openForWrite(name, 3)
	qt.Assert(t, qt.IsNil(err))
	_, err = w.WriteAt([]byte("old"), 0)
	qt.Assert(t, qt.IsNil(err))
	qt.Assert(t, qt.IsNil(w.Close()))
	return
}

func readName(t *testing.T, io_ *classicFileIo, name string) (string, error) {
	r, err := io_.openForRead(name)
	if err != nil {
		return "", err
	}
	defer r.Close()
	b, err := io.ReadAll(r)
	return string(b), err
}

func writeName(t *testing.T, io_ *classicFileIo, name, s string) {
	w, err := io_.openForWrite(name, int64(len(s)))
	qt.Assert(t, qt.IsNil(err))
	_, err = w.WriteAt([]byte(s), 0)
	qt.Assert(t, qt.IsNil(err))
	qt.Assert(t, qt.IsNil(w.Close()))
}

func fileIs(t *testing.T, name, want string) {
	t.Helper()
	b, err := os.ReadFile(name)
	qt.Assert(t, qt.IsNil(err))
	qt.Check(t, qt.Equals(string(b), want), qt.Commentf("%s", name))
}

// A file moved away by something else is not read or written through the
// handle cached for its old name: a read at the name finds no file, a write
// creates a new one there, and the moved file keeps what it had.
func TestClassicCachedWriterFileMoved(t *testing.T) {
	io_, name := staleSetup(t)
	moved := name + ".moved"
	qt.Assert(t, qt.IsNil(os.Rename(name, moved)))
	_, err := readName(t, io_, name)
	qt.Check(t, qt.ErrorIs(err, fs.ErrNotExist))
	writeName(t, io_, name, "new")
	fileIs(t, name, "new")
	fileIs(t, moved, "old")
}

// A file deleted by something else: a read at the name finds no file, and a
// write creates it again there.
func TestClassicCachedWriterFileDeleted(t *testing.T) {
	io_, name := staleSetup(t)
	qt.Assert(t, qt.IsNil(os.Remove(name)))
	_, err := readName(t, io_, name)
	qt.Check(t, qt.ErrorIs(err, fs.ErrNotExist))
	writeName(t, io_, name, "new")
	fileIs(t, name, "new")
}

// A file replaced by another with the same name (a rename over it): reads
// and writes go to the file there now, and the old one (kept here by a hard
// link) does not change.
func TestClassicCachedWriterFileReplaced(t *testing.T) {
	io_, name := staleSetup(t)
	old := name + ".old"
	qt.Assert(t, qt.IsNil(os.Link(name, old)))
	other := name + ".other"
	qt.Assert(t, qt.IsNil(os.WriteFile(other, []byte("xyz"), 0o644)))
	qt.Assert(t, qt.IsNil(os.Rename(other, name)))
	got, err := readName(t, io_, name)
	qt.Assert(t, qt.IsNil(err))
	qt.Check(t, qt.Equals(got, "xyz"))
	writeName(t, io_, name, "new")
	fileIs(t, name, "new")
	fileIs(t, old, "old")
}

// The cached handle of a file still in place is used as before.
func TestClassicCachedWriterFileInPlace(t *testing.T) {
	io_, name := staleSetup(t)
	cached := io_.writers[name]
	got, err := readName(t, io_, name)
	qt.Assert(t, qt.IsNil(err))
	qt.Check(t, qt.Equals(got, "old"))
	writeName(t, io_, name, "new")
	qt.Check(t, qt.Equals(io_.writers[name], cached))
	fileIs(t, name, "new")
}
