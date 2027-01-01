package app

import (
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/config"
	playerweb "github.com/manuwazhere/eminenza/internal/player/web"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/store/storetest"
)

// Switched off, it does not look for ffmpeg, answers with a sentence, and
// cleans what a crash left before.
func TestThePlayerSwitchedOff(t *testing.T) {
	dir := t.TempDir()
	folder := filepath.Join(dir, "player")
	old := filepath.Join(folder, strings.Repeat("ab", 16)+"-3-12.m4s")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(old, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	p := NewPlayer(config.Config{DataDir: dir}, storetest.Open(t), slog.New(slog.DiscardHandler))
	<-p.ready
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Errorf("the piece of before: %v", err)
	}
	w := httptest.NewRecorder()
	p.ServeHTTP(w, httptest.NewRequest("POST", "/player/film", nil))
	if w.Code != 503 || !strings.Contains(w.Body.String(), "Il player è spento") {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	if st := p.Status(); st.On || st.Works || st.Report.FFmpeg.Found() {
		t.Errorf("%+v", st)
	}
	if err := p.Close(); err != nil {
		t.Error(err)
	}
}

// While a version takes the place of another the rows of both are there: the
// newest whose file is there is the one. The subtitles are those beside it.
func TestTheFileOfAReference(t *testing.T) {
	st, dir := storetest.Open(t), t.TempDir()
	r, _, err := st.AddRequest(t.Context(), store.Request{Kind: "movie", TMDBID: 5, Title: "Il film", Year: 2001}, nil)
	if err != nil {
		t.Fatal(err)
	}
	add := func(name string, there bool) string {
		t.Helper()
		p := filepath.Join(dir, name)
		if there {
			if err := os.WriteFile(p, nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := st.AddImport(t.Context(), store.Import{RequestID: r.ID, Source: p, Dest: p, Method: "existing"}); err != nil {
			t.Fatal(err)
		}
		return p
	}
	add("vecchio.mkv", true)
	want := add("nuovo.mkv", true)
	add("nuovo.it.srt", true)
	add("nuovo.en.forced.srt", true)
	add("nuovo.sub", true)
	add("tolto.mkv", false)
	got, err := (&playerLibrary{st: st, movies: dir}).find(t.Context(), PlayerRef(r.ID, 0, 0))
	if err != nil {
		t.Fatal(err)
	}
	subs := []playerweb.SubtitleFile{{Path: filepath.Join(dir, "nuovo.en.forced.srt"), Language: "en", Forced: true}, {Path: filepath.Join(dir, "nuovo.it.srt"), Language: "it"}}
	if got.Path != want || got.Title != "Il film (2001)" || got.Short != "Il film" || got.Episode != "" || got.Key != "movie/5/0/0" || len(got.Subtitles) != 2 || got.Subtitles[0] != subs[0] || got.Subtitles[1] != subs[1] {
		t.Errorf("%+v", got)
	}
}

// Of an episode the player says the show and, apart, the code and the title
// that is in the database (message 682, 3).
func TestTheTitlesOfAnEpisode(t *testing.T) {
	st, dir := storetest.Open(t), t.TempDir()
	r, _, err := st.AddRequest(t.Context(), store.Request{Kind: "tv", TMDBID: 6, Title: "La serie", Year: 2016}, []store.Item{{Season: 1}})
	if err != nil {
		t.Fatal(err)
	}
	var eps []store.Episode
	for i, title := range []string{"Primo", "Secondo", "", `"A" & <B>`} {
		eps = append(eps, store.Episode{RequestID: r.ID, Season: 1, Episode: i + 1, Title: title})
	}
	if err := st.ReplaceSeason(t.Context(), r.ID, 1, time.Time{}, eps, time.Now()); err != nil {
		t.Fatal(err)
	}
	for name, first := range map[string]int{"La serie - S01E01-E02.mkv": 1, "La serie - S01E03.mkv": 3, "La serie - S01E04.mkv": 4} {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := st.AddImport(t.Context(), store.Import{RequestID: r.ID, Season: 1, Episode: first, Source: p, Dest: p, Method: "existing"}); err != nil {
			t.Fatal(err)
		}
	}
	for episode, want := range map[int]string{1: "S01E01-E02 · Primo / Secondo", 2: "S01E01-E02 · Primo / Secondo", 3: "S01E03", 4: `S01E04 · "A" & <B>`} {
		got, err := (&playerLibrary{st: st, tv: dir}).find(t.Context(), PlayerRef(r.ID, 1, episode))
		if err != nil {
			t.Fatal(err)
		}
		if got.Title != "La serie" || got.Episode != want {
			t.Errorf("episode %d: %q, %q, want %q", episode, got.Title, got.Episode, want)
		}
	}
}
