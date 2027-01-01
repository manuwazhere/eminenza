package hls

import (
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// resumed opens the ten minutes and goes to a moment of them, as the page does:
// it gives the session and the piece of that moment.
func resumed(t *testing.T, m *Manager, f Film, at time.Duration) (*session, int) {
	t.Helper()
	id, err := m.Open(t.Context(), f, 0)
	if err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	s := m.sessions[id]
	m.mu.Unlock()
	n := s.index.At(s.index.Cuts[0] + at)
	read(t, m, id, n)
	return s, n
}

// locked is ok asked with the lock.
func locked(m *Manager, ok func() bool) func() bool {
	return func() bool { m.mu.Lock(); defer m.mu.Unlock(); return ok() }
}

func has(s *session, from, to int) bool {
	for n := from; n < to; n++ {
		if _, ok := s.pieces[n]; !ok {
			return false
		}
	}
	return true
}

func over(s *session) bool { return s.back != nil && s.back.done }

// Who resumes a film in the middle finds the two minutes before it, made after
// the half minute that follows, and no more than them; the film goes through
// the join without a hole.
func TestTheTwoMinutesBefore(t *testing.T) {
	m, _ := manager(t, Limits{})
	s, n := resumed(t, m, film(t, "ten.mkv"), 5*time.Minute)
	first := s.index.At(s.index.Cuts[n] - 2*time.Minute)
	early := false
	until(t, "the two minutes before", locked(m, func() bool {
		if _, ok := s.pieces[first]; ok && !early {
			early = true
			if ready := s.index.Cuts[s.run.next] - s.index.Cuts[n]; ready < 30*time.Second {
				t.Errorf("begun with %v ready ahead", ready)
			}
		}
		return has(s, first, n)
	}))
	until(t, "one ffmpeg", locked(m, func() bool { return over(s) }))
	if m.Status().Working != 1 {
		t.Errorf("%+v", m.Status())
	}
	m.mu.Lock()
	runs := m.runs
	if has(s, first-1, first) || s.back.err != errEnough {
		t.Errorf("more than two minutes, or an error: %v", s.back.err)
	}
	m.mu.Unlock()
	parts := [][]byte{s.head}
	for i := n - 10; i < n+3; i++ {
		parts = append(parts, read(t, m, s.id, i))
	}
	if m.runs != runs {
		t.Error("ffmpeg began again to go back a minute")
	}
	v, a := times(t, "v", parts...), times(t, "a", parts...)
	if want := int((s.index.Cuts[n+3]-s.index.Cuts[n-10]).Seconds()*25 + .5); len(v) != want {
		t.Errorf("%d frames across the join, want %d", len(v), want)
	}
	for i := 1; i < len(a); i++ {
		if d := a[i] - a[i-1]; d < -0.03 || d > 0.045 {
			t.Errorf("a hole of %.3f s in the sound at %.3f", d, a[i])
		}
	}
}

// Near the beginning there is less to make, and at the beginning nothing.
func TestBeforeTheBeginning(t *testing.T) {
	m, _ := manager(t, Limits{})
	s, n := resumed(t, m, film(t, "ten.mkv"), time.Minute)
	until(t, "the minute before", locked(m, func() bool { return over(s) && has(s, 0, n) }))
	s, _ = resumed(t, m, film(t, "ten.mkv"), 0)
	if s.back != nil {
		t.Error("something before the beginning")
	}
}

// After a jump the pieces that are there already are not made again.
func TestWhatIsThereIsNotMadeAgain(t *testing.T) {
	m, _ := manager(t, Limits{})
	s, n := resumed(t, m, film(t, "ten.mkv"), 4*time.Minute)
	until(t, "three minutes ahead", locked(m, func() bool { return over(s) && s.index.Cuts[s.run.next]-s.index.Cuts[n] > ahead-15*time.Second }))
	to := s.index.At(s.index.Cuts[0] + 8*time.Minute)
	first := s.index.At(s.index.Cuts[to] - before)
	m.mu.Lock()
	s.drop(m, first) // a hole: from there ffmpeg goes over the others
	had := maps.Clone(s.pieces)
	m.unlock()
	read(t, m, s.id, to)
	until(t, "the two minutes before the jump", locked(m, func() bool { return over(s) && has(s, first, to) }))
	m.mu.Lock()
	defer m.mu.Unlock()
	kept := 0
	for i := first; i < to; i++ {
		if p, ok := had[i]; ok {
			kept++
			if s.pieces[i] != p {
				t.Errorf("piece %d made twice", i)
			}
		}
	}
	if kept == 0 || kept == to-first {
		t.Errorf("%d of %d pieces were there: the test says nothing", kept, to-first)
	}
}

// Where they do not fit they are not made; where they just do, the pieces left
// by another place go first, and nothing is made and thrown away in a circle.
func TestBeforeWithLittleSpace(t *testing.T) {
	f := film(t, "ten.mkv")
	minutes := func(n float64) Limits { return Limits{Space: int64(float64(f.File.Size) * n / 10), Viewers: 1} }
	m, _ := manager(t, minutes(3.5))
	s, n := resumed(t, m, f, 5*time.Minute)
	until(t, "a minute ahead", locked(m, func() bool { return s.index.Cuts[s.run.next]-s.index.Cuts[n] > leastAhead-15*time.Second }))
	until(t, "the end of the work before", locked(m, func() bool { return over(s) }))
	if has(s, n-1, n) || s.back.begun {
		t.Error("made without room")
	}

	m, _ = manager(t, minutes(4.2))
	s, _ = resumed(t, m, f, 8*time.Minute)
	until(t, "the first place", locked(m, func() bool { return over(s) }))
	n = s.index.At(s.index.Cuts[0] + 3*time.Minute)
	read(t, m, s.id, n) // back: what is left of the first place is ahead, and useless
	first := s.index.At(s.index.Cuts[n] - before)
	until(t, "the second place", locked(m, func() bool {
		if s.size > m.part() {
			t.Fatalf("%d bytes, the space is %d", s.size, m.part())
		}
		return over(s) && s.index.Cuts[s.run.next]-s.index.Cuts[n] > leastAhead-15*time.Second
	}))
	time.Sleep(200 * time.Millisecond) // the brake asks for room too
	m.mu.Lock()
	defer m.mu.Unlock()
	if !has(s, first, n) {
		t.Error("the two minutes are not there")
	}
}

// Whoever waits for a piece comes first: the work for another person stands
// still, begun or not.
func TestBeforeAfterTheOthers(t *testing.T) {
	m, _ := manager(t, Limits{})
	other, err := m.Open(t.Context(), film(t, "ten.mkv"), 0)
	if err != nil {
		t.Fatal(err)
	}
	waits := func(by int) { m.mu.Lock(); m.sessions[other].waiting[0] += by; m.mu.Unlock() }
	none := func() { m.mu.Lock(); delete(m.sessions[other].waiting, 0); m.mu.Unlock() }
	waits(1)
	s, n := resumed(t, m, film(t, "ten.mkv"), 5*time.Minute)
	until(t, "three minutes ahead", locked(m, func() bool { return s.index.Cuts[s.run.next]-s.index.Cuts[n] > ahead-15*time.Second }))
	time.Sleep(2 * lookAgain)
	if locked(m, func() bool { return s.back.begun })() {
		t.Error("begun while the other waits")
	}
	none()
	hold(t, m, s, other)
	next := func() (n int) { m.mu.Lock(); defer m.mu.Unlock(); return s.back.next }
	time.Sleep(lookAgain) // the piece already let in
	at := next()
	time.Sleep(2 * lookAgain)
	if next() != at {
		t.Error("it goes on while the other waits")
	}
	none()
	until(t, "the two minutes before", locked(m, func() bool { return over(s) && has(s, n-1, n) }))
}

// hold stops the work before the start in the middle: another person waits.
func hold(t *testing.T, m *Manager, s *session, other string) {
	t.Helper()
	for end := time.Now().Add(time.Minute); time.Now().Before(end); time.Sleep(100 * time.Microsecond) {
		if locked(m, func() bool {
			if s.back.begun && !s.back.done {
				m.sessions[other].waiting[0]++
				return true
			}
			return false
		})() {
			return
		}
	}
	t.Fatal("the work before never begins")
}

// The second ffmpeg never outlives its reason: a goodbye, a jump, a page that
// asks for nothing more, the end of Eminenza.
func TestTheSecondFFmpegEnds(t *testing.T) {
	if _, err := exec.LookPath("pgrep"); err != nil {
		t.Skip("no pgrep here")
	}
	for _, why := range []string{"goodbye", "jump", "idle", "place taken", "close"} {
		t.Run(why, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "secondo.mkv")
			copyFile(t, film(t, "ten.mkv").Path, path)
			m, c := manager(t, Limits{})
			other, err := m.Open(t.Context(), film(t, "ten.mkv"), 0)
			if err != nil {
				t.Fatal(err)
			}
			s, _ := resumed(t, m, openFilm(t, path), 5*time.Minute)
			hold(t, m, s, other)
			atWork := func() int {
				out, _ := exec.Command("pgrep", "-f", "ffmpeg.*"+path).Output()
				return len(strings.Fields(string(out)))
			}
			until(t, "two at work", func() bool { return atWork() == 2 })
			left := 0
			switch why {
			case "goodbye":
				m.End(s.id)
			case "jump":
				read(t, m, s.id, 2) // its own work before waits for the other person
				left = 1
			case "idle":
				c.add(idle + time.Second)
				for _, id := range []string{s.id, other} {
					if err := m.Sign(id, true); err != nil {
						t.Fatal(err)
					}
				}
				m.sweep()
			case "place taken":
				c.add(gone + time.Second)
				if err := m.Sign(other, true); err != nil {
					t.Fatal(err)
				}
				m.sweep()
			case "close":
				if err := m.Close(); err != nil {
					t.Fatal(err)
				}
			}
			until(t, "no more at work", func() bool { return atWork() == left })
		})
	}
}

