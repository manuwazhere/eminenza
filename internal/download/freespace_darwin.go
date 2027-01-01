package download

import (
	"fmt"
	"syscall"
)

// FreeSpace returns the bytes free for an unprivileged user on the disk of
// dir (statfs: the blocks available, not those kept for root).
func FreeSpace(dir string) (int64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, fmt.Errorf("free space of %s: %w", dir, err)
	}
	return int64(st.Bavail) * int64(st.Bsize), nil
}

// DiskSpace is FreeSpace with the bytes in use on the same disk.
func DiskSpace(dir string) (free, used int64, err error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, 0, fmt.Errorf("space of %s: %w", dir, err)
	}
	return int64(st.Bavail) * int64(st.Bsize), int64(st.Blocks-st.Bfree) * int64(st.Bsize), nil
}
