//go:build unix

package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// syncBuffer is a log that the goroutine of the signal writes and the test
// reads.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// waitLog waits up to 10 s for text in the log.
func waitLog(t *testing.T, log *syncBuffer, text string) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if strings.Contains(log.String(), text) {
			return
		}
	}
	t.Fatalf("no %q in the log: %s", text, log.String())
}

// On SIGUSR1 serve writes a profile of the heap to EMINENZA_HEAP_PROFILE,
// whole (through a .tmp renamed), as gzip of the pprof format, and again on
// the next signal; with no path the signal is told and the process lives.
func TestHeapProfileOnSIGUSR1(t *testing.T) {
	path := filepath.Join(t.TempDir(), "heap.pb.gz")
	var log syncBuffer
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	heapProfiles(ctx, slog.New(slog.NewTextHandler(&log, nil)), path)

	for round := 1; round <= 2; round++ {
		os.Remove(path)
		if err := syscall.Kill(os.Getpid(), syscall.SIGUSR1); err != nil {
			t.Fatal(err)
		}
		for deadline := time.Now().Add(10 * time.Second); strings.Count(log.String(), "heap profile written") < round && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		}
		f, err := os.Open(path)
		if err != nil {
			t.Fatalf("round %d: %v", round, err)
		}
		zr, err := gzip.NewReader(f)
		if err != nil {
			t.Fatalf("round %d: not gzip: %v", round, err)
		}
		data, err := io.ReadAll(zr)
		f.Close()
		if err != nil || !bytes.Contains(data, []byte("inuse_space")) {
			t.Fatalf("round %d: not a heap profile (%d bytes, %v)", round, len(data), err)
		}
		if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
			t.Errorf("round %d: the .tmp is left: %v", round, err)
		}
		if n := strings.Count(log.String(), "heap profile written"); n != round {
			t.Fatalf("lines of the profile after round %d: %d", round, n)
		}
	}
	cancel()

	var none syncBuffer
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	heapProfiles(ctx2, slog.New(slog.NewTextHandler(&none, nil)), "")
	if err := syscall.Kill(os.Getpid(), syscall.SIGUSR1); err != nil {
		t.Fatal(err)
	}
	waitLog(t, &none, "EMINENZA_HEAP_PROFILE not set")
}
