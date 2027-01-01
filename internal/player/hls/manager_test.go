package hls

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/player/plan"
	"github.com/manuwazhere/eminenza/internal/player/probe"
)

// The films are made once, with uneven keyframes and B-frames, as the real
// ones: a minute, and ten minutes of the same.
var films struct {
	sync.Once
	dir             string
	ffmpeg, ffprobe string
	err             error
}

func TestMain(m *testing.M) {
	if os.Getenv("HLS_TEST_ORPHAN") != "" {
		orphanMain()
		return
	}
	code := m.Run()
	if films.dir != "" {
		_ = os.RemoveAll(films.dir)
	}
	os.Exit(code)
}

func makeFilms() {
	f := &films
	if f.ffmpeg, f.err = exec.LookPath("ffmpeg"); f.err != nil {
		return
	}
	if f.ffprobe, f.err = exec.LookPath("ffprobe"); f.err != nil {
		return
	}
	if f.dir, f.err = os.MkdirTemp("", "hls-films-"); f.err != nil {
		return
	}
	minute, ten := filepath.Join(f.dir, "minute.mkv"), filepath.Join(f.dir, "ten.mkv")
	for _, args := range [][]string{
		{"-f", "lavfi", "-i", "testsrc2=s=320x180:r=25:d=60", "-f", "lavfi", "-i", "sine=d=60:r=48000,aformat=channel_layouts=5.1(side)",
			"-c:v", "libx264", "-preset", "veryfast", "-bf", "3", "-pix_fmt", "yuv420p", "-x264-params", "keyint=250:scenecut=0",
			"-force_key_frames", "3.32,4.12,17.72,31.2,31.92,55.52", "-c:a", "ac3", "-metadata:s:a:0", "language=ita", minute},
		{"-stream_loop", "9", "-i", minute, "-map", "0", "-c", "copy", ten},
		{"-i", minute, "-map", "0", "-c:v", "copy", "-c:a", "aac", "-ac", "2", filepath.Join(f.dir, "minute.ts")},
		{"-i", minute, "-map", "0", "-c", "copy", filepath.Join(f.dir, "minute.mp4")},
	} {
		if out, err := exec.Command(f.ffmpeg, append([]string{"-v", "error"}, args...)...).CombinedOutput(); err != nil {
			f.err = fmt.Errorf("ffmpeg: %w: %s", err, out)
			return
		}
	}
}

func film(t *testing.T, name string) Film {
	t.Helper()
	films.Do(makeFilms)
	if errors.Is(films.err, exec.ErrNotFound) {
		t.Skip("no ffmpeg here")
	}
	if films.err != nil {
		t.Fatal(films.err)
	}
	return openFilm(t, filepath.Join(films.dir, name))
}

