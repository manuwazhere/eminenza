//go:build !linux

package hls

// FirstToGo has no equal outside Linux.
func FirstToGo(int) error { return nil }
