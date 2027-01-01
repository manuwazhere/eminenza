//go:build !unix

package app

func writable(string) bool { return false }
