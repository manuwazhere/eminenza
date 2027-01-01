package hls

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// making keeps the count of what is made from now on, looking every
// millisecond: a piece stays much longer. again is how many were made twice.
type making struct {
	stop, ended chan struct{}
	files       map[string]int // the piece of each file
	spares      int            // the most ffmpeg at work before who watches, at once
}

func watch(t *testing.T, m *Manager) *making {
	t.Helper()
	k := &making{stop: make(chan struct{}), ended: make(chan struct{}), files: map[string]int{}}
	go func() {
		defer close(k.ended)
		for {
			m.mu.Lock()
			spares := 0
			for _, s := range m.sessions {
				for n, p := range s.pieces {
					k.files[p.name] = n
				}
				if s.back.working() && s.back.begun {
					spares++
				}
			}
			m.mu.Unlock()
			k.spares = max(k.spares, spares)
			select {
			case <-k.stop:
				return
			case <-time.After(time.Millisecond):
			}
		}
	}()
	return k
}

func (k *making) end() (made, again int) {
	close(k.stop)
	<-k.ended
	seen := map[[2]any]bool{}
	for name, n := range k.files {
		id, _, _ := strings.Cut(filepath.Base(name), "-")
		if key := [2]any{id, n}; seen[key] {
			again++
		} else {
			seen[key] = true
		}
	}
	return len(k.files), again
}

// begun is how many ffmpeg began, for who watches and for what comes before.
func begun(m *Manager) (runs, spares int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.runs, m.spares
}

// enough is whether a minute and a half is ready before piece n, or all there is.
func enough(s *session, n int) bool {
	return has(s, s.index.At(max(s.index.Cuts[n]-90*time.Second, s.index.Cuts[0])), n)
}

// Who goes back little by little, further than the two minutes and down to the
// beginning, always finds the film ready: the first ffmpeg is not touched, and
// nothing is made twice.
func TestItFollowsWhoGoesBack(t *testing.T) {
	m, _ := manager(t, Limits{})
	s, n := resumed(t, m, film(t, "ten.mkv"), 5*time.Minute)
	runs, _ := begun(m)
	k := watch(t, m)
	for ; n >= 0; n-- {
		read(t, m, s.id, n)
		until(t, "a minute and a half ready before", locked(m, func() bool { return enough(s, n) }))
	}
	if now, _ := begun(m); now != runs {
		t.Errorf("the first ffmpeg began again %d times", now-runs)
	}
	if made, again := k.end(); again != 0 {
		t.Errorf("%d of %d pieces made twice", again, made)
	}
}

// Also at once, with nothing ready before, without a pause between the steps:
// the first ffmpeg stays where it is, or nothing would ever be ready.
func TestBackAtOnce(t *testing.T) {
	m, _ := manager(t, Limits{})
	s, n := resumed(t, m, film(t, "ten.mkv"), 5*time.Minute)
	runs, _ := begun(m)
	for i := 1; i <= 25; i++ {
		read(t, m, s.id, n-i)
	}
	if now, _ := begun(m); now != runs {
		t.Errorf("the first ffmpeg began again %d times", now-runs)
	}
}

// In pause for long both ffmpeg are stopped; who then goes back is followed.
func TestItFollowsAfterALongPause(t *testing.T) {
	m, c := manager(t, Limits{})
	s, n := resumed(t, m, film(t, "ten.mkv"), 5*time.Minute)
	until(t, "the two minutes before", locked(m, func() bool { return over(s) }))
	c.add(idle + time.Second)
	if err := m.Sign(s.id, false); err != nil {
		t.Fatal(err)
	}
	m.sweep()
	for range 12 {
		n--
		read(t, m, s.id, n)
	}
	until(t, "a minute and a half ready before", locked(m, func() bool { return enough(s, n) }))
	if m.Status().Working != 0 {
		until(t, "nobody at work", func() bool { return m.Status().Working == 0 })
	}
}

