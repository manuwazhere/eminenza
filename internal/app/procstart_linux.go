package app

import (
	"bytes"
	"errors"
	"os"
	"strconv"
	"syscall"
	"time"
	"unsafe"
)

// ProcessStart is when this process started, as the kernel has it: the time
// spent to load the program is of the start too. now is the hour it is asked
// at, near the beginning of main, and what it falls back to.
func ProcessStart(now time.Time) time.Time {
	stat, err := os.ReadFile("/proc/self/stat")
	if err != nil {
		return now
	}
	started, err := startAfterBoot(stat)
	if err != nil {
		return now
	}
	// The clock the kernel counts the starts with. /proc/uptime has another
	// one inside a container (the age of the container).
	const clockBoottime = 7
	var ts syscall.Timespec
	if _, _, e := syscall.Syscall(syscall.SYS_CLOCK_GETTIME, clockBoottime, uintptr(unsafe.Pointer(&ts)), 0); e != 0 {
		return now
	}
	return startBefore(now, time.Duration(ts.Nano())-started)
}

// startAfterBoot is the time from the boot to the start of a process, from its
// /proc/PID/stat: field 22, in hundredths of a second. The name, field 2, is
// in brackets and may hold anything, brackets and spaces too.
func startAfterBoot(stat []byte) (time.Duration, error) {
	i := bytes.LastIndexByte(stat, ')')
	if i < 0 {
		return 0, errors.New("stat of the process: no name")
	}
	fields := bytes.Fields(stat[i+1:])
	const at = 22 - 3 // the first after the name is field 3
	if len(fields) <= at {
		return 0, errors.New("stat of the process: too short")
	}
	ticks, err := strconv.ParseInt(string(fields[at]), 10, 64)
	if err != nil {
		return 0, err
	}
	return time.Duration(ticks) * 10 * time.Millisecond, nil
}
