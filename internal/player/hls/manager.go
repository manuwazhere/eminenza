// Package hls prepares films for the browsers that cannot take the file as it
// is: pieces of a few seconds (HLS with fMP4), the picture copied and the
// sound copied or in AAC. The playlist is whole at once; the pieces are made
// by ffmpeg while the film is watched, a few minutes ahead and the two before
// the point where it goes on, and the old ones go away.
//
// Who watches has a session. A session holds one of the few places only while
// it has pieces on the disk or an ffmpeg at work; without its place it is a
// few lines in memory, and the next request takes the place back and starts
// again from there. The page does not have to know.
package hls

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

var (
	// ErrFull is that all the places are taken by people who are watching.
	ErrFull = errors.New("all the places are taken")
	// ErrSpace is that the disk has no room.
	ErrSpace = errors.New("not enough space on the disk")
	// ErrUnknown is a session that is not there, or a piece the film has not.
	ErrUnknown = errors.New("no such film or piece")
	// ErrBroken is a piece that ffmpeg could not make.
	ErrBroken = errors.New("this piece cannot be made")
	// ErrChanged is that the file is not the one the film was opened on:
	// Eminenza replaces a version with a better one by itself.
	ErrChanged = errors.New("the file has been replaced")
	// ErrClosed is that the manager is closing.
	ErrClosed = errors.New("the player is closing")
)

// Refusal is an error with the sentence for the person who watches.
type Refusal struct {
	Text string
	err  error
}

func (r *Refusal) Error() string { return r.err.Error() }
func (r *Refusal) Unwrap() error { return r.err }

// Config is what New needs.
type Config struct {
	// Dir is DATA_DIR/player, never /tmp, which may be in memory. Only files
	// with our names are removed from it.
	Dir     string
	FFmpeg  string
	FFprobe string
	Limits  Limits // zero = DefaultLimits
	// Space, when there is one, is asked at every film that opens, in the
	// place of Limits.Space.
	Space func(context.Context) int64
	Log   *slog.Logger // nil = the default one
}

// Manager holds the sessions.
type Manager struct {
	dir             string
	ffmpeg, ffprobe string
	limits          Limits
	space           func(context.Context) int64
	bytes           atomic.Int64 // limits.Space of now
	log             *slog.Logger
	now             func() time.Time
	free            func(string) (int64, error)

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
	spare  chan struct{} // full while an ffmpeg of before.go lives

	// mu is for all that follows, and for the sessions. It is never held while
	// waiting for ffmpeg or for the disk: what has to be removed goes in trash,
	// and unlock removes it after leaving the lock.
	mu       sync.Mutex
	sessions map[string]*session
	indexes  map[indexKey]Index
	runs     int // ffmpeg begun for who watches
	spares   int // and for what comes before (before.go)
	trash    []string
}

type indexKey struct {
	path  string
	size  int64
	mtime time.Time
	video int
}

type session struct {
	id      string
	film    Film
	info    os.FileInfo // of the file when it was opened
	index   Index
	from    time.Duration // where the page asked to begin
	head    []byte        // the init piece, the same from wherever ffmpeg starts
	pieces  map[int]piece
	size    int64
	given   int      // the last piece given; -1 none
	first   *opening // the first frame, for a browser that wants an IDR; nil until there is one
	run     *run
	back    *run         // makes what is missing before wanted (before.go)
	hollow  map[int]bool // pieces of the index ffmpeg goes over
	tight   bool         // what comes before did not fit, or failed: not again until run begins again, or a place is free
	holding bool         // has one of the places
	paused  bool
	sign    time.Time   // the last time the page showed itself
	request time.Time   // the last time it asked for a piece
	wanted  int         // the last piece it asked for
	waiting map[int]int // pieces somebody is waiting for
	changed chan struct{}
}

type piece struct {
	name string
	size int64
}

const suffix = ".m4s"

var ours = regexp.MustCompile(`^[0-9a-f]{32}-\d+-\d+\.m4s$`)

// New prepares the folder, cleaning what a crash left there.
func New(cfg Config) (*Manager, error) {
	if cfg.Limits == (Limits{}) {
		cfg.Limits = DefaultLimits
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if err := os.MkdirAll(cfg.Dir, 0o700); err != nil {
		return nil, fmt.Errorf("player folder: %w", err)
	}
	m := &Manager{dir: cfg.Dir, ffmpeg: cfg.FFmpeg, ffprobe: cfg.FFprobe, limits: cfg.Limits, space: cfg.Space, log: cfg.Log,
		now: time.Now, free: freeSpace, sessions: map[string]*session{}, indexes: map[indexKey]Index{}, spare: make(chan struct{}, 1)}
	m.bytes.Store(m.limits.Space)
	m.ctx, m.cancel = context.WithCancel(context.Background())
	if err := Clean(m.dir); err != nil {
		return nil, err
	}
	m.wg.Go(func() {
		t := time.NewTicker(sweepEvery)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				m.sweep()
			case <-m.ctx.Done():
				return
			}
		}
	})
	return m, nil
}

