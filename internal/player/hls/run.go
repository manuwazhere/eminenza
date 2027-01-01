package hls

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/manuwazhere/eminenza/internal/player/probe"
)

// run is one ffmpeg at work for a session, from piece start on. Its output is
// a pipe that we read and cut. That makes it easy to hold back (we stop
// reading, and it waits without using the processor) and impossible to leave
// behind: if Eminenza dies, even killed, the pipe breaks and ffmpeg ends.
type run struct {
	start  int
	next   int  // the piece being made, or waited for; everything from start to it was made
	urgent bool // somebody waits for piece start: nobody else may take the place of this run
	done   bool
	err    error // why it ended before the end of the film

	// Of the ffmpeg of before.go, one for every block: this one goes from start to
	// end, and has begun when its turn has come. All of them go down to first,
	// which is behind before the piece that was asked for.
	spare, begun bool
	first, end   int
	behind       time.Duration

	writing int64 // what is kept free for the piece being written
	cancel  context.CancelFunc
	ctx     context.Context
}

// working is false for none too.
func (r *run) working() bool { return r != nil && !r.done }

var errStopped = errors.New("stopped")

// begin starts a run of s from piece n, in the place of the one there is.
// Called with the lock.
func (m *Manager) begin(s *session, n int, urgent bool) {
	s.stop()
	ctx, cancel := context.WithCancel(m.ctx)
	m.runs++
	r := &run{start: n, next: n, urgent: urgent, ctx: ctx, cancel: cancel}
	s.run = r
	s.tight = false
	prefix := m.prefix(s)
	m.wg.Go(func() {
		err := m.work(s, r, prefix)
		cancel()
		m.mu.Lock()
		defer m.mu.Unlock()
		r.done, r.err = true, err
		if err != nil && !errors.Is(err, errStopped) {
			m.log.Warn("player: ffmpeg ended before the end", "film", s.film.Path, "from", r.start, "piece", r.next, "pieces", s.index.Len(), "err", err)
		}
		s.wake()
	})
	m.follow(s, n)
}

// prefix is for the names of the files of an ffmpeg, no two alike. Called with
// the lock.
func (m *Manager) prefix(s *session) string {
	return fmt.Sprintf("%s-%d-", s.id, m.runs+m.spares)
}

func (m *Manager) work(s *session, r *run, prefix string) error {
	// Other times, other keyframes: the pieces of two files do not mix.
	info, err := os.Stat(s.film.Path)
	if err != nil || !os.SameFile(info, s.info) || info.Size() != s.info.Size() {
		return &Refusal{changedText, ErrChanged}
	}
	ctx, cancel := context.WithCancel(r.ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, m.ffmpeg, arguments(s.film, s.index, r.start)...)
	cmd.Env = probe.Environment()
	cmd.WaitDelay = 2 * time.Second
	complaint := &tail{}
	cmd.Stderr = complaint
	out, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("start ffmpeg: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start ffmpeg: %w", err)
	}
	m.log.Debug("player: ffmpeg begins", "film", s.film.Path, "from", r.start, "before", r.spare)
	if err := FirstToGo(cmd.Process.Pid); err != nil {
		m.log.Debug("player: ffmpeg is not the first to go if the memory ends", "err", err)
	}
	w := &writer{m: m, s: s, r: r, prefix: prefix, piece: -1, last: -1}
	err = split(out, s.index.Cuts[0]-Lead, func(head []byte) error {
		m.mu.Lock()
		defer m.mu.Unlock()
		if s.head == nil {
			s.head = head
			s.wake()
		}
		return nil
	}, w.put)
	again := false
	if err == nil {
		if w.whole(cmd, complaint) {
			err = w.finish()
		} else {
			again = w.last >= r.start && w.last == s.index.Len()-2 && cmd.ProcessState.Success()
		}
	}
	w.abandon()
	enough := errors.Is(err, errEnough)
	stopped := r.ctx.Err() != nil || errors.Is(err, errStopped)
	cancel() // whatever went wrong here, ffmpeg does not outlive it
	_ = cmd.Wait()
	switch {
	case enough:
		return errEnough
	case stopped:
		return errStopped
	case err != nil:
		return fmt.Errorf("%w%s", err, complaint.after())
	case again: // it got to the end of the film, and complained: not a failure
		m.log.Info("player: the last piece will be made again", "film", s.film.Path, "ffmpeg", complaint.String())
		return nil
	case w.last < s.index.Len()-1: // its exit code would say less
		return fmt.Errorf("ffmpeg ended after piece %d of %d%s", w.last, s.index.Len(), complaint.after())
	}
	return nil
}

// writer puts the fragments of a run in the files of the pieces.
type writer struct {
	m      *Manager
	s      *session
	r      *run
	prefix string
	piece  int // being written, -1 none
	last   int // the last one finished
	file   *os.File
	size   int64
}

// put gives the place of a fragment. A piece is finished when the first
// fragment of the next one arrives.
func (w *writer) put(f fragment) (io.Writer, error) {
	if w.r.ctx.Err() != nil {
		return nil, errStopped
	}
	n := w.piece
	if f.onKey {
		// The jump may land on a keyframe before the wished one.
		if f.at+5*time.Millisecond < w.s.index.Cuts[w.r.start] {
			return nil, nil
		}
		n = w.s.index.At(f.at)
	}
	if n < 0 || n < w.piece {
		return nil, nil
	}
	if n == w.piece {
		if w.file == nil {
			return nil, nil // it was there already
		}
		return w, nil
	}
	if err := w.finish(); err != nil {
		return nil, err
	}
	if w.r.spare {
		there, err := w.m.admitSpare(w.s, w.r, n)
		if err != nil {
			return nil, err
		}
		if there {
			w.piece = n
			return nil, nil
		}
	} else if err := w.m.admit(w.s, w.r, n); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(filepath.Join(w.m.dir, fmt.Sprintf("%s%d%s", w.prefix, n, suffix)), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("piece %d: %w", n, err)
	}
	w.file, w.piece, w.size = file, n, 0
	if _, err := w.Write(pieceHead); err != nil {
		return nil, err
	}
	return w, nil
}

