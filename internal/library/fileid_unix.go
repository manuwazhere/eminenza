//go:build unix

package library

import (
	"fmt"
	"os"
	"syscall"
)

// FileID returns the device and inode of the file at path (not following a
// final link). A missing file gives an error that is fs.ErrNotExist.
func FileID(path string) (dev, ino uint64, err error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return 0, 0, err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, 0, fmt.Errorf("%s: %w", path, ErrFileIDUnknown)
	}
	return uint64(st.Dev), uint64(st.Ino), nil //nolint:unconvert // the types differ by system
}