// Close stops every ffmpeg, waits for them and removes the pieces.
func (m *Manager) Close() error {
	m.mu.Lock()
	m.cancel()
	for _, s := range m.sessions {
		s.wake()
	}
	m.mu.Unlock()
	m.wg.Wait()
	return Clean(m.dir)
}

// Clean removes the pieces that were left in a folder, and nothing else: with
// the player off nobody calls New, and they would stay there. No folder, no
// error.
func Clean(dir string) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("player folder: %w", err)
	}
	for _, e := range entries {
		if e.Type().IsRegular() && ours.MatchString(e.Name()) {
			if err := os.Remove(filepath.Join(dir, e.Name())); err != nil {
				return fmt.Errorf("clean the player folder: %w", err)
			}
		}
	}
	return nil
}

// unlock leaves the lock, then removes the files that were dropped under it.
func (m *Manager) unlock() {
	trash := m.trash
	m.trash = nil
	m.mu.Unlock()
	for _, name := range trash {
		m.remove(name)
	}
}

func (m *Manager) remove(name string) {
	if err := os.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
		m.log.Warn("player: a piece stays on the disk", "err", err)
	}
}

// Open begins to prepare a film from a moment of it, and gives the id of the
// session. It is for a POST: the pieces, which are GETs, can make ffmpeg start
// again only for who has the id.
func (m *Manager) Open(ctx context.Context, film Film, from time.Duration) (string, error) {
	// Close waits for this too: ffprobe may be at work.
	m.mu.Lock()
	if m.ctx.Err() != nil {
		m.mu.Unlock()
		return "", ErrClosed
	}
	m.wg.Add(1)
	m.mu.Unlock()
	defer m.wg.Done()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(m.ctx, cancel)()

	if m.space != nil {
		if n := m.space(ctx); n > 0 {
			m.bytes.Store(n)
		}
	}
	info, err := os.Stat(film.Path)
	if err != nil {
		return "", fmt.Errorf("open the film: %w", err)
	}
	x, err := m.indexOf(ctx, film, info)
	if err != nil {
		return "", err
	}
	if worst := heaviest(film, x); worst > m.share()/2 {
		return "", &Refusal{"Questo film ha pezzi troppo grandi per essere preparato mentre si guarda.",
			fmt.Errorf("a piece of about %s: %w", gigabytes(worst), ErrNoIndex)}
	}
	free, err := m.free(m.dir)
	if err != nil {
		return "", err
	}
	var raw [16]byte
	_, _ = rand.Read(raw[:]) // never fails, by its documentation
	now := m.now()
	from = min(max(from, 0), x.Duration())
	s := &session{id: hex.EncodeToString(raw[:]), film: film, info: info, index: x, from: from, pieces: map[int]piece{}, hollow: map[int]bool{}, waiting: map[int]int{},
		changed: make(chan struct{}), given: -1, sign: now, request: now, wanted: x.At(x.Cuts[0] + from)}
	m.mu.Lock()
	defer m.unlock()
	if m.ctx.Err() != nil {
		return "", ErrClosed
	}
	if err := m.hold(s, free); err != nil {
		return "", err
	}
	m.forget()
	m.sessions[s.id] = s
	m.begin(s, s.wanted, false)
	return s.id, nil
}

// OpenGOP reports whether jumps in a film may be too much for some devices
// (Index.OpenGOP). For the films that go as they are too.
func (m *Manager) OpenGOP(ctx context.Context, film Film) (bool, error) {
	info, err := os.Stat(film.Path)
	if err != nil {
		return false, fmt.Errorf("open the film: %w", err)
	}
	x, err := m.indexOf(ctx, film, info)
	return x.OpenGOP, err
}

// heaviest guesses the bytes of the longest piece from the mean of the film.
func heaviest(film Film, x Index) int64 {
	return int64(float64(film.File.Size) * x.longest().Seconds() / max(x.Duration().Seconds(), 1))
}

