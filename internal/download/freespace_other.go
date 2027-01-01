//go:build !linux && !darwin

package download

// FreeSpace is not read on this system: ErrFreeSpaceUnknown, so that the
// build does not break and the page says «spazio non disponibile».
func FreeSpace(dir string) (int64, error) {
	return 0, ErrFreeSpaceUnknown
}

// DiskSpace is not read either.
func DiskSpace(dir string) (free, used int64, err error) { return 0, 0, ErrFreeSpaceUnknown }
