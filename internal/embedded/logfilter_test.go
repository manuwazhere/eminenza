package embedded

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"sync"
	"testing"
	"time"
)

// recorder is a slog.Handler that keeps the records it gets.
type recorder struct {
	mu   sync.Mutex
	recs []slog.Record
}

func (r *recorder) Enabled(context.Context, slog.Level) bool { return true }
func (r *recorder) Handle(_ context.Context, rec slog.Record) error {
	r.mu.Lock()
	r.recs = append(r.recs, rec)
	r.mu.Unlock()
	return nil
}
func (r *recorder) WithAttrs([]slog.Attr) slog.Handler { return r }
func (r *recorder) WithGroup(string) slog.Handler      { return r }

func (r *recorder) messages() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, rec := range r.recs {
		out = append(out, rec.Message)
	}
	return out
}

// The warning that says nothing is left out; the same message with another
// error or another file goes through; below WARN nothing does. The short
// writes of the piece checks go through now (the library no longer makes
// them, patch classic-short-write).
func TestLogFilterNoise(t *testing.T) {
	t.Parallel()
	enoent := &fs.PathError{Op: "open", Path: "/dl/Film/film.mkv.part", Err: fs.ErrNotExist}
	for _, c := range []struct {
		name  string
		level slog.Level
		msg   string
		args  []any
		pass  bool
	}{
		{"short write, correct", slog.LevelWarn, "finished hashing piece", []any{"piece", 3, "correct", true, "err", io.ErrShortWrite}, true},
		{"short write wrapped, correct", slog.LevelWarn, "finished hashing piece", []any{"correct", true, "err", fmt.Errorf("copy: %w", io.ErrShortWrite)}, true},
		{"short write, hash wrong", slog.LevelWarn, "finished hashing piece", []any{"correct", false, "err", io.ErrShortWrite}, true},
		{"other error, correct", slog.LevelWarn, "finished hashing piece", []any{"correct", true, "err", errors.New("read: i/o error")}, true},
		{".part missing", slog.LevelWarn, "error flushing file before promotion", []any{"file", "/dl/Film/film.mkv.part", "err", enoent}, false},
		{"file missing, not .part", slog.LevelWarn, "error flushing file before promotion", []any{"file", "/dl/Film/film.mkv", "err", enoent}, true},
		{".part, other error", slog.LevelWarn, "error flushing file before promotion", []any{"file", "/dl/Film/film.mkv.part", "err", os.ErrPermission}, true},
		{"another warning", slog.LevelWarn, "webseed request error", nil, true},
		{"an error", slog.LevelError, "error bootstrapping", nil, true},
		{"info", slog.LevelInfo, "opened file torrent storage", nil, false},
		{"debug", slog.LevelDebug, "renamed file", nil, false},
	} {
		rec := &recorder{}
		log := slog.New(newLogFilter(rec, time.Now)).With("torrent.name", "Film")
		log.Log(context.Background(), c.level, c.msg, c.args...)
		if got := len(rec.messages()) == 1; got != c.pass {
			t.Errorf("%s: went through %t, want %t", c.name, got, c.pass)
		}
	}
}

// At most logBurst lines of one message in each logWindow, each message on
// its own; the next line after the window says how many were left out.
func TestLogFilterLimit(t *testing.T) {
	now := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)
	rec := &recorder{}
	log := slog.New(newLogFilter(rec, func() time.Time { return now }))
	for range logBurst + 5 {
		log.Warn("tracker announce error")
	}
	log.Warn("another")
	if got := len(rec.messages()); got != logBurst+1 {
		t.Fatalf("%d lines in a window, want %d of the first message and 1 of the other", got, logBurst+1)
	}
	now = now.Add(logWindow)
	log.Warn("tracker announce error")
	rec.mu.Lock()
	last := rec.recs[len(rec.recs)-1]
	rec.mu.Unlock()
	left := int64(-1)
	last.Attrs(func(a slog.Attr) bool {
		if a.Key == "left_out_before" {
			left = a.Value.Int64()
		}
		return true
	})
	if last.Message != "tracker announce error" || left != 5 {
		t.Errorf("first line of the next window = %q with left_out_before %d, want 5", last.Message, left)
	}
}

// A webseed that answers 404 at every request: one line in ten minutes,
// then one with the count of those left out.
func TestLogFilterWebseedErrors(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 12, 9, 0, 0, 0, time.UTC)
	rec := &recorder{}
	log := slog.New(newLogFilter(rec, func() time.Time { return now }))
	for range 30 {
		log.Warn("webseed request error", "err", "unhandled response status code 404")
		now = now.Add(10 * time.Second)
	}
	if got := len(rec.messages()); got != 1 {
		t.Fatalf("%d lines in 5 minutes, want 1", got)
	}
	now = now.Add(10 * time.Minute)
	log.Warn("webseed request error", "err", "unhandled response status code 404")
	rec.mu.Lock()
	last := rec.recs[len(rec.recs)-1]
	n := len(rec.recs)
	rec.mu.Unlock()
	left := int64(-1)
	last.Attrs(func(a slog.Attr) bool {
		if a.Key == "left_out_before" {
			left = a.Value.Int64()
		}
		return true
	})
	if n != 2 || left != 29 {
		t.Errorf("after ten minutes: %d lines, left_out_before %d; want 2 and 29", n, left)
	}
}
