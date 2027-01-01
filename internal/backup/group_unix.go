//go:build unix

package backup

import (
	"errors"
	"os"
	"syscall"
)

// groupOf gives f the group of dir.
func groupOf(dir string, f *os.File) error {
	fi, err := os.Stat(dir)
	if err != nil {
		return err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return errors.New("the group of the folder is not known")
	}
	return f.Chown(-1, int(st.Gid))
}
