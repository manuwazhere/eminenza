package app

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
)

// rootOnly is an engine that only says the folder of its downloads.
type rootOnly struct{ DownloadEngine }

func (rootOnly) SaveRoot() string { return "/srv/media/downloads/eminenza" }

// The bar of the Download section is read every second; the free space of
// the disk of the downloads is read again at most every FreeEvery, from the
// folder of the downloads. A disk that cannot be read says so in the log
// once a reading, and the bar does not know the space; a system that does
// not read it is not an error worth a line.
func TestFreeSpaceReadAtMostEveryTenSeconds(t *testing.T) {
	t.Parallel()
	var logs bytes.Buffer
	var dirs []string
	free, fail := int64(36_200_000_000), error(nil)
	d := &Downloads{DownloadEngine: rootOnly{}, Log: slog.New(slog.NewTextHandler(&logs, nil)),
		freeRead: func(dir string) (int64, error) { dirs = append(dirs, dir); return free, fail }}
	start := time.Date(2026, 11, 27, 18, 0, 0, 0, time.UTC)
	for s := 0; s < 10; s++ {
		if got, ok := d.freeSpace(start.Add(time.Duration(s) * time.Second)); !ok || got != 36_200_000_000 {
			t.Fatalf("second %d: %d, %v", s, got, ok)
		}
	}
	if len(dirs) != 1 || dirs[0] != "/srv/media/downloads/eminenza" {
		t.Fatalf("reads in 10 s = %v, want one of the folder of the downloads", dirs)
	}
	free = 35_000_000_000
	if got, _ := d.freeSpace(start.Add(FreeEvery)); got != 35_000_000_000 || len(dirs) != 2 {
		t.Errorf("after %v: %d, %d reads; want it read again", FreeEvery, got, len(dirs))
	}
	fail = errors.New("statfs: input/output error")
	if _, ok := d.freeSpace(start.Add(2 * FreeEvery)); ok || !strings.Contains(logs.String(), "free space of the disk not read") {
		t.Errorf("a disk not read: ok %v, log %q", ok, logs.String())
	}
	logs.Reset()
	fail = download.ErrFreeSpaceUnknown
	if _, ok := d.freeSpace(start.Add(3 * FreeEvery)); ok || logs.Len() != 0 {
		t.Errorf("a system that does not read it: ok %v, log %q", ok, logs.String())
	}
}