// Watching on, nothing begins: neither with all the space, nor where the oldest
// pieces go to make room.
func TestWatchingOnBeginsNothing(t *testing.T) {
	f := film(t, "ten.mkv")
	for name, l := range map[string]Limits{"all the space": {}, "six minutes": {Space: f.File.Size * 6 / 10, Viewers: 1}} {
		t.Run(name, func(t *testing.T) {
			m, _ := manager(t, l)
			s, n := resumed(t, m, f, 3*time.Minute)
			until(t, "the two minutes before", locked(m, func() bool { return over(s) }))
			runs, spares := begun(m)
			k := watch(t, m)
			for ; n < s.index.Len(); n++ {
				read(t, m, s.id, n)
			}
			time.Sleep(2 * lookAgain)
			if r, b := begun(m); r != runs || b != spares {
				t.Errorf("began: %d for who watches, %d for what comes before", r-runs, b-spares)
			}
			if _, again := k.end(); again != 0 {
				t.Errorf("%d pieces made twice", again)
			}
		})
	}
}

// Who goes elsewhere, where the film is ready, leaves the block that was being
// made: it stops, and nobody else begins.
func TestABlockOfAnotherPlaceStops(t *testing.T) {
	m, _ := manager(t, Limits{})
	other, err := m.Open(t.Context(), film(t, "ten.mkv"), 0)
	if err != nil {
		t.Fatal(err)
	}
	s, _ := resumed(t, m, film(t, "ten.mkv"), 0)
	until(t, "the first minutes", locked(m, func() bool { return has(s, 0, 10) }))
	read(t, m, s.id, s.index.At(s.index.Cuts[0]+8*time.Minute))
	hold(t, m, s, other)
	m.mu.Lock()
	b := s.back
	m.mu.Unlock()
	runs, _ := begun(m)
	read(t, m, s.id, 2)
	until(t, "the end of the block", locked(m, func() bool { return b.done }))
	if now, _ := begun(m); now != runs || locked(m, func() bool { return s.back.working() })() {
		t.Error("something began where all is ready")
	}
}

// What goes first when there is no room: what was seen long ago, then what is
// too far ahead, the farthest first. What is near who watches goes only for a
// piece he needs, never for what comes before.
func TestTheOrderOfWhatGoes(t *testing.T) {
	m := &Manager{limits: Limits{Space: 1000, Viewers: 1}, sessions: map[string]*session{}}
	m.bytes.Store(1000)
	x := Index{End: 1000 * time.Second}
	for at := time.Duration(0); at < x.End; at += 10 * time.Second {
		x.Cuts = append(x.Cuts, at)
	}
	s := &session{index: x, pieces: map[int]piece{}, wanted: 50, run: &run{next: 80}}
	s.film.File.Size = 1000 // it all fits: three minutes ahead
	m.sessions["s"] = s
	for _, n := range []int{10, 11, 37, 38, 49, 50, 51, 68, 69, 79, 85} {
		s.pieces[n] = piece{size: 10}
	}
	if got, want := s.leastUseful(m, 36, true), []int{10, 11, 37, 85, 79, 69}; !slices.Equal(got, want) {
		t.Errorf("for what comes before: %v, want %v", got, want)
	}
	if got, want := s.leastUseful(m, 52, false), []int{10, 11, 37, 85, 79, 69, 38, 49, 68}; !slices.Equal(got, want) {
		t.Errorf("for who watches: %v, want %v", got, want)
	}
	s.back = &run{first: 30} // at work down to there: 37 is just made
	if got, want := s.leastUseful(m, 36, true), []int{10, 11, 85, 79, 69}; !slices.Equal(got, want) {
		t.Errorf("while they are made: %v, want %v", got, want)
	}
	s.back, s.size = nil, 990
	if s.makeRoom(m, s.back, 36, true); len(s.pieces) != 10 || s.run == nil {
		t.Errorf("%d pieces left, want 10, and the first ffmpeg where it is", len(s.pieces))
	}
	s.size = 1100 // not even without all of those
	if s.makeRoom(m, s.back, 36, true) || len(s.pieces) != 10 {
		t.Errorf("%d pieces left: some went for a piece that is not made", len(s.pieces))
	}
}