func (m *Manager) indexOf(ctx context.Context, film Film, info os.FileInfo) (Index, error) {
	if film.File.Video == nil {
		return Index{}, fmt.Errorf("open %q: %w", film.Path, ErrNoIndex)
	}
	key := indexKey{film.Path, info.Size(), info.ModTime(), film.Plan.Video}
	m.mu.Lock()
	x, ok := m.indexes[key]
	m.mu.Unlock()
	if ok {
		return x, nil
	}
	x, err := findIndex(ctx, m.ffprobe, film.Path, film.File)
	if err != nil {
		return Index{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.indexes) >= maxSessions {
		clear(m.indexes)
	}
	m.indexes[key] = x
	return x, nil
}

// hold gives s a place: a free one, or the one of a page that is closed, or of
// somebody in pause, who has it back when he goes on. free is the space on the
// disk. Called with the lock.
func (m *Manager) hold(s *session, free int64) error {
	if s.holding {
		return nil
	}
	var victim *session
	held := 0
	for _, o := range m.sessions {
		if !o.holding {
			continue
		}
		held++
		if (o.paused || m.now().Sub(o.sign) >= gone) && (victim == nil || o.request.Before(victim.request)) {
			victim = o
		}
	}
	if held >= m.limits.Viewers && victim == nil {
		return &Refusal{fullText(m.limits.Viewers), ErrFull}
	}
	if held >= m.limits.Viewers {
		free += victim.size
	}
	if need := min(m.share(), s.film.File.Size*5/4) + reserve; free < need {
		return &Refusal{fmt.Sprintf("Sul disco di Eminenza restano %s liberi: per preparare questo film ne servono %s.", gigabytes(free), gigabytes(need)), ErrSpace}
	}
	if held >= m.limits.Viewers {
		m.park(victim)
	}
	s.holding = true
	for _, o := range m.sessions { // who was alone had it all: the oldest pieces go first
		if o != s && o.holding && o.size > m.share() {
			o.makeRoom(m, nil, o.wanted, false)
		}
	}
	return nil
}

// share is the part of one person when everybody is there, now.
func (m *Manager) share() int64 {
	return Limits{Space: m.bytes.Load(), Viewers: m.limits.Viewers}.share()
}

// part is the space of one person now: all of it for who is alone.
func (m *Manager) part() int64 {
	held := 0
	for _, o := range m.sessions {
		if o.holding {
			held++
		}
	}
	if held <= 1 {
		return m.bytes.Load()
	}
	return m.share()
}

// fits is how much of the film the part of one person holds.
func (s *session) fits(m *Manager) time.Duration {
	return time.Duration(float64(m.part()) / float64(max(s.film.File.Size, 1)) * float64(s.index.Duration()))
}

// ahead is how much of the film is prepared beyond what is asked for.
func (s *session) ahead(m *Manager) time.Duration { return aheadIn(s.fits(m)) }

func fullText(viewers int) string {
	switch viewers {
	case 1:
		return "Sta già guardando un'altra persona: riprova fra poco."
	case 2:
		return "Stanno già guardando in due: riprova fra poco."
	case 3:
		return "Stanno già guardando in tre: riprova fra poco."
	}
	return fmt.Sprintf("Stanno già guardando in %d: riprova fra poco.", viewers)
}

// park takes the place away from s, with its ffmpeg and its pieces. Called
// with the lock.
func (m *Manager) park(s *session) {
	s.stop()
	for n := range s.pieces {
		s.drop(m, n)
	}
	s.holding = false
	s.wake()
}

// Sign is the page saying that it is still there, whether it is playing or in
// pause. Once every twenty seconds or so.
func (m *Manager) Sign(id string, playing bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	if !ok {
		return ErrUnknown
	}
	s.sign, s.paused = m.now(), !playing
	return nil
}

// End is the page saying goodbye.
func (m *Manager) End(id string) {
	m.mu.Lock()
	defer m.unlock()
	if s, ok := m.sessions[id]; ok {
		was := m.part()
		m.park(s)
		delete(m.sessions, id)
		m.roomier(was)
	}
}

// sweep takes the place from who is gone, stops the ffmpeg nobody uses and
// forgets the old sessions.
func (m *Manager) sweep() {
	m.mu.Lock()
	defer m.unlock()
	now, was := m.now(), m.part()
	for id, s := range m.sessions {
		switch {
		case now.Sub(s.sign) >= forgotten:
			m.park(s)
			delete(m.sessions, id)
		case s.holding && now.Sub(s.sign) >= gone:
			m.park(s)
		case (s.run.working() || s.back.working()) && now.Sub(s.request) >= idle && len(s.waiting) == 0:
			s.stop()
		}
	}
	m.roomier(was)
}

// forget makes room in memory. Called with the lock.
func (m *Manager) forget() {
	for len(m.sessions) >= maxSessions {
		var oldest *session
		for _, s := range m.sessions {
			if !s.holding && (oldest == nil || s.sign.Before(oldest.sign)) {
				oldest = s
			}
		}
		if oldest == nil {
			return
		}
		delete(m.sessions, oldest.id)
	}
}

// Status is for the Stato page.
type Status struct {
	Viewers int // places taken
	Working int // ffmpeg running
	Bytes   int64
}

// Status counts who is watching.
func (m *Manager) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	var st Status
	for _, s := range m.sessions {
		if s.holding {
			st.Viewers++
		}
		if s.run.working() {
			st.Working++
		}
		if s.back.working() && s.back.begun {
			st.Working++
		}
		st.Bytes += s.size
	}
	return st
}