func openFilm(t *testing.T, path string) Film {
	t.Helper()
	f, err := probe.Prober{Path: films.ffprobe}.File(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	p := plan.Plan{Mode: plan.Audio, Video: f.Video.Index, Audio: f.Audio[0].Index, Layout: "5.1"}
	if f.Audio[0].Codec == "aac" {
		p.Mode, p.Layout = plan.Remux, ""
	}
	return Film{Path: path, File: f, Plan: p}
}

// clock is a time the test moves.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func manager(t *testing.T, l Limits) (*Manager, *clock) {
	t.Helper()
	films.Do(makeFilms)
	m, err := New(Config{Dir: filepath.Join(t.TempDir(), "player"), FFmpeg: films.ffmpeg, FFprobe: films.ffprobe, Limits: l, Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	c := &clock{t: time.Now()}
	m.now = c.now
	t.Cleanup(func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
		left, _ := os.ReadDir(m.dir)
		if len(left) > 0 {
			t.Errorf("%d files left in the folder", len(left))
		}
	})
	return m, c
}

func read(t *testing.T, m *Manager, id string, n int) []byte {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	f, err := m.Piece(ctx, id, n)
	if err != nil {
		t.Fatalf("piece %d: %v", n, err)
	}
	defer f.Close()
	b, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// times lists the times of a kind of stream in a stretch of film.
func times(t *testing.T, kind string, parts ...[]byte) []float64 {
	t.Helper()
	path := filepath.Join(t.TempDir(), "x.mp4")
	if err := os.WriteFile(path, bytes.Join(parts, nil), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(films.ffprobe, "-v", "error", "-select_streams", kind, "-show_entries", "packet=pts_time", "-of", "csv=p=0", path).CombinedOutput()
	if err != nil {
		t.Fatalf("ffprobe: %v: %s", err, out)
	}
	var l []float64
	for _, s := range strings.Fields(string(out)) {
		x, err := strconv.ParseFloat(strings.TrimSuffix(s, ","), 64)
		if err != nil {
			t.Fatalf("ffprobe says %q", s)
		}
		l = append(l, x)
	}
	return l
}

// The pieces, made in order or by jumping about, are the film: every frame
// once, every piece at the time the playlist says.
func TestThePiecesAreTheFilm(t *testing.T) {
	for _, name := range []string{"minute.mkv", "minute.mp4", "minute.ts"} {
		for _, order := range []string{"in order", "at random"} {
			t.Run(name+" "+order, func(t *testing.T) {
				m, _ := manager(t, Limits{})
				id, err := m.Open(t.Context(), film(t, name), 0)
				if err != nil {
					t.Fatal(err)
				}
				head, err := m.Head(t.Context(), id)
				if err != nil {
					t.Fatal(err)
				}
				x := m.sessions[id].index
				todo := make([]int, x.Len())
				for i := range todo {
					todo[i] = i
				}
				if order == "at random" {
					rand.Shuffle(len(todo), func(i, j int) { todo[i], todo[j] = todo[j], todo[i] })
				}
				all := make([][]byte, x.Len())
				for _, n := range todo {
					all[n] = read(t, m, id, n)
					// Not with ffprobe, which moves all the times of such a file.
					var at []time.Duration
					if err := split(io.MultiReader(bytes.NewReader(head), bytes.NewReader(all[n])), 0, func([]byte) error { return nil },
						func(f fragment) (io.Writer, error) {
							if f.onKey {
								at = append(at, f.at)
							}
							return nil, nil
						}); err != nil {
						t.Fatal(err)
					}
					if want := x.Cuts[n] - x.Cuts[0] + Lead; len(at) == 0 || (at[0]-want).Abs() > 2*time.Millisecond {
						t.Errorf("piece %d (%v) begins at %v, the playlist says %v", n, todo, at, want)
					}
				}
				v := times(t, "v", append([][]byte{head}, all...)...)
				if len(v) != 1500 {
					t.Errorf("%d frames, want 1500", len(v))
				}
				a := times(t, "a", append([][]byte{head}, all...)...)
				twice := -0.03
				if name == "minute.ts" { // copied from where the jump lands, a little before: the same sound twice
					twice = -0.6
				}
				for i := 1; i < len(a); i++ {
					// 21 milliseconds each, less or a little more where two runs meet.
					if d := a[i] - a[i-1]; d < twice || d > 0.045 {
						t.Errorf("a hole of %.3f s in the sound at %.3f", d, a[i])
					}
				}
			})
		}
	}
}

func until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for range 6000 { // a minute: under the whole of the checks ffmpeg may have little of the machine
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("never: %s", what)
}

// The brake: three minutes ahead of who watches, and there it stays.
func TestTheBrake(t *testing.T) {
	m, _ := manager(t, Limits{})
	id, err := m.Open(t.Context(), film(t, "ten.mkv"), 0)
	if err != nil {
		t.Fatal(err)
	}
	s := m.sessions[id]
	made := func() time.Duration {
		m.mu.Lock()
		defer m.mu.Unlock()
		return s.index.Cuts[min(s.run.next, s.index.Len()-1)]
	}
	for _, n := range []int{0, 10} {
		read(t, m, id, n)
		limit := s.index.Cuts[n] + ahead
		until(t, "three minutes ahead", func() bool { return made() >= limit-15*time.Second })
		time.Sleep(300 * time.Millisecond)
		if got := made(); got > limit+15*time.Second {
			t.Errorf("at piece %d: made up to %v, the limit is %v", n, got, limit)
		}
		if m.Status().Working != 1 {
			t.Error("the ffmpeg that waits is not there")
		}
	}
}

// The space is never passed, whatever is asked for, and a piece that was thrown
// away is made again. Who is alone has all of it; when a second person comes it
// is half, and the oldest pieces go (message 662).
func TestTheSpace(t *testing.T) {
	f := film(t, "ten.mkv")
	limits := Limits{Space: f.File.Size / 2, Viewers: 2}
	m, _ := manager(t, limits)
	id, err := m.Open(t.Context(), f, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{0, 1, 2, 3, 20, 40, 60, 5, 6, 7, 0} {
		if n >= m.sessions[id].index.Len() {
			t.Fatal("the film is shorter than thought")
		}
		read(t, m, id, n)
		time.Sleep(50 * time.Millisecond)
		var onDisk int64
		entries, err := os.ReadDir(m.dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if info, err := e.Info(); err == nil {
				onDisk += info.Size()
			}
		}
		if onDisk > limits.Space {
			t.Errorf("after piece %d: %d bytes on the disk, the space is %d", n, onDisk, limits.Space)
		}
	}
	size := func() int64 {
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.sessions[id].size
	}
	for n := 0; n < 40 && size() <= limits.share(); n++ {
		read(t, m, id, n)
	}
	if size() <= limits.share() {
		t.Fatalf("alone: %d bytes, never more than the share %d", size(), limits.share())
	}
	if _, err := m.Open(t.Context(), f, 0); err != nil {
		t.Fatal(err)
	}
	// A piece that ffmpeg was writing may still come: the next one makes room for it.
	until(t, "the half of the space with a second person", func() bool { return size() <= limits.share() })
}

// The space of the settings counts from the film opened next.
func TestTheSpaceOfTheSettings(t *testing.T) {
	m, _ := manager(t, Limits{Space: 1 << 30, Viewers: 2})
	m.space = func(context.Context) int64 { return 6 << 30 }
	if _, err := m.Open(t.Context(), film(t, "ten.mkv"), 0); err != nil || m.share() != 3<<30 {
		t.Errorf("the share is %d, %v", m.share(), err)
	}
}

// What is prepared ahead is shortened only where the space is little, never
// under a minute, and what is behind is what is left.
func TestBehind(t *testing.T) {
	for _, c := range []struct {
		gib, mbit float64
		want      int
	}{{4, 8, 68}, {4, 12, 44}, {4, 35, 13}, {1, 35, 3}, {1.5, 35, 5}, {1, 200, 0}} {
		if got := int(Behind(int64(c.gib*(1<<30)), c.mbit*1e6/8).Minutes()); got != c.want {
			t.Errorf("%v GiB at %v Mbit/s: %d minutes, want %d", c.gib, c.mbit, got, c.want)
		}
	}
}

func TestThePlaces(t *testing.T) {
	m, c := manager(t, Limits{Space: 1 << 30, Viewers: 2})
	f := film(t, "ten.mkv")
	open := func() (string, error) { return m.Open(t.Context(), f, 0) }
	must := func() string {
		t.Helper()
		id, err := open()
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	a, b := must(), must()
	_, err := open()
	var no *Refusal
	if !errors.Is(err, ErrFull) || !errors.As(err, &no) || no.Text != "Stanno già guardando in due: riprova fra poco." {
		t.Fatalf("the third: %v", err)
	}
	// One goes in pause: the place is his until somebody needs it.
	read(t, m, a, 0)
	if err := m.Sign(a, false); err != nil {
		t.Fatal(err)
	}
	if st := m.Status(); st.Viewers != 2 {
		t.Errorf("in pause: %+v", st)
	}
	third := must()
	if st := m.Status(); st.Viewers != 2 {
		t.Errorf("after the third: %+v", st)
	}
	// Back from the pause with everybody watching: a clear no, not an error of
	// the film; then a place is free, and he goes on from where he was.
	if _, err := m.Piece(t.Context(), a, 1); !errors.Is(err, ErrFull) {
		t.Errorf("back from the pause: %v", err)
	}
	m.End(third)
	read(t, m, a, 1)
	// b's page is closed without a word: a minute later the place is free.
	c.add(40 * time.Second)
	read(t, m, a, 2)
	if _, err := open(); !errors.Is(err, ErrFull) {
		t.Errorf("after 40 seconds: %v", err)
	}
	c.add(30 * time.Second)
	fourth := must()
	if err := m.Sign(b, true); err != nil {
		t.Errorf("b is forgotten too soon: %v", err)
	}
	if _, err := m.Piece(t.Context(), b, 0); !errors.Is(err, ErrFull) {
		t.Errorf("b comes back: %v", err)
	}
	// The sweep, without anybody asking.
	c.add(2 * time.Minute)
	m.sweep()
	until(t, "nobody left", func() bool { return m.Status() == Status{} })
	read(t, m, fourth, 3) // and yet he can go on
	c.add(13 * time.Hour)
	m.sweep()
	if _, err := m.Piece(t.Context(), fourth, 3); !errors.Is(err, ErrUnknown) {
		t.Errorf("the day after: %v", err)
	}
}

func TestAnIdleFFmpegIsStopped(t *testing.T) {
	m, c := manager(t, Limits{})
	id, err := m.Open(t.Context(), film(t, "ten.mkv"), 0)
	if err != nil {
		t.Fatal(err)
	}
	read(t, m, id, 0)
	c.add(3 * time.Minute)
	if err := m.Sign(id, false); err != nil { // in pause, and the page is there
		t.Fatal(err)
	}
	m.sweep()
	if st := m.Status(); st.Working != 0 || st.Viewers != 1 || st.Bytes == 0 {
		t.Errorf("got %+v", st)
	}
	read(t, m, id, 1)
	read(t, m, id, 50)
}

func TestTheDiskIsFull(t *testing.T) {
	m, _ := manager(t, Limits{})
	m.free = func(string) (int64, error) { return reserve + 1000, nil }
	_, err := m.Open(t.Context(), film(t, "minute.mkv"), 0)
	var no *Refusal
	if !errors.Is(err, ErrSpace) || !errors.As(err, &no) || !strings.HasPrefix(no.Text, "Sul disco di Eminenza restano 0,5 GB liberi") {
		t.Errorf("got %v", err)
	}

	// Somebody else fills it while the film goes on.
	var free atomic.Int64
	free.Store(1 << 40)
	m, _ = manager(t, Limits{})
	m.free = func(string) (int64, error) { return free.Load(), nil }
	id, err := m.Open(t.Context(), film(t, "ten.mkv"), 0)
	if err != nil {
		t.Fatal(err)
	}
	read(t, m, id, 0)
	free.Store(reserve - 1)
	_, err = m.Piece(t.Context(), id, 60)
	if !errors.Is(err, ErrSpace) || !errors.As(err, &no) || !strings.Contains(no.Text, "quasi pieno") {
		t.Errorf("in the middle: %v", err)
	}
}

// Eminenza puts a better version in the place of the file.
func TestTheFileChanges(t *testing.T) {
	base := film(t, "ten.mkv")
	path := filepath.Join(t.TempDir(), "film.mkv")
	copyFile(t, base.Path, path)
	m, _ := manager(t, Limits{Space: base.File.Size / 2, Viewers: 2})
	id, err := m.Open(t.Context(), openFilm(t, path), 0)
	if err != nil {
		t.Fatal(err)
	}
	read(t, m, id, 0)
	copyFile(t, base.Path, path+".new")
	if err := os.Rename(path+".new", path); err != nil {
		t.Fatal(err)
	}
	read(t, m, id, 1) // the ffmpeg at work has the old one open
	_, err = m.Piece(t.Context(), id, 50)
	var no *Refusal
	if !errors.Is(err, ErrChanged) || !errors.As(err, &no) || !strings.Contains(no.Text, "ricarica la pagina") {
		t.Errorf("a jump on another file: %v", err)
	}
}

// The kernel ends an ffmpeg because the memory is over: the film goes on.
func TestAnFFmpegKilled(t *testing.T) {
	if _, err := exec.LookPath("pgrep"); err != nil {
		t.Skip("no pgrep here")
	}
	path := filepath.Join(t.TempDir(), "ucciso.mkv")
	copyFile(t, film(t, "ten.mkv").Path, path)
	m, _ := manager(t, Limits{})
	id, err := m.Open(t.Context(), openFilm(t, path), 0)
	if err != nil {
		t.Fatal(err)
	}
	read(t, m, id, 0)
	out, err := exec.Command("pgrep", "-f", "ffmpeg.*"+path).Output() // whole: the same test may be running with -race beside this one
	if err != nil {
		t.Fatalf("the ffmpeg is not there: %v", err)
	}
	pid := strings.TrimSpace(string(out))
	if runtime.GOOS == "linux" {
		if b, err := os.ReadFile("/proc/" + pid + "/oom_score_adj"); err != nil || strings.TrimSpace(string(b)) != "1000" {
			t.Errorf("the first to go: %q, %v", b, err)
		}
	}
	if out, err := exec.Command("kill", "-9", pid).CombinedOutput(); err != nil {
		t.Fatalf("kill: %v: %s", err, out)
	}
	for n := 1; n < 60; n += 12 {
		read(t, m, id, n)
	}
}

func TestOpenGOP(t *testing.T) {
	base := film(t, "minute.mkv")
	m, _ := manager(t, Limits{})
	for params, want := range map[string]bool{"keyint=50:open-gop=1:scenecut=0": true, "keyint=50:scenecut=0": false} {
		for _, name := range []string{"x.mkv", "x.ts"} { // by jumps, and read whole
			path := filepath.Join(t.TempDir(), name)
			if out, err := exec.Command(films.ffmpeg, "-v", "error", "-i", base.Path, "-t", "20", "-c:v", "libx264", "-preset", "veryfast", "-bf", "3",
				"-x264-params", params, "-c:a", "copy", path).CombinedOutput(); err != nil {
				t.Fatalf("%v: %s", err, out)
			}
			if got, err := m.OpenGOP(t.Context(), openFilm(t, path)); err != nil || got != want {
				t.Errorf("%s, %s: %v, %v", params, name, got, err)
			}
		}
	}
	for _, name := range []string{"minute.mkv", "minute.mp4", "minute.ts"} {
		if got, err := m.OpenGOP(t.Context(), film(t, name)); err != nil || got {
			t.Errorf("%s: %v, %v", name, got, err)
		}
	}
}

// After a jump, and only then, the frames that want the piece before are not
// there; all the others are, at the same time and with the same bytes.
func TestAPieceAfterAJump(t *testing.T) {
	path := filepath.Join(t.TempDir(), "aperto.mkv")
	if out, err := exec.Command(films.ffmpeg, "-v", "error", "-i", film(t, "minute.mkv").Path, "-c:v", "libx264", "-preset", "veryfast", "-bf", "3",
		"-x264-params", "keyint=50:open-gop=1:scenecut=0", "-c:a", "copy", path).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	m, _ := manager(t, Limits{})
	id, err := m.Open(t.Context(), openFilm(t, path), 0)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _ = m.Serve(w, r, id, r.URL.Path[1:]) }))
	defer srv.Close()
	get := func(name string) []byte {
		t.Helper()
		resp, err := http.Get(srv.URL + "/" + name)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("%s: %d, %v", name, resp.StatusCode, err)
		}
		return b
	}
	head := get("init.mp4")
	get("0.m4s")
	if !bytes.Equal(get("1.m4s"), read(t, m, id, 1)) {
		t.Error("a piece after the one before it is changed")
	}
	for _, n := range []int{5, 3, 7} {
		plain, jumped := read(t, m, id, n), get(strconv.Itoa(n)+".m4s")
		before, after := frames(t, head, plain), frames(t, head, jumped)
		leading := 0
		for _, f := range before[1:] {
			if f.pts >= before[0].pts {
				break
			}
			leading++
		}
		if leading == 0 {
			t.Fatalf("piece %d has no such frames: the test proves nothing", n)
		}
		want := append(slices.Clone(before[:1]), before[1+leading:]...)
		if !slices.Equal(after, want) {
			t.Errorf("piece %d: %d frames of %d, want %d\n%v\n%v", n, len(after), len(before), len(want), after[:4], want[:4])
		}
		if a, b := times(t, "a", head, jumped), times(t, "a", head, plain); !slices.Equal(a, b) {
			t.Errorf("piece %d: the sound is changed", n)
		}
	}
}

// For the browser that wants an IDR: one in every piece, also after a
// jump; the time never goes back, there is no
// hole in the picture, and the frames that are lost are few.
func TestOnlyIDR(t *testing.T) {
	path := filepath.Join(t.TempDir(), "aperto.mkv")
	if out, err := exec.Command(films.ffmpeg, "-v", "error", "-i", film(t, "minute.mkv").Path, "-c:v", "libx264", "-preset", "ultrafast", "-bf", "3", "-b:v", "12M", "-minrate", "12M", "-maxrate", "12M", "-bufsize", "12M",
		"-x264-params", "nal-hrd=cbr:keyint=50:open-gop=1:scenecut=0", "-c:a", "copy", path).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	m, _ := manager(t, Limits{})
	f := openFilm(t, path)
	f.OnlyIDR = true
	id, err := m.Open(t.Context(), f, 0)
	if err != nil {
		t.Fatal(err)
	}
	get := func(name string) []byte {
		t.Helper()
		w := httptest.NewRecorder()
		if err := m.Serve(w, httptest.NewRequest("GET", "/", nil), id, name); err != nil {
			t.Fatal(name, err)
		}
		return w.Body.Bytes()
	}
	head := get("init.mp4")
	var all [][]byte
	last := m.sessions[id].index.Len()
	for n := range last {
		all = append(all, get(strconv.Itoa(n)+".m4s"))
	}
	idrs := func(parts ...[]byte) int {
		t.Helper()
		file := filepath.Join(t.TempDir(), "x.mp4")
		if err := os.WriteFile(file, bytes.Join(append([][]byte{head}, parts...), nil), 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := exec.Command(films.ffmpeg, "-v", "error", "-i", file, "-map", "0:v", "-c", "copy", "-bsf:v", "h264_mp4toannexb,filter_units=pass_types=5", "-f", "h264", "-").Output()
		if err != nil {
			t.Fatal(err)
		}
		return bytes.Count(out, []byte{0, 0, 1, 0x65})
	}
	if n := idrs(all...); n != last {
		t.Errorf("%d IDR in the whole film", n)
	}
	v := times(t, "v", append([][]byte{head}, all...)...)
	if len(v) < 1500-3*last || len(v) > 1500+10 {
		t.Errorf("%d frames of 1500", len(v))
	}
	slices.Sort(v)
	for i := 1; i < len(v); i++ {
		if v[i]-v[i-1] > 0.09 {
			t.Errorf("a hole of %.3f s at %.3f", v[i]-v[i-1], v[i])
		}
	}
	for _, n := range []int{3, 7} {
		get("init.mp4") // what this browser does at every jump
		if n := idrs(get(strconv.Itoa(n) + ".m4s")); n != 1 {
			t.Errorf("after a jump: %d IDR", n)
		}
	}
	if n := idrs(get("8.m4s")); n != 1 {
		t.Errorf("right after: %d IDR", n)
	}
}

type frame struct{ pts, dts, hash string }

// frames lists the frames of a stretch, each with a sum of its bytes.
func frames(t *testing.T, parts ...[]byte) []frame {
	t.Helper()
	path := filepath.Join(t.TempDir(), "x.mp4")
	if err := os.WriteFile(path, bytes.Join(parts, nil), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(films.ffmpeg, "-v", "error", "-copyts", "-i", path, "-map", "0:v", "-c", "copy", "-f", "framehash", "-hash", "md5", "-").CombinedOutput()
	if err != nil {
		t.Fatalf("ffmpeg: %v: %s", err, out)
	}
	var l []frame
	for _, line := range strings.Split(string(out), "\n") {
		if f := strings.Split(line, ","); len(f) == 6 && !strings.HasPrefix(line, "#") {
			l = append(l, frame{dts: strings.TrimSpace(f[1]), pts: fmt.Sprintf("%12s", strings.TrimSpace(f[2])), hash: strings.TrimSpace(f[5])})
		}
	}
	return l
}

func copyFile(t *testing.T, from, to string) {
	t.Helper()
	b, err := os.ReadFile(from)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(to, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestAnFFmpegThatFails(t *testing.T) {
	f := film(t, "minute.mkv")
	bad := filepath.Join(t.TempDir(), "ffmpeg")
	if err := os.WriteFile(bad, []byte("#!/bin/sh\necho 'no such codec' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	m, _ := manager(t, Limits{})
	m.ffmpeg = bad
	id, err := m.Open(t.Context(), f, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Piece(t.Context(), id, 2); !errors.Is(err, ErrBroken) || !strings.Contains(err.Error(), "no such codec") {
		t.Errorf("a piece: %v", err)
	}
	if _, err := m.Head(t.Context(), id); !errors.Is(err, ErrBroken) {
		t.Errorf("the head: %v", err)
	}
}

// Many requests at the same time, half of them given up: nothing hangs, and
// who waits gets his piece.
func TestManyAtOnce(t *testing.T) {
	m, _ := manager(t, Limits{})
	id, err := m.Open(t.Context(), film(t, "ten.mkv"), 0)
	if err != nil {
		t.Fatal(err)
	}
	last := m.sessions[id].index.Len()
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 4 {
				limit, may := 30*time.Second, false
				if rand.IntN(2) == 0 {
					limit, may = time.Duration(rand.IntN(150))*time.Millisecond, true
				}
				ctx, cancel := context.WithTimeout(t.Context(), limit)
				n := rand.IntN(last)
				f, err := m.Piece(ctx, id, n)
				cancel()
				if err == nil {
					_ = f.Close()
				} else if !may || !errors.Is(err, context.DeadlineExceeded) {
					t.Errorf("piece %d: %v", n, err)
				}
			}
		})
	}
	wg.Wait()
}

func TestCloseWhileTheyWait(t *testing.T) {
	m, _ := manager(t, Limits{})
	f := film(t, "ten.mkv")
	id, err := m.Open(t.Context(), f, 0)
	if err != nil {
		t.Fatal(err)
	}
	read(t, m, id, 0)
	var wg sync.WaitGroup
	for n := 40; n < 60; n += 5 {
		wg.Go(func() {
			if f, err := m.Piece(t.Context(), id, n); err == nil {
				_ = f.Close()
			} else if !errors.Is(err, ErrClosed) && !errors.Is(err, os.ErrNotExist) {
				t.Errorf("piece %d: %v", n, err)
			}
		})
	}
	time.Sleep(20 * time.Millisecond)
	start := time.Now()
	if err := m.Close(); err != nil {
		t.Error(err)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("closing took %v", d)
	}
	wg.Wait()
	if _, err := m.Open(t.Context(), f, 0); !errors.Is(err, ErrClosed) {
		t.Errorf("after the end: %v", err)
	}
}

func TestOnlyOurFilesAreCleaned(t *testing.T) {
	dir := t.TempDir()
	old := strings.Repeat("ab", 16) + "-3-12.m4s"
	for _, name := range []string{old, "appunti.txt", "film.m4s"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	m, err := New(Config{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	left, _ := os.ReadDir(dir)
	if len(left) != 2 {
		t.Errorf("left %v", left)
	}
}

// orphanMain is another Eminenza, which prepares a film and is then killed.
func orphanMain() {
	m, err := New(Config{Dir: os.Getenv("HLS_TEST_ORPHAN"), FFmpeg: os.Getenv("HLS_TEST_FFMPEG"), FFprobe: os.Getenv("HLS_TEST_FFPROBE")})
	if err != nil {
		panic(err)
	}
	f, err := probe.Prober{Path: m.ffprobe}.File(context.Background(), os.Getenv("HLS_TEST_FILM"))
	if err != nil {
		panic(err)
	}
	id, err := m.Open(context.Background(), Film{Path: os.Getenv("HLS_TEST_FILM"), File: f, Plan: plan.Plan{Mode: plan.Audio, Audio: 1, Layout: "5.1"}}, 0)
	if err != nil {
		panic(err)
	}
	if _, err := m.Piece(context.Background(), id, 0); err != nil {
		panic(err)
	}
	time.Sleep(500 * time.Millisecond) // until the brake holds ffmpeg
	fmt.Println("ready")
	time.Sleep(time.Hour)
}

// Killed without a chance to clean, it leaves no ffmpeg behind.
func TestNoOrphans(t *testing.T) {
	f := film(t, "ten.mkv")
	marker := filepath.Join(t.TempDir(), "orfano.mkv") // to know our ffmpeg from the others
	if err := os.Link(f.Path, marker); err != nil {
		copyFile(t, f.Path, marker)
	}
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), "HLS_TEST_ORPHAN="+t.TempDir(), "HLS_TEST_FFMPEG="+films.ffmpeg, "HLS_TEST_FFPROBE="+films.ffprobe, "HLS_TEST_FILM="+marker)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadAtLeast(out, make([]byte, 64), 5); err != nil {
		t.Fatal(err)
	}
	alive := func() bool {
		return exec.Command("pgrep", "-f", "ffmpeg.*"+marker).Run() == nil
	}
	if _, err := exec.LookPath("pgrep"); err != nil {
		t.Skip("no pgrep here")
	}
	if !alive() {
		t.Error("the ffmpeg to look for is not there: the test proves nothing")
	}
	if err := cmd.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	until(t, "the ffmpeg of a killed Eminenza ends", func() bool { return !alive() })
}

// As in Eminenza: a server that cuts every answer after a while.
func TestServe(t *testing.T) {
	m, _ := manager(t, Limits{Space: 1 << 30, Viewers: 1})
	f := film(t, "ten.mkv")
	id, err := m.Open(t.Context(), f, 0)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, name, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
		_ = m.Serve(w, r, id, name)
	}))
	srv.Start()
	defer srv.Close()
	get := func(path string) (*http.Response, string) {
		t.Helper()
		resp, err := http.Get(srv.URL + "/" + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp, string(b)
	}
	for _, c := range []struct {
		path, kind string
		status     int
		body       string
	}{
		{id + "/index.m3u8", "application/vnd.apple.mpegurl", 200, "#EXTM3U"},
		{id + "/init.mp4", "video/mp4", 200, "ftyp"},
		{id + "/0.m4s", "video/iso.segment", 200, "moof"},
		{id + "/100000.m4s", "text/plain; charset=utf-8", 404, ""},
		{id + "/-1.m4s", "text/plain; charset=utf-8", 404, ""},
		{id + "/x.m4s", "text/plain; charset=utf-8", 404, ""},
		{id + "/../../etc/passwd", "", 404, ""},
		{"nobody/index.m3u8", "text/plain; charset=utf-8", 404, ""},
	} {
		resp, body := get(c.path)
		if resp.StatusCode != c.status || c.kind != "" && resp.Header.Get("Content-Type") != c.kind || !strings.Contains(body, c.body) {
			t.Errorf("%s: %d %s %.60q", c.path, resp.StatusCode, resp.Header.Get("Content-Type"), body)
		}
	}
	if err := m.Sign(id, false); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Open(t.Context(), f, 0); err != nil {
		t.Fatal(err)
	}
	if resp, body := get(id + "/1.m4s"); resp.StatusCode != 503 || !strings.Contains(body, "Sta già guardando un'altra persona") {
		t.Errorf("without a place: %d %q", resp.StatusCode, body)
	}
}

func TestSteady(t *testing.T) {
	slow := func(wrap bool) error {
		srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if wrap {
				w = Steady(w, r.Context())
			}
			w.Header().Set("Content-Length", "500000")
			for range 5 {
				if _, err := w.Write(make([]byte, 100000)); err != nil {
					return
				}
				time.Sleep(100 * time.Millisecond)
			}
		}))
		srv.Config.WriteTimeout = 200 * time.Millisecond
		srv.Start()
		defer srv.Close()
		resp, err := http.Get(srv.URL)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		_, err = io.Copy(io.Discard, resp.Body)
		return err
	}
	if slow(false) == nil {
		t.Error("the server does not cut: the test proves nothing")
	}
	if err := slow(true); err != nil {
		t.Errorf("cut anyway: %v", err)
	}
}

// Eminenza closes while a browser, in pause, takes nothing: the answer ends at
// once, not when the patience does.
func TestSteadyEndsWithTheContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	ended := make(chan error, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w = Steady(w, ctx)
		for {
			if _, err := w.Write(make([]byte, 1<<20)); err != nil {
				ended <- err
				return
			}
		}
	}))
	defer srv.Close()
	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	time.Sleep(300 * time.Millisecond) // the pipes between the two are full
	cancel()
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Error("still writing")
	}
}