// With little space the film too far ahead makes room for what comes before, the
// pieces near who watches stay, and nothing is made in a circle. With less than
// that nothing is made at all.
func TestGoingBackWithLittleSpace(t *testing.T) {
	f := film(t, "ten.mkv")
	m, _ := manager(t, Limits{Space: int64(float64(f.File.Size) * .45), Viewers: 1})
	s, n := resumed(t, m, f, 8*time.Minute)
	until(t, "the two minutes before", locked(m, func() bool { return over(s) }))
	k := watch(t, m)
	for ; n >= 0; n-- {
		read(t, m, s.id, n)
		until(t, "a minute and a half ready before", locked(m, func() bool { return enough(s, n) }))
		m.mu.Lock()
		if s.size > m.part() {
			t.Errorf("piece %d: %d bytes, the space is %d", n, s.size, m.part())
		}
		for i := n; i < s.index.Len() && s.index.Cuts[i] <= min(s.index.Cuts[n]+leastAhead, s.index.Cuts[0]+8*time.Minute); i++ {
			if !has(s, i, i+1) {
				t.Errorf("at piece %d, piece %d is gone", n, i)
			}
		}
		m.unlock()
	}
	until(t, "the end of the work", locked(m, func() bool { return !s.back.working() }))
	runs, spares := begun(m)
	time.Sleep(3 * lookAgain)
	if r, b := begun(m); r != runs || b != spares {
		t.Error("something begins again with nobody moving")
	}
	if made, again := k.end(); again != 0 {
		t.Errorf("%d of %d pieces made twice", again, made)
	}

	m, _ = manager(t, Limits{Space: int64(float64(f.File.Size) * .35), Viewers: 1})
	s, n = resumed(t, m, f, 5*time.Minute)
	for i := range 10 {
		read(t, m, s.id, n+i)
	}
	if _, b := begun(m); b != 0 {
		t.Errorf("%d ffmpeg for what does not fit", b)
	}
}

// Two people going back together: one ffmpeg for what comes before in all, each
// in his half of the space.
func TestTwoGoBack(t *testing.T) {
	f := film(t, "ten.mkv")
	m, _ := manager(t, Limits{Space: f.File.Size * 12 / 10, Viewers: 2})
	a, n := resumed(t, m, f, 5*time.Minute)
	b, _ := resumed(t, m, f, 5*time.Minute)
	k := watch(t, m)
	for ; n >= 0; n-- {
		for _, s := range []*session{a, b} {
			read(t, m, s.id, n)
			if locked(m, func() bool { return s.size > m.share() })() {
				t.Errorf("piece %d: more than half of the space", n)
			}
		}
		until(t, "a minute and a half ready before both", locked(m, func() bool { return enough(a, n) && enough(b, n) }))
	}
	if _, again := k.end(); again != 0 || k.spares != 1 {
		t.Errorf("%d pieces made twice, %d ffmpeg at once before who watches", again, k.spares)
	}
}