// Playlist is the one of a session.
func (m *Manager) Playlist(id string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	if !ok {
		return "", ErrUnknown
	}
	s.sign = m.now()
	return s.index.Playlist(s.from), nil
}

// Head waits for the init piece.
func (m *Manager) Head(ctx context.Context, id string) ([]byte, error) {
	free, err := m.free(m.dir)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.unlock()
	s, ok := m.sessions[id]
	if !ok {
		return nil, ErrUnknown
	}
	s.sign = m.now()
	if s.film.OnlyIDR {
		s.given = -1 // this browser asks for it again at every jump, also a short one
	}
	started := false
	for s.head == nil {
		if m.ctx.Err() != nil {
			return nil, ErrClosed
		}
		if m.sessions[id] != s {
			return nil, ErrUnknown
		}
		if s.run == nil || s.run.done {
			if started {
				return nil, s.broken(s.wanted)
			}
			if err := m.hold(s, free); err != nil {
				return nil, err
			}
			m.begin(s, s.wanted, false)
			started = true
		}
		if err := m.wait(ctx, s); err != nil {
			return nil, err
		}
	}
	return s.head, nil
}

// Piece waits for piece n and opens it. The file can be read to its end even
// if the piece is removed in the meantime.
func (m *Manager) Piece(ctx context.Context, id string, n int) (*os.File, error) {
	free, err := m.free(m.dir)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.unlock()
	s, ok := m.sessions[id]
	if !ok || n < 0 || n >= s.index.Len() {
		return nil, ErrUnknown
	}
	now := m.now()
	s.sign, s.request, s.paused = now, now, false
	if err := m.hold(s, free); err != nil {
		return nil, err
	}
	s.wanted = n
	s.waiting[n]++
	s.wake() // the brake looks at wanted
	defer func() {
		if s.waiting[n]--; s.waiting[n] == 0 {
			delete(s.waiting, n)
		}
		s.wake()
	}()
	started, mended := false, false
	var queued time.Time // since when, for the second ffmpeg
	for {
		if p, ok := s.pieces[n]; ok {
			if s.wanted == n {
				m.follow(s, n)
			}
			m.unlock()
			f, err := os.Open(p.name)
			m.mu.Lock()
			if err == nil {
				return f, nil
			}
			if s.pieces[n] == p { // not dropped while we were opening it
				return nil, fmt.Errorf("piece %d: %w", n, err)
			}
			continue
		}
		if m.ctx.Err() != nil {
			return nil, ErrClosed
		}
		if m.sessions[id] != s { // the goodbye came while we waited: an ffmpeg begun now would stay for ever
			return nil, ErrUnknown
		}
		if !s.holding { // somebody took the place while we waited
			if err := m.hold(s, free); err != nil {
				return nil, err
			}
		}
		r := s.run
		working := r != nil && !r.done
		busy := false
		switch {
		case working && n >= r.next && n <= r.next+near:
			// on its way
		case s.back.working() && s.back.begun && n >= s.back.next && n <= s.back.next+near && n < s.back.end:
			// so is this one
		case working && r.urgent && r.next <= r.start && s.waiting[r.start] > 0:
			// Another request has just made ffmpeg jump: its piece first, or two
			// requests would steal it from each other for ever.
		case started:
			return nil, s.broken(n)
		default:
			ok := false
			if !mended {
				ok, busy = m.mend(s, n)
				mended = ok
			}
			if busy && queued.IsZero() {
				queued = time.Now()
			}
			if busy = busy && time.Since(queued) < queue; !ok && !busy {
				m.begin(s, n, true)
				started = true
			}
		}
		if busy {
			err = m.waitAtMost(ctx, s, lookAgain)
		} else {
			err = m.wait(ctx, s)
		}
		if err != nil {
			return nil, err
		}
	}
}

