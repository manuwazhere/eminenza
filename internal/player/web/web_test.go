package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/player/hls"
	"github.com/manuwazhere/eminenza/internal/player/plan"
	"github.com/manuwazhere/eminenza/internal/player/probe"
	"github.com/manuwazhere/eminenza/internal/player/tools"
)

type memory struct {
	mu sync.Mutex
	m  map[string]Position
}

func (m *memory) Load(_ context.Context, key string) (Position, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.m[key]
	return p, ok, nil
}
func (m *memory) Save(_ context.Context, key string, p Position) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.m[key] = p
	return nil
}
func (m *memory) Finish(_ context.Context, key string, p Position) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	p.At = 0
	m.m[key] = p
	return nil
}

func TestKeep(t *testing.T) {
	const film = 2 * time.Hour
	old := Position{At: 40 * time.Minute, Duration: film}
	for _, c := range []struct {
		name     string
		at       time.Duration
		duration time.Duration
		watched  time.Duration
		ended    bool
		want     time.Duration // 0 = no position
	}{
		{"opened by mistake", 0, film, 9 * time.Second, false, old.At},
		{"after ten seconds", 3 * time.Minute, film, 10 * time.Second, false, 3 * time.Minute},
		{"after a minute", 3 * time.Minute, film, time.Minute, false, 3 * time.Minute},
		{"far on", 100 * time.Minute, film, time.Hour, false, 100 * time.Minute},
		{"the end titles", 116 * time.Minute, film, time.Hour, false, 0},
		{"the end titles, by a jump", 116 * time.Minute, film, 10 * time.Second, false, old.At},
		{"the end titles, by a jump, a little before the minute", 116 * time.Minute, film, 59 * time.Second, false, old.At},
		{"to the end, by a jump", film - time.Second, film, 2 * time.Second, true, 0},
		{"past the length the file says", film + 20*time.Second, film, 0, true, 0},
		{"an end that is only the end titles", 116 * time.Minute, film, 2 * time.Second, true, old.At},
		{"an end that is not one", 50 * time.Minute, film, time.Minute, true, 50 * time.Minute},
		{"an episode, near the end", 20 * time.Minute, 22 * time.Minute, 20 * time.Minute, false, 20 * time.Minute},
		{"an episode, at the end", 21 * time.Minute, 22 * time.Minute, 20 * time.Minute, false, 0},
		{"a film that does not say how long it is", 10 * time.Minute, 0, 5 * time.Minute, false, 10 * time.Minute},
	} {
		m := &memory{m: map[string]Position{"x": old}}
		if err := keep(t.Context(), m, "x", Position{At: c.at, Duration: c.duration}, c.watched, c.ended); err != nil {
			t.Fatal(err)
		}
		if got := m.m["x"].At; got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

type site struct {
	watched string // what the page that opens a film had watched of it
	*httptest.Server
	handler   *Handler
	positions *memory
	dir       string
	report    tools.Report
}

// serve mounts the player with two films of twenty seconds: one that needs
// work and has subtitles of every kind, one that is ready.
func serve(t *testing.T) *site {
	t.Helper()
	report, err := tools.Find(t.Context(), tools.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if !report.FFmpeg.Found() || !report.FFprobe.Found() {
		t.Skip("no ffmpeg here")
	}
	s := &site{dir: t.TempDir(), positions: &memory{m: map[string]Position{}}, report: report}
	write := func(name, text string) string {
		p := filepath.Join(s.dir, name)
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	srt := write("a.srt", "1\n00:00:01,000 --> 00:00:02,000\nPerché no?\n\n2\n00:00:15,000 --> 00:00:16,000\nFine\n")
	forced := write("b.srt", "1\n00:00:03,000 --> 00:00:04,000\n<i>Solo questo</i>\n")
	beside := write("film.it.srt", "1\n00:00:01,000 --> 00:00:02,000\nAccanto\n")
	for name, args := range map[string]string{
		"film.mkv": "-map 0:v -map 1:a -map 2 -map 3 -c:v libx264 -preset ultrafast -pix_fmt yuv420p -c:a ac3 -c:s srt -metadata:s:a:0 language=ita -metadata:s:s:0 language=eng -metadata:s:s:1 language=ita -disposition:s:0 0 -disposition:s:1 forced",
		"film.mp4": "-map 0:v -map 1:a -map 2 -c:v libx264 -preset ultrafast -pix_fmt yuv420p -c:a aac -c:s mov_text -metadata:s:a:0 language=ita -metadata:s:s:0 language=ita",
	} {
		full := append([]string{"-v", "error", "-f", "lavfi", "-i", "testsrc2=s=320x180:r=25:d=20", "-f", "lavfi", "-i", "sine=d=20", "-i", srt, "-i", forced}, strings.Fields(args)...)
		if out, err := exec.Command(report.FFmpeg.Path, append(full, filepath.Join(s.dir, name))...).CombinedOutput(); err != nil {
			t.Fatalf("ffmpeg: %v: %s", err, out)
		}
	}
	quiet := slog.New(slog.DiscardHandler)
	m, err := hls.New(hls.Config{Dir: filepath.Join(s.dir, "player"), FFmpeg: report.FFmpeg.Path, FFprobe: report.FFprobe.Path, Log: quiet, Limits: hls.Limits{Space: 1 << 30, Viewers: 1}})
	if err != nil {
		t.Fatal(err)
	}
	s.handler = New(Config{Positions: s.positions, Manager: m, Tools: report, Log: quiet, Find: func(_ context.Context, ref string) (Item, error) {
		switch ref {
		case "mkv":
			return Item{Title: "Un film", Path: filepath.Join(s.dir, "film.mkv"), Key: "k", Subtitles: []SubtitleFile{{Path: beside, Language: "it"}}}, nil
		case "mp4":
			return Item{Title: "Pronto", Episode: "S01E02 · \"A\" & <B>", Path: filepath.Join(s.dir, "film.mp4"), Key: "p"}, nil
		}
		return Item{}, fmt.Errorf("%q: %w", ref, ErrNotFound)
	}})
	s.Server = httptest.NewServer(s.handler)
	t.Cleanup(func() {
		s.Close()
		s.handler.Close()
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	})
	return s
}

func (s *site) post(t *testing.T, path string, form url.Values, into any) int {
	t.Helper()
	resp, err := http.PostForm(s.URL+"/player/"+path, form)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if into != nil {
		if err := json.NewDecoder(resp.Body).Decode(into); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
	}
	return resp.StatusCode
}

func (s *site) get(t *testing.T, path string) (int, string) {
	t.Helper()
	resp, err := http.Get(s.URL + "/" + path)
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

// open does what the page does, for a browser that takes everything but AC3.
func (s *site) open(t *testing.T, ref string) (filmAnswer, openAnswer, int) {
	t.Helper()
	var f filmAnswer
	if code := s.post(t, "film", url.Values{"ref": {ref}}, &f); code != 200 {
		t.Fatalf("film: %d", code)
	}
	form := url.Values{"ref": {ref}, "audio": {f.AudioPick}, "hls": {"1"}, "visti": {s.watched}}
	for _, q := range f.Ask.Files {
		if !strings.Contains(q, "ac-3") {
			form.Add("file", q)
		}
	}
	for _, q := range f.Ask.Pieces {
		if !strings.Contains(q, "ac-3") {
			form.Add("pezzo", q)
		}
	}
	var o openAnswer
	code := s.post(t, "apri", form, &o)
	return f, o, code
}

func TestNotices(t *testing.T) {
	const laced, converted = "Registrazione TV: nei movimenti si possono vedere delle righe", "Audio convertito in AAC"
	tv, film := probe.File{Video: &probe.Video{Interlaced: true}}, probe.File{Video: &probe.Video{}}
	for _, c := range []struct {
		f    probe.File
		mode plan.Mode
		want []string
	}{
		{film, plan.Direct, nil},
		{film, plan.Remux, nil},
		{film, plan.Audio, []string{converted}},
		{tv, plan.Remux, []string{laced}},
		{tv, plan.Audio, []string{laced, converted}},
	} {
		if got := notices(c.f, plan.Plan{Mode: c.mode}); !slices.Equal(got, c.want) {
			t.Errorf("%s, interlaced %v: %q", c.mode, c.f.Video.Interlaced, got)
		}
	}
}

func TestAFilmInPieces(t *testing.T) {
	s := serve(t)
	f, o, _ := s.open(t, "mkv")
	if f.Title != "Un film" || f.Short != "Un film" || f.Episode != "" || f.Duration < 19 || len(f.Audio) != 1 || f.Audio[0].Label != "Italiano · AC3 mono" || f.Resume != 0 {
		t.Errorf("film: %+v", f)
	}
	// The one beside, the two inside; the forced one in the language heard is
	// on by itself.
	if len(f.Subtitles) != 3 || f.Subtitles[0].Label != "Italiano" || f.Subtitles[1].Label != "Inglese" || f.SubPick != f.Subtitles[2].ID {
		t.Errorf("subtitles: %+v, pick %q", f.Subtitles, f.SubPick)
	}
	if o.Mode != "audio" || !strings.HasPrefix(o.Source, "player/v/") || !strings.HasSuffix(o.Source, "/index.m3u8") {
		t.Fatalf("open: %+v", o)
	}
	code, list := s.get(t, o.Source)
	if code != 200 || !strings.Contains(list, "0.m4s") || regexp.MustCompile(`(?m)^/|http:`).MatchString(list) {
		t.Errorf("playlist: %d %s", code, list)
	}
	base := strings.TrimSuffix(o.Source, "index.m3u8")
	if code, piece := s.get(t, base+"0.m4s"); code != 200 || !strings.Contains(piece, "moof") {
		t.Errorf("piece: %d", code)
	}
	for i, want := range []string{"Accanto", "Perché no?", "<i>Solo questo</i>"} {
		if code, text := s.get(t, base+"sottotitoli/"+f.Subtitles[i].ID); code != 200 || !strings.HasPrefix(text, "WEBVTT\n") || !strings.Contains(text, want) {
			t.Errorf("subtitle %d: %d %q", i, code, text)
		}
	}
	for _, bad := range []string{"s0", "s99", "f1", "f-1", "x", "s", "f0f"} {
		if code, _ := s.get(t, base+"sottotitoli/"+bad); code != 404 {
			t.Errorf("subtitle %q: %d", bad, code)
		}
	}
	// A second person, with one place: a sentence, and none of the session of
	// the first is touched.
	var no map[string]string
	if code := s.post(t, "apri", url.Values{"ref": {"mkv"}, "hls": {"1"}, "pezzo": f.Ask.Pieces[:1]}, &no); code != 503 || no["text"] != "Sta già guardando un'altra persona: riprova fra poco." {
		t.Errorf("the second person: %d %v", code, no)
	}
	s.post(t, "fine", url.Values{"id": {o.ID}, "punto": {"5"}, "visti": {"5"}}, nil)
	if code, _ := s.get(t, o.Source); code != 404 {
		t.Errorf("after the end: %d", code)
	}
	if _, _, code := s.open(t, "mkv"); code != 200 {
		t.Errorf("the place is not free: %d", code)
	}
}

func TestAFilmAsItIs(t *testing.T) {
	s := serve(t)
	f, o, _ := s.open(t, "mp4")
	if f.Title != "Pronto" || f.Episode != `S01E02 · "A" & <B>` {
		t.Errorf("titles: %q, %q", f.Title, f.Episode)
	}
	if len(o.Notices) != 0 {
		t.Errorf("notices for a film as it is: %q", o.Notices)
	}
	if o.Mode != "direct" || !strings.HasSuffix(o.Source, "/film") {
		t.Fatalf("open: %+v", o)
	}
	path := filepath.Join(s.dir, "film.mp4")
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if code, body := s.get(t, o.Source); code != 200 || body != string(want) {
		t.Errorf("whole: %d, %d bytes", code, len(body))
	}
	req, _ := http.NewRequestWithContext(t.Context(), "GET", s.URL+"/"+o.Source, nil)
	req.Header.Set("Range", "bytes=1000-1999")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if b, _ := io.ReadAll(resp.Body); resp.StatusCode != 206 || !bytes.Equal(b, want[1000:2000]) || resp.Header.Get("Content-Type") != "video/mp4" {
		t.Errorf("a stretch: %d, %d bytes, %s", resp.StatusCode, len(b), resp.Header.Get("Content-Type"))
	}
	if code, text := s.get(t, strings.TrimSuffix(o.Source, "film")+"sottotitoli/"+f.Subtitles[0].ID); code != 200 || !strings.Contains(text, "Perché no?") {
		t.Errorf("the subtitle of an MP4: %d %q", code, text)
	}
	// Eminenza puts another version in its place: not a byte of it, and the
	// page is told why at the next sign.
	if err := errors.Join(os.WriteFile(path+".new", want, 0o600), os.Rename(path+".new", path)); err != nil {
		t.Fatal(err)
	}
	if code, _ := s.get(t, o.Source); code != 404 {
		t.Errorf("another file: %d", code)
	}
	var a map[string]string
	s.post(t, "segno", url.Values{"id": {o.ID}, "punto": {"1"}, "visti": {"1"}, "guarda": {"1"}}, &a)
	if l := s.handler.Watching(); len(l) != 1 || !l[0].IsZero() {
		t.Errorf("going: %v", l)
	}
	if !strings.Contains(a["text"], "ricarica la pagina") {
		t.Errorf("the sign says %q", a["text"])
	}
	s.post(t, "segno", url.Values{"id": {o.ID}, "punto": {"1"}, "visti": {"1"}}, &a)
	since := s.handler.Watching()
	if len(since) != 1 || since[0].IsZero() {
		t.Errorf("in pause: %v", since)
	}
	s.post(t, "segno", url.Values{"id": {o.ID}, "punto": {"1"}, "visti": {"1"}}, nil)
	if l := s.handler.Watching(); len(l) != 1 || !l[0].Equal(since[0]) {
		t.Errorf("still in pause: %v, was %v", l, since)
	}
	if a["text"] != "" {
		t.Errorf("and again: %q", a["text"])
	}
}

func TestThePositionOfAPage(t *testing.T) {
	s := serve(t)
	_, o, _ := s.open(t, "mp4")
	for _, c := range []struct {
		at, watched string
		want        time.Duration
	}{
		{"7.5", "9", 0},
		{"8.5", "61", 8500 * time.Millisecond},
		{"NaN", "70", 8500 * time.Millisecond},
		{"-3", "70", 8500 * time.Millisecond},
		{"100000", "70", 8500 * time.Millisecond},
		{"9", "", 8500 * time.Millisecond},
	} {
		s.post(t, "segno", url.Values{"id": {o.ID}, "punto": {c.at}, "visti": {c.watched}}, nil)
		if got := s.positions.m["p"].At; got != c.want {
			t.Errorf("at %s after %s: %v, want %v", c.at, c.watched, got, c.want)
		}
	}
	if f, _, _ := s.open(t, "mp4"); f.Resume != 8.5 {
		t.Errorf("resume from %v", f.Resume)
	}
	// Left in a version that was longer: its end titles, or past its end.
	for _, at := range []time.Duration{19900 * time.Millisecond, time.Hour} {
		s.positions.m["p"] = Position{At: at, Duration: 2 * time.Hour}
		if f, _, _ := s.open(t, "mp4"); f.Resume != 0 {
			t.Errorf("left at %v in a longer file: resume from %v", at, f.Resume)
		}
	}
	s.post(t, "fine", url.Values{"id": {o.ID}, "punto": {"19.9"}, "visti": {"90"}}, nil)
	if f, _, _ := s.open(t, "mp4"); f.Resume != 0 {
		t.Errorf("a film that was seen: %v", f.Resume)
	}
	// To the end by the bar: seen, because the page says that it ended there.
	for finished, want := range map[string]time.Duration{"": time.Second, "1": 0} {
		s.positions.m["p"] = Position{At: time.Second, Duration: 20 * time.Second}
		_, o, _ := s.open(t, "mp4")
		s.post(t, "fine", url.Values{"id": {o.ID}, "punto": {"19.9"}, "visti": {"3"}, "finito": {finished}}, nil)
		if got := s.positions.m["p"].At; got != want {
			t.Errorf("the end with finito=%q: %v, want %v", finished, got, want)
		}
	}
}

// A film left in pause does not take the place of what was watched elsewhere
// meanwhile, whichever way it says where it is (message 660, 2).
func TestAPausedFilmWritesNothing(t *testing.T) {
	s := serve(t)
	_, o, _ := s.open(t, "mp4")
	say := func(how, id, at, watched, finished string) {
		t.Helper()
		s.post(t, how, url.Values{"id": {id}, "punto": {at}, "visti": {watched}, "finito": {finished}}, nil)
	}
	mine := Position{At: 12 * time.Second, Duration: 20 * time.Second, When: time.Unix(1, 0)}
	say("segno", o.ID, "5", "61", "0")
	if s.positions.m["p"].At != 5*time.Second {
		t.Fatal("setup: not written")
	}
	s.positions.m["p"] = mine // elsewhere
	for _, c := range [][3]string{{"segno", "5", "61"}, {"segno", "2", "61"}, {"fine", "5", "61"}} {
		say(c[0], o.ID, c[1], c[2], "0")
		if got := s.positions.m["p"]; got != mine {
			t.Fatalf("%v wrote %+v", c, got)
		}
	}
	// Opened again by the page that had watched it (another audio track).
	s.watched = "61"
	_, again, _ := s.open(t, "mp4")
	say("segno", again.ID, "5", "61", "0")
	if got := s.positions.m["p"]; got != mine {
		t.Fatalf("opened again it wrote %+v", got)
	}
	say("segno", again.ID, "6", "62", "0") // it goes on
	if got := s.positions.m["p"].At; got != 6*time.Second {
		t.Errorf("a second more: %v", got)
	}
	// The end is written once, however long its page stays there.
	say("segno", again.ID, "19.9", "62", "1")
	if got := s.positions.m["p"].At; got != 0 {
		t.Fatalf("the end: %v", got)
	}
	s.positions.m["p"] = mine
	say("segno", again.ID, "19.9", "62", "1")
	if got := s.positions.m["p"]; got != mine {
		t.Errorf("the end again: %+v", got)
	}
}

// A film that goes on after its end is counted from there: the page says again
// how much was watched from nothing, and the new point is written also while it
// is less than before (message 670, 2).
func TestAFilmWatchedAgainAfterItsEnd(t *testing.T) {
	s := serve(t)
	_, o, _ := s.open(t, "mp4")
	for _, c := range []struct {
		at, watched, finished string
		want                  time.Duration
	}{
		{"5", "61", "0", 5 * time.Second},
		{"19.9", "61", "1", 0},
		{"19.9", "61", "0", 0}, // the page says the end twice, the second time late
		{"9", "15", "0", 9 * time.Second},
		{"9", "15", "0", 9 * time.Second},
		{"19.9", "16", "1", 0},
	} {
		s.post(t, "segno", url.Values{"id": {o.ID}, "punto": {c.at}, "visti": {c.watched}, "finito": {c.finished}}, nil)
		if got := s.positions.m["p"].At; got != c.want {
			t.Fatalf("%+v: %v", c, got)
		}
	}
}

func TestWhatIsNotThere(t *testing.T) {
	s := serve(t)
	var a map[string]string
	if code := s.post(t, "film", url.Values{"ref": {"/etc/passwd"}}, &a); code != 404 || !strings.Contains(a["text"], "non è più nella libreria") {
		t.Errorf("an unknown reference: %d %v", code, a)
	}
	if err := os.WriteFile(filepath.Join(s.dir, "film.mp4"), []byte("rotto"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := s.post(t, "film", url.Values{"ref": {"mp4"}}, &a); code != 500 || !strings.Contains(a["text"], "rovinato") {
		t.Errorf("a broken file: %d %v", code, a)
	}
	s.post(t, "segno", url.Values{"id": {"nobody"}}, &a)
	if !strings.Contains(a["text"], "non è più aperto") {
		t.Errorf("an unknown session: %v", a)
	}
	// Nothing begins with a GET, which another site could send.
	for _, p := range []string{"player/film?ref=mkv", "player/apri?ref=mkv", "player/v/x/film", "player/v/x/sottotitoli/s2"} {
		if code, _ := s.get(t, p); code != 405 && code != 404 {
			t.Errorf("GET %s: %d", p, code)
		}
	}
	if st := s.handler.cfg.Manager.Status(); st != (hls.Status{}) {
		t.Errorf("something began: %+v", st)
	}
}

// The end titles begin at a chapter with their name, whole, in the last 15%.
func TestWhereTheEndTitlesBegin(t *testing.T) {
	at := func(title string, percent int) probe.File {
		return probe.File{Duration: 100 * time.Minute, Chapters: []probe.Chapter{{Title: "Capitolo 1"}, {Title: title, Start: time.Duration(percent) * time.Minute}}}
	}
	for title, want := range map[string]bool{"Credits": true, "End Credits": true, "END CREDITS ": true, "Closing Credits": true, "Titoli di coda": true, "titoli finali": true, "End Titles": true, "Outro": true,
		"Opening Credits": false, "Titoli di testa": false, "Il credito": false, "After the credits": false, "Capitolo 12": false, "": false} {
		if got := credits(at(title, 95)) == 95*time.Minute; got != want {
			t.Errorf("%q: %v, want %v", title, got, want)
		}
	}
	if credits(at("Credits", 84)) != 0 || credits(at("Credits", 85)) != 85*time.Minute || credits(at("Credits", 100)) != 0 {
		t.Error("not only in the last 15%")
	}
}

// The pages of Eminenza have rules: no script or style in the markup, and no
// attribute that html/template would take for one; relative addresses.
func TestTheMarkup(t *testing.T) {
	page := Template()
	for _, bad := range []string{"data-on", " on", "style=", "<script", "<style", `="/`} {
		if strings.Contains(page, bad) {
			t.Errorf("the markup has %q", bad)
		}
	}
	// The box takes the keys when the window opens: without this they stay on
	// «Chiudi», the first button of the window, and a space closes the film.
	if !strings.Contains(page, `<div class="playerbox" tabindex="-1">`) {
		t.Error("the box of the video cannot have the focus")
	}
	// The commands are ours, everywhere: with those of the browser there would
	// be two of each (message 650).
	if strings.Contains(page, " controls") {
		t.Error("the video has the commands of the browser")
	}
	for _, id := range []string{"player-back", "player-play", "player-on", "player-line", "player-full", "player-little", "player-cast", "player-tracks", "player-mute", "player-loud", "player-rate", "player-size", "player-mid-play", "player-next", "player-return", "player-wait"} {
		if strings.Count(page, `id="`+id+`"`) != 1 {
			t.Errorf("%s is not there once", id)
		}
	}
	// What only some browsers have starts away; the script shows it.
	for _, id := range []string{"player-little", "player-cast", "player-volume", "player-full"} {
		at := strings.Index(page, `id="`+id+`"`)
		if tag := page[at : at+strings.Index(page[at:], ">")]; !strings.HasSuffix(tag, " hidden") {
			t.Errorf("%s is seen before the browser says it can: %s", id, tag)
		}
	}
	// In the style «cover ~ x» finds only what comes after the cover: before it
	// the rule says nothing, and the commands stay over the words (message 670).
	css, err := files.ReadFile("static/player.css")
	if err != nil {
		t.Fatal(err)
	}
	rules := regexp.MustCompile(`~ \.([a-z]+)`).FindAllSubmatch(css, -1)
	if len(rules) == 0 {
		t.Error("the style hides nothing under a cover")
	}
	for _, m := range rules {
		at := regexp.MustCompile(`class="([^"]* )?` + string(m[1]) + `[ "]`).FindStringIndex(page)
		if at == nil || at[0] < strings.Index(page, `id="player-cover"`) {
			t.Errorf("%s does not come after the cover: the style never hides it", m[1])
		}
	}
	js, err := files.ReadFile("static/player.js")
	if err != nil {
		t.Fatal(err)
	}
	if regexp.MustCompile(`["']/player|innerHTML|\beval\b|blob:`).Match(js) {
		t.Error("the script has an address from the root, or writes markup")
	}
	// An episode has two lines, the show and the episode, on the screen and for
	// the system; both change in one place, also from one episode to the next.
	for _, want := range []string{`title: info.episode || info.title, artist: info.episode ? info.title : ""`, "titles(a.title, a.short, a.episode);", `toggle("low", row < LINES`} {
		if !strings.Contains(string(js), want) {
			t.Errorf("the script has no %s", want)
		}
	}
	for _, want := range []string{".playerbox.low .playertitles.two #player-name { display: none; }", ".playertop > :not(.playerback, .playertitles)"} {
		if !strings.Contains(string(css), want) {
			t.Errorf("the style has no %s", want)
		}
	}
	// Every element the script looks for is in the markup.
	for _, m := range regexp.MustCompile(`el\("([a-z-]+)"\)`).FindAllSubmatch(js, -1) {
		if !strings.Contains(page, `id="`+string(m[1])+`"`) {
			t.Errorf("no element %q", m[1])
		}
	}
}