// pieceHead is the box styp, which says that a file is a piece of a film.
var pieceHead = []byte("\x00\x00\x00\x18stypmsdh\x00\x00\x00\x00msdhmsix")

func (w *writer) Write(p []byte) (int, error) {
	if w.r.ctx.Err() != nil {
		return 0, errStopped
	}
	w.size += int64(len(p))
	if w.size > w.m.share() {
		return 0, fmt.Errorf("piece %d is over %s", w.piece, gigabytes(w.m.share()))
	}
	n, err := w.file.Write(p)
	if err != nil {
		return n, fmt.Errorf("piece %d: %w", w.piece, err)
	}
	return n, nil
}

// finish closes the piece being written and gives it to who waits.
func (w *writer) finish() error {
	if w.file == nil {
		return nil
	}
	name := w.file.Name()
	if err := w.file.Close(); err != nil {
		return fmt.Errorf("piece %d: %w", w.piece, err)
	}
	w.file = nil
	var first *opening
	if w.piece == 0 && w.s.film.OnlyIDR {
		first = w.opening(name)
	}
	w.m.mu.Lock()
	defer w.m.unlock()
	w.r.writing = 0
	if w.r.ctx.Err() != nil || w.s.run != w.r && w.s.back != w.r {
		w.m.trash = append(w.m.trash, name)
		return errStopped
	}
	w.last = w.piece
	if first != nil {
		w.s.first = first
	}
	w.s.keep(w.m, w.piece, piece{name: name, size: w.size})
	w.r.next = w.piece + 1
	w.s.wake()
	if w.r.spare { // others may be waiting for their turn
		for _, o := range w.m.sessions {
			if o != w.s && len(o.waiting) > 0 {
				o.wake()
			}
		}
	}
	return nil
}

// opening reads the first frame of the film back, nil if it is of no use.
func (w *writer) opening(name string) *opening {
	f, err := os.Open(name)
	if err != nil {
		return nil
	}
	defer f.Close()
	w.m.mu.Lock()
	head := w.s.head
	w.m.mu.Unlock()
	o, ok, err := readOpening(f, head)
	if err != nil || !ok {
		w.m.log.Debug("player: no full keyframe at the beginning", "film", w.s.film.Path, "err", err)
		return nil
	}
	return &o
}

// whole reports whether the piece being written when the pipe ended is all
// there: with none after it only ffmpeg can say, by how it ended (killed, or
// the disk gave an error, and then its code is 0 all the same). When it says
// nothing the last piece of the film is whole; another one only for an ffmpeg
// that began from it, for the last ones of the index may not be there. When it
// complained they are thrown away, and made again by an ffmpeg of their own if
// somebody wants them; from that one the last piece of the film is taken as it
// is, unless it was killed, for a film may have something wrong at its end.
func (w *writer) whole(cmd *exec.Cmd, complaint *tail) bool {
	quiet := cmd.Wait() == nil && complaint.String() == ""
	last, again := w.piece >= w.s.index.Len()-1, w.piece == w.r.start
	return quiet && (last || again) || last && again && cmd.ProcessState.Exited()
}

// abandon throws away a piece left in the middle.
func (w *writer) abandon() {
	if w.file == nil {
		return
	}
	name := w.file.Name()
	_ = w.file.Close()
	w.file = nil
	w.m.remove(name)
}

// admit holds the run back until piece n is wanted and there is room for it.
// This is the brake: while it waits nobody reads the pipe.
func (m *Manager) admit(s *session, r *run, n int) error {
	for {
		m.mu.Lock()
		if r.ctx.Err() != nil || s.run != r {
			m.unlock()
			return errStopped
		}
		if n > r.next { // ffmpeg went over pieces the index has: who waits must know
			r.next = n
			s.wake()
		}
		needed := n <= s.wanted+1 || s.waitedBy(n)
		soon := s.index.Cuts[n]-s.index.Cuts[s.wanted] <= s.ahead(m)
		// Nothing is removed for a piece that is not made now.
		if (needed || soon) && (s.makeRoom(m, r, n, false) || needed) {
			r.writing = s.guess(n)
			m.unlock()
			free, err := m.free(m.dir)
			if err != nil {
				return err
			}
			if free < reserve {
				return &Refusal{"Il disco di Eminenza è quasi pieno: il film si ferma qui finché non si libera spazio.",
					fmt.Errorf("%w: %s free", ErrSpace, gigabytes(free))}
			}
			return nil
		}
		changed := s.changed
		m.unlock()
		select {
		case <-changed:
		case <-r.ctx.Done():
			return errStopped
		}
	}
}

// tail keeps the end of what ffmpeg complains about.
type tail struct{ b []byte }

func (t *tail) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if len(t.b) > 8<<10 {
		t.b = append(t.b[:0], t.b[len(t.b)-4<<10:]...)
	}
	return len(p), nil
}

// String is the last line.
func (t *tail) String() string {
	s := strings.TrimSpace(string(t.b))
	return s[strings.LastIndexByte(s, '\n')+1:]
}

func (t *tail) after() string {
	if s := t.String(); s != "" {
		return ": " + s
	}
	return ""
}
