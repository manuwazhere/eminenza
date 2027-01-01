//go:build unix

package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"runtime"
	"runtime/pprof"
	"syscall"
	"time"
)

// heapProfileEnv is the file where serve writes a profile of the heap on
// SIGUSR1: a diagnosis of the memory of the embedded engine (session 4b, 14
// November), read with go tool pprof. A script sends the signal, waits
// for the file and prints it.
const heapProfileEnv = "EMINENZA_HEAP_PROFILE"

// heapProfiles writes a profile of the heap to path on every SIGUSR1 until
// ctx ends, after a collection, so that it shows the heap alive at that
// moment. It writes path+".tmp" and renames it: the file appears whole.
// SIGUSR1 is always caught, so that a signal sent with no path set does not
// end the process (its default action): it is told and ignored.
func heapProfiles(ctx context.Context, logger *slog.Logger, path string) {
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGUSR1)
	go func() {
		defer signal.Stop(sig)
		for {
			select {
			case <-ctx.Done():
				return
			case <-sig:
			}
			if path == "" {
				logger.Warn("heap profile asked (SIGUSR1) with "+heapProfileEnv+" not set: nothing written", "env", heapProfileEnv)
				continue
			}
			start := time.Now()
			n, err := writeHeapProfile(path)
			if err != nil {
				logger.Warn("writing the heap profile", "path", path, "err", err)
				continue
			}
			logger.Info("heap profile written", "path", path, "bytes", n, "took", time.Since(start).Round(time.Millisecond).String())
		}
	}()
}

// writeHeapProfile writes the profile of the heap, after a collection, to
// path through path+".tmp", and returns its size.
func writeHeapProfile(path string) (int64, error) {
	runtime.GC()
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return 0, fmt.Errorf("heap profile: %w", err)
	}
	if err := pprof.WriteHeapProfile(f); err != nil {
		f.Close()
		os.Remove(tmp)
		return 0, fmt.Errorf("heap profile: %w", err)
	}
	st, err := f.Stat()
	if err == nil {
		err = f.Close()
	} else {
		f.Close()
	}
	if err != nil {
		os.Remove(tmp)
		return 0, fmt.Errorf("heap profile: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return 0, fmt.Errorf("heap profile: %w", err)
	}
	return st.Size(), nil
}