func (s *session) broken(n int) error {
	if s.run != nil && s.run.err != nil {
		return fmt.Errorf("piece %d: %w: %w", n, ErrBroken, s.run.err)
	}
	return fmt.Errorf("piece %d: %w", n, ErrBroken)
}

// wait leaves the lock until something changes in s.
func (m *Manager) wait(ctx context.Context, s *session) error {
	changed := s.changed
	m.unlock()
	defer m.mu.Lock()
	select {
	case <-changed:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-m.ctx.Done():
		return ErrClosed
	}
}

// waitAtMost is wait, for what may change elsewhere.
func (m *Manager) waitAtMost(ctx context.Context, s *session, d time.Duration) error {
	short, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	if err := m.wait(short, s); err != nil && (ctx.Err() != nil || !errors.Is(err, context.DeadlineExceeded)) {
		return err
	}
	return nil
}

// The methods of session are called with the lock.

// stop ends both the ffmpeg.
func (s *session) stop() {
	for _, r := range []*run{s.run, s.back} {
		if r != nil {
			r.cancel()
		}
	}
	s.run, s.back = nil, nil
}

func (s *session) wake() {
	close(s.changed)
	s.changed = make(chan struct{})
}

func (s *session) keep(m *Manager, n int, p piece) {
	s.drop(m, n)
	s.pieces[n] = p
	delete(s.hollow, n)
	s.size += p.size
}

func (s *session) drop(m *Manager, n int) {
	if p, ok := s.pieces[n]; ok {
		m.trash = append(m.trash, p.name)
		s.size -= p.size
		delete(s.pieces, n)
	}
}

func (s *session) waitedBy(n int) bool {
	for w := range s.waiting {
		if n <= w && w <= n+near {
			return true
		}
	}
	return false
}

// guess is how large piece n may be. Half as much again as the mean: the
// scenes are not all alike.
func (s *session) guess(n int) int64 {
	return int64(float64(s.film.File.Size) * s.index.Length(n).Seconds() / max(s.index.Duration().Seconds(), 1) * 1.5)
}

// makeRoom removes pieces until n, which r is going to make, fits in the part
// of one person now, with the piece the other ffmpeg is writing. It says
// whether n fits. spare leaves what is near who watches, and removes nothing if
// that is not enough.
func (s *session) makeRoom(m *Manager, r *run, n int, spare bool) bool {
	over := s.size + s.guess(n) - m.part()
	for _, o := range []*run{s.run, s.back} {
		if o != nil && o != r && !o.done {
			over += o.writing
		}
	}
	if over <= 0 {
		return true
	}
	var out []int
	for _, i := range s.leastUseful(m, n, spare) {
		if over <= 0 {
			break
		}
		over -= s.pieces[i].size
		out = append(out, i)
	}
	if over > 0 && spare {
		return false
	}
	for _, i := range out {
		s.drop(m, i)
		if i < s.wanted && s.index.Cuts[s.wanted]-s.index.Cuts[i] < before {
			s.tight = true // made again, they would only go again
		}
		if i > s.wanted && s.run.working() && s.run != r && i < s.run.next {
			s.run.cancel() // a hole before it: what it makes would be made twice
			s.run = nil
		}
	}
	return over <= 0
}

// leastUseful lists the pieces that may be removed, the first to go first: the
// ones seen more than two minutes ago, the oldest first; the ones too far ahead,
// after going back, and the ones left there by a jump, which ffmpeg will make
// again, the farthest first; then, but not with spare, the last two minutes and
// what is ready ahead.
func (s *session) leastUseful(m *Manager, n int, spare bool) []int {
	recent := s.index.At(s.index.Cuts[s.wanted] - before)
	if s.back.working() {
		recent = min(recent, s.back.first)
	}
	far := s.index.Cuts[s.wanted] + s.ahead(m)
	var old, left, seen, ready []int
	for _, i := range slices.Sorted(maps.Keys(s.pieces)) {
		switch {
		case i < recent:
			old = append(old, i)
		case i < s.wanted:
			if i != n {
				seen = append(seen, i)
			}
		case i <= n || i == s.wanted:
		case s.index.Cuts[i] > far || s.run != nil && i >= s.run.next:
			left = append(left, i)
		default:
			ready = append(ready, i)
		}
	}
	slices.Reverse(left)
	slices.Reverse(ready)
	if spare {
		return append(old, left...)
	}
	return slices.Concat(old, left, seen, ready)
}
