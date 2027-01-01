//go:build unix

package hls

import (
	"fmt"
	"syscall"
)

// freeSpace is what a normal user can still write on the disk of dir.
func freeSpace(dir string) (int64, error) {
	var s syscall.Statfs_t
	if err := syscall.Statfs(dir, &s); err != nil {
		return 0, fmt.Errorf("free space of %q: %w", dir, err)
	}
	return int64(s.Bavail) * int64(s.Bsize), nil
}
