package embedded

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"strings"
	"sync"
	"time"
)

// What the library logs reaches our log from WARN up, at most logBurst lines
// of the same message in each logWindow (some messages have limits of their
// own, messageLimits); the lines left out are counted on the next one let
// through. One warning that says nothing is left out
// always: "error flushing file before promotion" of a .part file that does
// not exist (the library flushes the .part path even with part files off;
// the file itself was flushed just before, NOTES). The short writes of the
// classic storage's piece checks, left out here before, are gone with the
// patch classic-short-write of the library.
const (
	logWindow = time.Minute
	logBurst  = 10
)

// messageLimits are the messages of the library that say the same thing
// over and over, with a window and a burst of their own. A webseed that
// answers 404 (a mirror without the file) does so at every request, for as
// long as the torrent downloads: one line in ten minutes, with the count of
// those left out (the server, with the DVD of Debian, 11 November).
var messageLimits = map[string]struct {
	window time.Duration
	burst  int
}{
	"webseed request error": {10 * time.Minute, 1},
	// One for each file of a complete torrent not found at a start: ours is
	// said once (diskcheck.go).
	"error checking file size for piece marked as complete": {10 * time.Minute, 1},
}

// logFilter is the slog.Handler in front of our log for the library.
type logFilter struct {
	next      slog.Handler
	limit     *logLimit
	announces *announceLog // nil: not kept
	who       announcer
}

// logLimit counts the lines of each message, shared by the handlers made
// with WithAttrs and WithGroup.
type logLimit struct {
	now  func() time.Time
	mu   sync.Mutex
	msgs map[string]*logCount
}

type logCount struct {
	start   time.Time
	n       int
	dropped int
}

func newLogFilter(next slog.Handler, now func() time.Time) *logFilter {
	return &logFilter{next: next, limit: &logLimit{now: now, msgs: map[string]*logCount{}}}
}

func (f *logFilter) Enabled(ctx context.Context, level slog.Level) bool {
	// The debug line that ends an announce is read (Handle), of no other logger.
	return f.announces != nil && f.who.set() || level >= slog.LevelWarn && f.next.Enabled(ctx, level)
}

func (f *logFilter) Handle(ctx context.Context, r slog.Record) error {
	if f.announces != nil && f.who.set() && r.Message == "announced" {
		var err error
		r.Attrs(func(a slog.Attr) bool {
			if a.Key == "err" {
				err, _ = a.Value.Any().(error)
			}
			return true
		})
		f.announces.record(f.who.hash, f.who.tracker, err)
	}
	if r.Level < slog.LevelWarn || !f.next.Enabled(ctx, r.Level) || noise(r) {
		return nil
	}
	dropped, ok := f.limit.take(r.Message)
	if !ok {
		return nil
	}
	if dropped > 0 {
		r = r.Clone()
		r.AddAttrs(slog.Int("left_out_before", dropped))
	}
	return f.next.Handle(ctx, r)
}

func (f *logFilter) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &logFilter{next: f.next.WithAttrs(attrs), limit: f.limit, announces: f.announces, who: f.who.with(attrs)}
}

func (f *logFilter) WithGroup(name string) slog.Handler {
	return &logFilter{next: f.next.WithGroup(name), limit: f.limit, announces: f.announces, who: f.who}
}

// take says whether a line of the message goes through, and how many were
// left out before it.
func (l *logLimit) take(msg string) (dropped int, ok bool) {
	window, burst := logWindow, logBurst
	if m, ok := messageLimits[msg]; ok {
		window, burst = m.window, m.burst
	}
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()
	c := l.msgs[msg]
	if c == nil || now.Sub(c.start) >= window {
		if c != nil {
			dropped = c.dropped
		}
		c = &logCount{start: now}
		l.msgs[msg] = c
	}
	if c.n >= burst {
		c.dropped++
		return 0, false
	}
	c.n++
	return dropped, true
}

// noise reports the warning of the library that is left out always.
func noise(r slog.Record) bool {
	switch r.Message {
	case "error flushing file before promotion":
		file, err := "", error(nil)
		r.Attrs(func(a slog.Attr) bool {
			switch a.Key {
			case "file":
				file = a.Value.String()
			case "err":
				err, _ = a.Value.Any().(error)
			}
			return true
		})
		return strings.HasSuffix(file, ".part") && errors.Is(err, fs.ErrNotExist)
	}
	return false
}

// libLogHandler is the handler of the library's log for an engine.
func libLogHandler(e *Engine) *logFilter {
	f := newLogFilter(e.log().Handler(), time.Now)
	f.announces = e.announces
	return f
}