// A film closed while a block further back is made leaves no ffmpeg.
func TestClosedWhileItFollows(t *testing.T) {
	if _, err := exec.LookPath("pgrep"); err != nil {
		t.Skip("no pgrep here")
	}
	for _, why := range []string{"goodbye", "close"} {
		t.Run(why, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "secondo.mkv")
			copyFile(t, film(t, "ten.mkv").Path, path)
			m, _ := manager(t, Limits{})
			other, err := m.Open(t.Context(), film(t, "ten.mkv"), 0)
			if err != nil {
				t.Fatal(err)
			}
			s, n := resumed(t, m, openFilm(t, path), 5*time.Minute)
			until(t, "the two minutes before", locked(m, func() bool { return over(s) }))
			read(t, m, s.id, n-10)
			hold(t, m, s, other)
			atWork := func() int {
				out, _ := exec.Command("pgrep", "-f", "ffmpeg.*"+path).Output()
				return len(strings.Fields(string(out)))
			}
			until(t, "two at work", func() bool { return atWork() == 2 })
			if why == "close" {
				if err := m.Close(); err != nil {
					t.Fatal(err)
				}
			} else {
				m.End(s.id)
			}
			until(t, "nobody at work", func() bool { return atWork() == 0 })
			if locked(m, func() bool { return m.sessions[s.id] != nil && why == "goodbye" || s.back.working() })() {
				t.Error("the work before goes on")
			}
		})
	}
}

// A piece of the index the film does not have is looked for once.
func TestAPieceThatIsNotThere(t *testing.T) {
	m, _ := manager(t, Limits{})
	f := film(t, "ten.mkv")
	if _, err := m.Open(t.Context(), f, 0); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	for key, x := range m.indexes {
		i := x.At(x.Cuts[0] + 4*time.Minute + 5*time.Second) // no keyframe in its last three seconds
		x.Cuts = slices.Insert(slices.Clone(x.Cuts), i+1, x.Cuts[i]+11*time.Second)
		m.indexes[key] = x
	}
	m.mu.Unlock()
	s, _ := resumed(t, m, f, 5*time.Minute)
	until(t, "the two minutes before", locked(m, func() bool { return over(s) }))
	_, spares := begun(m)
	time.Sleep(3 * lookAgain)
	if _, now := begun(m); now != spares || spares > 5 || len(s.hollow) != 1 {
		t.Errorf("%d ffmpeg, then %d; %d pieces not there", spares, now, len(s.hollow))
	}
}

// Two going back quickly together, before anything is made there: they take
// turns with the ffmpeg of before, the first ones stay where they are, and
// nothing is made twice.
func TestTwoGoBackAtOnce(t *testing.T) {
	f := film(t, "ten.mkv")
	m, _ := manager(t, Limits{Space: f.File.Size * 4, Viewers: 2})
	a, n := resumed(t, m, f, 6*time.Minute)
	b, _ := resumed(t, m, f, 6*time.Minute)
	runs, _ := begun(m)
	k := watch(t, m)
	var wg sync.WaitGroup
	for _, s := range []*session{a, b} {
		wg.Go(func() {
			for i := 1; i <= 10; i++ {
				p, err := m.Piece(t.Context(), s.id, n-i)
				if err != nil {
					t.Errorf("piece %d: %v", n-i, err)
					return
				}
				p.Close()
				time.Sleep(10 * time.Millisecond)
			}
		})
	}
	wg.Wait()
	until(t, "a minute and a half ready before both", locked(m, func() bool { return enough(a, n-10) && enough(b, n-10) }))
	if now, _ := begun(m); now != runs {
		t.Errorf("the first ffmpeg began again %d times", now-runs)
	}
	if made, again := k.end(); again != 0 || k.spares != 1 {
		t.Errorf("%d of %d pieces made twice, %d ffmpeg at once before who watches", again, made, k.spares)
	}
}

// besides has the ffmpeg of before at work for a, who asks for nothing, and b
// about to ask for the piece it gives, which is missing.
func besides(t *testing.T, m *Manager) (a, b *session, n int) {
	t.Helper()
	f := film(t, "ten.mkv")
	b, n = resumed(t, m, f, 6*time.Minute)
	until(t, "the two minutes before", locked(m, func() bool { return over(b) && enough(b, n) }))
	a, _ = resumed(t, m, f, 8*time.Minute)
	hold(t, m, a, b.id)
	m.mu.Lock()
	defer m.mu.Unlock()
	return a, b, b.readyFrom(n) - 1
}