// Who goes back while they are being made has his piece at once, from whoever
// makes it.
func TestBackWhileTheyAreMade(t *testing.T) {
	m, _ := manager(t, Limits{})
	other, err := m.Open(t.Context(), film(t, "ten.mkv"), 0)
	if err != nil {
		t.Fatal(err)
	}
	s, n := resumed(t, m, film(t, "ten.mkv"), 5*time.Minute)
	hold(t, m, s, other)
	m.mu.Lock()
	soon, runs := s.back.next+1, m.runs
	m.mu.Unlock()
	read(t, m, s.id, soon) // on its way, though the other person still waits
	if m.runs != runs {
		t.Error("ffmpeg began again for a piece on its way")
	}
	read(t, m, s.id, n-1) // the last of its block: waited for, and the first ffmpeg stays where it is
	if locked(m, func() bool { return m.runs != runs })() {
		t.Error("the first ffmpeg began again, with the film ready after that piece")
	}
}

// A goodbye while the browser still waits for a piece, or for the head: the
// request ends there. It took the place back, and began an ffmpeg that nobody
// could stop any more.
func TestAGoodbyeWhileAPieceIsWaited(t *testing.T) {
	m, _ := manager(t, Limits{})
	f := film(t, "ten.mkv")
	m.ffmpeg = filepath.Join(t.TempDir(), "ffmpeg")
	if err := os.WriteFile(m.ffmpeg, []byte("#!/bin/sh\nexec sleep 60\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, ask := range map[string]func(id string) error{
		"piece": func(id string) error { _, err := m.Piece(t.Context(), id, 40); return err },
		"head":  func(id string) error { _, err := m.Head(t.Context(), id); return err },
	} {
		id, err := m.Open(t.Context(), f, 0)
		if err != nil {
			t.Fatal(err)
		}
		answer := make(chan error, 1)
		go func() { answer <- ask(id) }()
		time.Sleep(50 * time.Millisecond)
		m.End(id)
		select {
		case err := <-answer:
			if !errors.Is(err, ErrUnknown) {
				t.Errorf("%s: %v", name, err)
			}
		case <-time.After(5 * time.Second):
			t.Errorf("%s: still waiting for a film that is closed", name)
		}
	}
}
