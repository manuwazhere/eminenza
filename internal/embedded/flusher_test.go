package embedded

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
)

// fsyncLog makes fsyncFile record the files flushed, failing while err is
// set, for the test.
type fsyncLog struct {
	mu    sync.Mutex
	paths []string
	err   error
}

func (l *fsyncLog) install(t *testing.T) {
	old := fsyncFile
	fsyncFile = func(path string) error {
		l.mu.Lock()
		l.paths = append(l.paths, filepath.Base(path))
		err := l.err
		l.mu.Unlock()
		if err != nil {
			return err
		}
		return old(path)
	}
	t.Cleanup(func() { fsyncFile = old })
}

func (l *fsyncLog) count() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.paths)
}

func (l *fsyncLog) fail(err error) {
	l.mu.Lock()
	l.err = err
	l.mu.Unlock()
}

// flushOften makes the flusher flush every 100 ms, for the test.
func flushOften(t *testing.T) {
	old := flushEvery
	flushEvery = 100 * time.Millisecond
	t.Cleanup(func() { flushEvery = old })
}

// leecher downloads a torrent of 4 MiB from a seeder at 2 MiB/s, so that it
// takes about 2 s, and returns the leecher, still downloading.
func leecher(t *testing.T) (*Engine, indexer.Hashes) {
	t.Helper()
	cfg := testConfig(t)
	data := makeTorrent(t, cfg.DownloadDir, "Film", 256<<10, map[string]int{"": 4 << 20})
	hs, err := indexer.TorrentHashes(data)
	if err != nil {
		t.Fatal(err)
	}
	cfg.UploadLimit = 2 << 20
	s := newEngine(t, cfg)
	ctx := context.Background()
	if err := s.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, s, hs.V1, 20*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })
	l := open(t, testConfig(t))
	if err := l.Add(ctx, download.AddOptions{URLs: []string{magnetTo(hs.V1, "Film", peerAddr(t, s))}}); err != nil {
		t.Fatal(err)
	}
	return l, hs
}

// While a torrent downloads, its files are flushed in the background (the
// flusher looks every second, and flushes once flushEvery passed).
func TestFlushInTheBackground(t *testing.T) {
	log := &fsyncLog{}
	log.install(t)
	flushOften(t)
	l, hs := leecher(t)
	waitFor(t, l, hs.V1, 30*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })
	if n := log.count(); n < 1 {
		t.Errorf("no flush of the file in the background during a download of about 2 s")
	}
	if l.flushErrors.Load() != 0 {
		t.Errorf("flush errors = %d", l.flushErrors.Load())
	}
}

// A flush in the background that fails is a warning, counted, and changes
// nothing of the pieces: the download goes on to 100%; the failures in a
// row are kept for the Status page (FlushFailures).
func TestFailedFlushInTheBackground(t *testing.T) {
	rec := recordLog(t)
	log := &fsyncLog{}
	log.install(t)
	log.fail(errors.New("input/output error"))
	flushOften(t)
	l, hs := leecher(t)
	waitFor(t, l, hs.V1, 30*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })
	if l.flushErrors.Load() == 0 {
		t.Fatal("no failed flush counted")
	}
	w := waitWarn(t, rec, "embedded: flushing the files of a torrent in the background")
	if got := recAttr(w, "err"); !strings.Contains(got, "input/output error") || recAttr(w, "failures_in_a_row") != "1" {
		t.Errorf("warning err = %q, in a row %s", got, recAttr(w, "failures_in_a_row"))
	}
	if l.FlushFailures() == 0 {
		t.Error("no failure in a row for the Status page")
	}
	log.fail(nil) // the final flush of Close works
}

// Flushes failing again and again (a full disk): told at the first, then at
// most every flushWarnEvery with the failures in a row; the first that
// works is told with an INFO, and the count goes back to 0.
func TestFlushFailuresTold(t *testing.T) {
	rec := recordLog(t)
	e := &Engine{}
	var warned time.Time
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	full := errors.New("no space left on device")
	for range 30 { // 30 failures, one every 5 s: two minutes and a half
		e.tellFlush("h", full, &warned, now)
		now = now.Add(5 * time.Second)
	}
	var inARow []string
	for _, r := range rec.recs {
		if r.Message == "embedded: flushing the files of a torrent in the background" {
			inARow = append(inARow, recAttr(r, "failures_in_a_row"))
		}
	}
	if strings.Join(inARow, ",") != "1,13,25" || e.FlushFailures() != 30 {
		t.Errorf("warnings with %v failures in a row, %d in all; want 1,13,25 and 30", inARow, e.FlushFailures())
	}
	e.tellFlush("h", nil, &warned, now)
	w := waitInfo(t, rec, "embedded: the flushes in the background work again")
	if recAttr(w, "failures_in_a_row") != "30" || e.FlushFailures() != 0 {
		t.Errorf("after a flush that works: in a row %s, count %d; want 30 then 0", recAttr(w, "failures_in_a_row"), e.FlushFailures())
	}
	e.tellFlush("h", full, &warned, now.Add(time.Second))
	if n := len(rec.messages()); n != 5 {
		t.Errorf("a new failure after the recovery is told at once: %d lines, want 5", n)
	}
}

// Close flushes the files of the torrents that got data in the run before
// the mark of a clean close; when that flush fails, Close fails and the
// close is not clean (the files are checked again at the next start).
func TestCloseFlushesBeforeTheCleanMark(t *testing.T) {
	for _, failing := range []bool{false, true} {
		t.Run(map[bool]string{false: "flush works", true: "flush fails"}[failing], func(t *testing.T) {
			log := &fsyncLog{}
			log.install(t)
			old := flushEvery
			flushEvery = time.Hour // no flush in the background: only the one of Close
			t.Cleanup(func() { flushEvery = old })
			l, hs := leecher(t)
			waitFor(t, l, hs.V1, 30*time.Second, func(tor download.Torrent) bool { return tor.Progress >= 0.5 })
			before := log.count()
			if failing {
				log.fail(errors.New("no space left on device"))
			}
			err := l.Close()
			if log.count() == before {
				t.Fatal("Close flushed no file")
			}
			m := readMark(t, l.cfg)
			if failing && (err == nil || m.Clean) {
				t.Errorf("Close with the final flush failing = %v, mark %+v; want an error and a close not clean", err, m)
			}
			if !failing && (err != nil || !m.Clean) {
				t.Errorf("Close = %v, mark %+v; want a clean close", err, m)
			}
		})
	}
}