// Who waits takes the ffmpeg of before from who is in pause; that one asks for
// nothing more, and has his two minutes all the same, later.
func TestInPauseItWaitsForItsTurn(t *testing.T) {
	m, _ := manager(t, Limits{})
	a, b, n := besides(t, m)
	runs, _ := begun(m)
	k := watch(t, m)
	read(t, m, b.id, n)
	if now, _ := begun(m); now != runs {
		t.Error("the first ffmpeg began again")
	}
	m.mu.Lock()
	delete(b.waiting, 0)
	m.mu.Unlock()
	until(t, "the two minutes before both", locked(m, func() bool {
		return over(a) && has(a, a.index.At(a.index.Cuts[a.wanted]-before), a.wanted) && enough(b, n)
	}))
	if _, again := k.end(); again != 0 || k.spares != 1 {
		t.Errorf("%d pieces made twice, %d ffmpeg at once before who watches", again, k.spares)
	}
}

// The turn is not waited for without end: the piece of the other may not come.
func TestTheTurnThatDoesNotCome(t *testing.T) {
	m, _ := manager(t, Limits{})
	a, b, n := besides(t, m)
	m.mu.Lock()
	a.back.cancel()
	stuck := *a.back
	a.back = &stuck
	a.waiting[stuck.end-1]++
	runs := m.runs
	m.mu.Unlock()
	read(t, m, b.id, n)
	if now, _ := begun(m); now != runs+1 {
		t.Errorf("the first ffmpeg began %d times, want 1", now-runs)
	}
}

// A second person takes half of the space, and the pieces before go; when he
// leaves they are made again.
func TestTheRoomComesBack(t *testing.T) {
	f := film(t, "ten.mkv")
	m, _ := manager(t, Limits{Space: f.File.Size * 48 / 100, Viewers: 2})
	s, n := resumed(t, m, f, 5*time.Minute)
	until(t, "the two minutes before", locked(m, func() bool { return over(s) && enough(s, n) }))
	for range 12 {
		n++
		read(t, m, s.id, n)
	}
	other, err := m.Open(t.Context(), f, 0)
	if err != nil {
		t.Fatal(err)
	}
	until(t, "no room before", locked(m, func() bool { return s.tight }))
	m.End(other)
	runs, _ := begun(m)
	for range 15 {
		n--
		read(t, m, s.id, n)
		until(t, "a minute and a half ready before", locked(m, func() bool { return enough(s, n) }))
	}
	until(t, "the end of the work", locked(m, func() bool { return !s.back.working() }))
	_, spares := begun(m)
	time.Sleep(3 * lookAgain)
	if r, b := begun(m); r != runs || b != spares {
		t.Errorf("the first ffmpeg began again %d times, the other %d with nobody moving", r-runs, b-spares)
	}
}

// A piece that was there, and goes while ffmpeg is over it, is not one the film
// does not have; and one that comes is not either.
func TestAPieceThatGoesIsNotHollow(t *testing.T) {
	m, _ := manager(t, Limits{})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	b := &run{start: 5, next: 5, end: 9, spare: true, begun: true, ctx: ctx, cancel: cancel}
	s := &session{back: b, pieces: map[int]piece{5: {name: filepath.Join(t.TempDir(), "5")}}, hollow: map[int]bool{8: true}, changed: make(chan struct{})}
	if there, err := m.admitSpare(s, b, 5); !there || err != nil {
		t.Fatalf("%v, %v", there, err)
	}
	m.mu.Lock()
	s.drop(m, 5)
	m.unlock()
	if _, err := m.admitSpare(s, b, 7); !errors.Is(err, errStopped) {
		t.Fatal(err)
	}
	if s.hollow[5] || !s.hollow[6] {
		t.Errorf("not there: %v, want 6 and not 5", s.hollow)
	}
	s.keep(m, 8, piece{})
	if s.hollow[8] {
		t.Error("piece 8 is there")
	}
}
