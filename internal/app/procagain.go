package app

import (
	"fmt"
	"os"
	"time"
)

// restartedEnv tells a process that has just run itself again (cmd/eminenza,
// the restart asked from the page) when it did: its PID and the hour, in
// nanoseconds. To the kernel it is still the process of before, with the hour
// of the first start.
const restartedEnv = "EMINENZA_RESTARTED"

// AgainEnv is the variable for the process that this one is about to become.
func AgainEnv(now time.Time) string {
	return fmt.Sprintf("%s=%d %d", restartedEnv, os.Getpid(), now.UnixNano())
}

// Started is when this process, or the program in it, started: the hour left
// by AgainEnv, or else ProcessStart. It is the first thing main does: the
// variable goes at once, so that it is used once and no other process has it.
func Started(now time.Time) time.Time {
	v, ok := os.LookupEnv(restartedEnv)
	os.Unsetenv(restartedEnv)
	var pid int
	var at int64
	if n, err := fmt.Sscanf(v, "%d %d", &pid, &at); !ok || err != nil || n != 2 || pid != os.Getpid() {
		return ProcessStart(now)
	}
	// startBefore: an hour that makes no sense (the clock moved) is now, never
	// the one of the kernel, which may be of days ago.
	return startBefore(now, now.Round(0).Sub(time.Unix(0, at)))
}
