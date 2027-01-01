package main

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/app"
	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/store/storetest"
	"github.com/manuwazhere/eminenza/internal/tmdb"
	"github.com/manuwazhere/eminenza/internal/web"
)

// programsOn counts the processes with dir in their arguments.
func programsOn(t *testing.T, dir string) (n int) {
	t.Helper()
	lines, err := filepath.Glob("/proc/[0-9]*/cmdline")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range lines {
		if b, err := os.ReadFile(p); err == nil && strings.Contains(string(b), dir) { // else it has ended
			n++
		}
	}
	return n
}

// The player in the server of Eminenza, with its guard, its limits and its
// database, and a real ffmpeg: a film is opened, read and left halfway, one is
// taken away while it is watched, and at the stop no ffmpeg is left.
func TestThePlayerInTheServer(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the processes are counted in /proc")
	}
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("no ffmpeg here")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("no ffprobe here")
	}
	dir := t.TempDir()
	cfg := config.Config{Player: true, DataDir: filepath.Join(dir, "data"), MoviesDir: filepath.Join(dir, "movies"), TVDir: filepath.Join(dir, "series"), TMDBReadToken: "x"}
	matrix := filepath.Join(cfg.MoviesDir, "Matrix (1999)", "Matrix (1999).mkv")
	show := filepath.Join(cfg.TVDir, "Dark", "Season 01", "Dark S01E01-E02.mkv")
	outside := filepath.Join(dir, "altrove", "film.mkv")
	for _, p := range []string{matrix, show, outside} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// Ten minutes: more than ffmpeg prepares at once, so that it is still
	// there, held back, at the stop.
	if out, err := exec.Command(ffmpeg, "-v", "error", "-f", "lavfi", "-i", "testsrc2=s=160x90:r=10:d=600", "-f", "lavfi", "-i", "sine=d=600",
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-g", "20", "-c:a", "ac3", "-metadata:s:a:0", "language=ita", matrix).CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg: %v: %s", err, out)
	}
	for _, p := range []string{show, outside} {
		if err := os.Link(matrix, p); err != nil {
			t.Fatal(err)
		}
	}
	st := storetest.Open(t)
	ctx := t.Context()
	add := func(r store.Request, season, episode int, dests ...string) {
		t.Helper()
		got, _, err := st.AddRequest(ctx, r, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range dests {
			if err := st.AddImport(ctx, store.Import{RequestID: got.ID, Season: season, Episode: episode, Source: d, Dest: d, Method: "existing"}); err != nil {
				t.Fatal(err)
			}
		}
	}
	add(store.Request{Kind: "movie", TMDBID: 603, Title: "Matrix", Year: 1999}, 0, 0, matrix)                    // 1
	add(store.Request{Kind: "tv", TMDBID: 70523, Title: "Dark", Year: 2017}, 1, 1, show)                         // 2
	add(store.Request{Kind: "movie", TMDBID: 1, Title: "Fuori"}, 0, 0, outside)                                  // 3
	add(store.Request{Kind: "movie", TMDBID: 2, Title: "Sparito"}, 0, 0, filepath.Join(cfg.MoviesDir, "no.mkv")) // 4

	// A crash left a piece.
	if err := os.MkdirAll(filepath.Join(cfg.DataDir, "player"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg.DataDir, "player", strings.Repeat("ab", 16)+"-1-0.m4s"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	quiet := slog.New(slog.DiscardHandler)
	player := app.NewPlayer(cfg, st, quiet)
	tc, err := tmdb.New(tmdb.Options{Token: "x"})
	if err != nil {
		t.Fatal(err)
	}
	ui, err := web.New(web.Options{Config: cfg, Store: st, TMDB: &tmdb.Cache{Client: tc}, Log: quiet, Player: player})
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	serving, stop := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- serveHTTP(serving, ln, ui.Handler(), 200*time.Millisecond, quiet) }()
	closed := false
	end := func() {
		if closed {
			return
		}
		closed = true
		stop()
		if err := <-served; err != nil {
			t.Error(err)
		}
		if err := player.Close(); err != nil {
			t.Error(err)
		}
		ui.Close()
	}
	defer end()

	site := "http://" + ln.Addr().String()
	client := &http.Client{Timeout: 30 * time.Second}
	ask := func(method, path string, form url.Values, change func(*http.Request)) (int, string) {
		t.Helper()
		r, err := http.NewRequest(method, site+"/"+path, strings.NewReader(form.Encode()))
		if err != nil {
			t.Fatal(err)
		}
		if method == "POST" {
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			r.Header.Set("Origin", site)
		}
		if change != nil {
			change(r)
		}
		resp, err := client.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, string(b)
	}
	for deadline := time.Now().Add(20 * time.Second); player.Status().Searching; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("ffmpeg is still looked for")
		}
	}
	if left, _ := os.ReadDir(filepath.Join(cfg.DataDir, "player")); len(left) != 0 {
		t.Errorf("the pieces of before are still there: %v", left)
	}

	// Who may not, and what is not there.
	if code, _ := ask("POST", "player/film", url.Values{"ref": {"1"}}, func(r *http.Request) { r.Header.Set("Origin", "https://altro.example") }); code != http.StatusForbidden {
		t.Errorf("from another site: %d", code)
	}
	if code, _ := ask("POST", "player/film", url.Values{"ref": {"1"}}, func(r *http.Request) { r.Host = "altro.example" }); code != http.StatusMisdirectedRequest {
		t.Errorf("with another name: %d", code)
	}
	if code, _ := ask("GET", "player/apri?ref=1&hls=1", nil, nil); code != http.StatusMethodNotAllowed {
		t.Errorf("opened with a GET: %d", code)
	}
	for _, ref := range []string{"", "0", "3", "4", "99", "-1", "+1", " 1", "01", "x", matrix, "../1", "1-0-0", "1-1-1", "2", "2-1-3", "2-2-1", "2-1", "2-1-1x"} {
		if code, text := ask("POST", "player/apri", url.Values{"ref": {ref}, "hls": {"1"}}, nil); code != http.StatusNotFound || !strings.Contains(text, "non è più nella libreria") {
			t.Errorf("the reference %q: %d %s", ref, code, text)
		}
	}
	if n := programsOn(t, dir); n != 0 {
		t.Errorf("%d programs before anybody watches", n)
	}

	type film struct {
		Title     string
		Short     string
		Episode   string
		After     *struct{ Ref, Text string }
		AudioPick string
		Resume    float64
		Ask       struct{ Pieces []string }
	}
	open := func(ref string) (f film, id string) {
		t.Helper()
		code, text := ask("POST", "player/film", url.Values{"ref": {ref}}, nil)
		if err := json.Unmarshal([]byte(text), &f); code != 200 || err != nil {
			t.Fatalf("film %s: %d %s %v", ref, code, text, err)
		}
		form := url.Values{"ref": {ref}, "audio": {f.AudioPick}, "hls": {"1"}}
		for _, q := range f.Ask.Pieces {
			if !strings.Contains(q, "ac-3") {
				form.Add("pezzo", q)
			}
		}
		var o struct{ ID, Src string }
		code, text = ask("POST", "player/apri", form, nil)
		if err := json.Unmarshal([]byte(text), &o); code != 200 || err != nil || o.Src != "player/v/"+o.ID+"/index.m3u8" {
			t.Fatalf("open %s: %d %s %v", ref, code, text, err)
		}
		return f, o.ID
	}
	f, id := open("1")
	if f.Title != "Matrix (1999)" || f.Resume != 0 {
		t.Errorf("the film: %+v", f)
	}
	if code, list := ask("GET", "player/v/"+id+"/index.m3u8", nil, nil); code != 200 || !strings.Contains(list, "1.m4s") {
		t.Errorf("the playlist: %d %s", code, list)
	}
	for _, name := range []string{"0.m4s", "1.m4s"} {
		if code, piece := ask("GET", "player/v/"+id+"/"+name, nil, nil); code != 200 || !strings.Contains(piece, "moof") {
			t.Errorf("the piece %s: %d", name, code)
		}
	}
	if code, text := ask("POST", "player/segno", url.Values{"id": {id}, "guarda": {"1"}, "punto": {"70"}, "visti": {"65"}}, nil); code != 200 || !strings.Contains(text, `"text":""`) {
		t.Errorf("the sign: %d %s", code, text)
	}
	if w, ok, err := st.Watched(ctx, store.WatchedKey{Kind: "movie", TMDBID: 603}); err != nil || !ok || w.Position != 70*time.Second || !w.SeenAt.IsZero() {
		t.Errorf("the position: %+v, %v, %v", w, ok, err)
	}

	// An episode of a file with two: its row is of the first.
	e, other := open("2-1-2")
	if e.Title != "Dark" || e.Short != "Dark" || e.Episode != "S01E01-E02" || e.After == nil || e.After.Ref != "" || e.After.Text != "Non si sa quale puntata viene dopo" || f.After != nil {
		t.Errorf("the episode: %+v", e)
	}
	// The next one comes while this one is watched: the page asks again.
	next := filepath.Join(cfg.TVDir, "Dark", "Season 01", "Dark S01E03.mkv")
	if err := os.Link(matrix, next); err != nil {
		t.Fatal(err)
	}
	if err := st.AddImport(ctx, store.Import{RequestID: 2, Season: 1, Episode: 3, Source: next, Dest: next, Method: "existing"}); err != nil {
		t.Fatal(err)
	}
	if code, text := ask("POST", "player/accanto", url.Values{"ref": {"2-1-2"}}, nil); code != 200 || !strings.Contains(text, `"after":{"ref":"2-1-3","code":"S01E03","text":"Prossima: S01E03"}`) {
		t.Errorf("the episodes around: %d %s", code, text)
	}
	if err := os.Remove(next); err != nil {
		t.Fatal(err)
	}
	ask("POST", "player/segno", url.Values{"id": {other}, "guarda": {"1"}, "punto": {"590"}, "visti": {"100"}}, nil)
	if w, ok, err := st.Watched(ctx, store.WatchedKey{Kind: "tv", TMDBID: 70523, Season: 1, Episode: 1}); err != nil || !ok || w.Position != 0 || w.SeenAt.IsZero() {
		t.Errorf("seen: %+v, %v, %v", w, ok, err)
	}
	code, page := ask("GET", "stato", nil, nil)
	for _, want := range []string{"<h3 id=\"h-player\">Player</h3>", "<dd>acceso</dd>", "<dt>Film aperti</dt><dd>2, ", "<dt>ffmpeg al lavoro</dt><dd>2</dd>"} {
		if code != 200 || !strings.Contains(page, want) {
			t.Errorf("Stato (%d) has no %q", code, want)
		}
	}
	if _, section, _ := strings.Cut(page, "h-player"); strings.Contains(strings.SplitN(section, "</section>", 2)[0], dir) {
		t.Error("Stato says a path of the library")
	}

	// The request is eliminated while the episode is watched: at the next
	// jump there is a sentence, for the browser and for the page.
	if err := st.DeleteRequest(ctx, 2); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(show); err != nil {
		t.Fatal(err)
	}
	const gone = "o il file è stato tolto: ricarica la pagina."
	if code, text := ask("GET", "player/v/"+other+"/90.m4s", nil, nil); code != http.StatusServiceUnavailable || !strings.Contains(text, gone) {
		t.Errorf("a jump in a film eliminated: %d %s", code, text)
	}
	if _, text := ask("POST", "player/segno", url.Values{"id": {other}, "guarda": {"1"}}, nil); !strings.Contains(text, gone) {
		t.Errorf("what the page is told: %s", text)
	}
	if code, text := ask("POST", "player/film", url.Values{"ref": {"2-1-2"}}, nil); code != http.StatusNotFound || !strings.Contains(text, "non è più nella libreria") {
		t.Errorf("opened again: %d %s", code, text)
	}

	// Who comes back finds the point.
	ask("POST", "player/fine", url.Values{"id": {id}, "punto": {"70"}, "visti": {"70"}}, nil)
	if f, _ := open("1"); f.Resume != 70 {
		t.Errorf("the point again: %v", f.Resume)
	}

	// The one of the film opened again is just starting: for an instant the
	// process has no arguments yet.
	for wait := time.Now().Add(5 * time.Second); programsOn(t, dir) == 0 && time.Now().Before(wait); {
		time.Sleep(20 * time.Millisecond)
	}
	if n := programsOn(t, dir); n == 0 {
		t.Error("no ffmpeg at work before the stop: the test proves nothing")
	}
	began := time.Now()
	end()
	if took := time.Since(began); took > 5*time.Second {
		t.Errorf("the stop took %v", took)
	}
	if n := programsOn(t, dir); n != 0 {
		t.Errorf("%d programs left after the stop", n)
	}
	if left, _ := os.ReadDir(filepath.Join(cfg.DataDir, "player")); len(left) != 0 {
		t.Errorf("%d pieces left after the stop", len(left))
	}
}
