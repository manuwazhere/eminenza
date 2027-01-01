//go:build !unix

package backup

import "os"

func groupOf(string, *os.File) error { return nil }
