//go:build !linux

package app

import "time"

// ProcessStart is when the process started: only Linux tells it, elsewhere it
// is the beginning of main.
func ProcessStart(now time.Time) time.Time { return now }
