//go:build !unix

package library

import "fmt"

// FileID is not available on this system.
func FileID(path string) (dev, ino uint64, err error) {
	return 0, 0, fmt.Errorf("%s: %w", path, ErrFileIDUnknown)
}
