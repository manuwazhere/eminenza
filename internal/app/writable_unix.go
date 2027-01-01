//go:build unix

package app

import "syscall"

// writable reports whether this process can make files in dir (W_OK and X_OK).
func writable(dir string) bool { return syscall.Access(dir, 2|1) == nil }
