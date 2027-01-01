package view

import (
	"fmt"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/store"
)

func TestContinue(t *testing.T) {
	t0 := time.Unix(1_800_000_000, 0)
	type w = store.Watched
	half := func(season, episode, minute int) w {
		return w{WatchedKey: store.WatchedKey{Season: season, Episode: episode}, Position: 10 * time.Minute, Duration: time.Hour, WatchedAt: t0.Add(time.Duration(minute) * time.Minute)}
	}
	seen := func(season, episode, minute int) w {
		r := half(season, episode, minute)
		r.Position, r.SeenAt = 0, r.WatchedAt
		return r
	}
	hidden := func(r w) w { r.HiddenAt = r.WatchedAt; return r }
	again := half(1, 2, 9) // seen before, begun again
	again.SeenAt = t0
	file := func(season, first, last int) WatchFile { return WatchFile{Season: season, First: first, Last: last} }
	eps := func(season, n int) (out []store.Episode) {
		for e := 1; e <= n; e++ {
			out = append(out, store.Episode{Season: season, Episode: e})
		}
		return out
	}
	two := append(eps(1, 3), eps(2, 2)...)
	e1, e2, e3 := file(1, 1, 1), file(1, 2, 2), file(1, 3, 3)
	for _, c := range []struct {
		name  string
		rows  []w
		files []WatchFile
		known []store.Episode
		want  WatchFile
		next  bool
		none  bool
	}{
		{name: "never watched", files: []WatchFile{e1}, none: true},
		{name: "a film half way", rows: []w{half(0, 0, 1)}, files: []WatchFile{{}}},
		{name: "a film seen", rows: []w{seen(0, 0, 1)}, files: []WatchFile{{}}, none: true},
		{name: "a film whose file is gone", rows: []w{half(0, 0, 1)}, none: true},
		{name: "half way", rows: []w{seen(1, 1, 1), half(1, 2, 2)}, files: []WatchFile{e1, e2, e3}, known: two, want: e2},
		{name: "seen: the next", rows: []w{seen(1, 1, 1)}, files: []WatchFile{e1, e2}, known: two, want: e2, next: true},
		{name: "the newest decides", rows: []w{seen(1, 3, 1), seen(1, 1, 2)}, files: []WatchFile{e1, e2, e3}, known: two, want: e2, next: true},
		{name: "the next is missing, a later one is there", rows: []w{seen(1, 1, 1)}, files: []WatchFile{e1, e3}, known: two, none: true},
		{name: "the next has come", rows: []w{seen(1, 1, 1)}, files: []WatchFile{e1, e2, e3}, known: two, want: e2, next: true},
		{name: "the season after", rows: []w{seen(1, 3, 1)}, files: []WatchFile{e3, file(2, 1, 1)}, known: two, want: file(2, 1, 1), next: true},
		{name: "the season after is not here", rows: []w{seen(1, 3, 1)}, files: []WatchFile{e3, file(3, 1, 1)}, known: append(two, eps(3, 1)...), none: true},
		{name: "a season not read from TMDB", rows: []w{seen(1, 3, 1)}, files: []WatchFile{e3, file(2, 1, 1)}, none: true},
		{name: "after a file of two", rows: []w{seen(1, 1, 1)}, files: []WatchFile{file(1, 1, 2), e3}, known: two, want: e3, next: true},
		{name: "before a file of two", rows: []w{seen(1, 1, 1)}, files: []WatchFile{e1, file(1, 2, 3)}, known: two, want: file(1, 2, 3), next: true},
		{name: "after a special, a special", rows: []w{seen(0, 1, 1)}, files: []WatchFile{e1, file(0, 2, 2)}, known: append(eps(0, 2), two...), want: file(0, 2, 2), next: true},
		{name: "after the last special", rows: []w{seen(0, 2, 1)}, files: []WatchFile{e1, file(0, 2, 2)}, known: append(eps(0, 2), two...), none: true},
		{name: "no special after a season", rows: []w{seen(1, 3, 1)}, files: []WatchFile{e3, file(0, 1, 1)}, known: append(eps(0, 1), eps(1, 3)...), none: true},
		{name: "seen, begun again", rows: []w{again}, files: []WatchFile{e2, e3}, known: two, want: e2},
		{name: "the next was begun some time ago", rows: []w{half(1, 2, 1), seen(1, 1, 2)}, files: []WatchFile{e1, e2}, known: two, want: e2},
		{name: "the file seen is gone", rows: []w{seen(1, 1, 1)}, files: []WatchFile{e2}, known: two, want: e2, next: true},
	} {
		got, ok := Continue(c.rows, c.files, c.known)
		if ok == c.none || ok && (got.File != c.want || got.Next != c.next || got.Next == (got.Position > 0) || got.Hidden) {
			t.Errorf("%s: %+v %v", c.name, got, ok)
		}
	}
	// Taken away by hand, then watched again: the row of the store loses the
	// mark (SavePosition); an older one still hidden does not count.
	files := []WatchFile{e1, e2, e3}
	if got, _ := Continue([]w{hidden(seen(1, 1, 1))}, files, two); !got.Hidden {
		t.Error("taken away, and it is there")
	}
	if got, _ := Continue([]w{hidden(half(1, 1, 1)), half(1, 2, 2)}, files, two); got.Hidden {
		t.Error("watched again, and it is not there")
	}
	if f, _ := FirstFile([]WatchFile{file(0, 1, 1), e3, e2}); f != e2 {
		t.Errorf("the first is %+v", f)
	}
}

func TestBeside(t *testing.T) {
	file := func(season, first, last int) WatchFile {
		return WatchFile{Season: season, First: first, Last: last, Ref: fmt.Sprintf("7-%d-%d", season, first)}
	}
	var known []store.Episode
	for season, n := range map[int]int{0: 2, 1: 3, 2: 4} {
		for e := 1; e <= n; e++ {
			known = append(known, store.Episode{Season: season, Episode: e})
		}
	}
	all := []WatchFile{file(1, 1, 1), file(1, 2, 3), file(2, 1, 1), file(2, 2, 2), file(2, 4, 4), file(0, 1, 1)}
	const (
		noMore  = "Dopo questa non ci sono altre puntate in libreria"
		noFirst = "Prima di questa non ci sono altre puntate"
	)
	for _, c := range []struct {
		name            string
		season, episode int
		files           []WatchFile
		known           []store.Episode
		before, after   Step
	}{
		{"the first one, before a file of two", 1, 1, all, known, Step{Text: noFirst}, Step{"7-1-2", "S01E02-E03", "Prossima: S01E02-E03", ""}},
		{"a file of two, by its second, at the end of a season", 1, 3, all, known, Step{"7-1-1", "S01E01", "Precedente: S01E01", ""}, Step{"7-2-1", "S02E01", "Prossima: S02E01", ""}},
		{"back to the season before", 2, 1, all, known, Step{"7-1-2", "S01E02-E03", "Precedente: S01E02-E03", ""}, Step{"7-2-2", "S02E02", "Prossima: S02E02", ""}},
		{"the next is missing, never the one after", 2, 2, all, known, Step{"7-2-1", "S02E01", "Precedente: S02E01", ""}, Step{"", "S02E03", "La prossima, S02E03, non è in libreria", ""}},
		{"the one before is missing, the last known", 2, 4, all, known, Step{"", "S02E03", "La precedente, S02E03, non è in libreria", ""}, Step{Text: noMore}},
		{"a special", 0, 1, all, known, Step{Text: noFirst}, Step{"", "S00E02", "La prossima, S00E02, non è in libreria", ""}},
		{"TMDB not read, the numbers next to it", 1, 2, []WatchFile{file(1, 1, 1), file(1, 2, 2), file(1, 3, 3)}, nil, Step{"7-1-1", "S01E01", "Precedente: S01E01", ""}, Step{"7-1-3", "S01E03", "Prossima: S01E03", ""}},
		{"TMDB not read, nothing sure", 3, 5, all, nil, Step{Text: "Non si sa quale puntata viene prima"}, Step{Text: "Non si sa quale puntata viene dopo"}},
		{"the season before not read", 3, 1, all, []store.Episode{{Season: 3, Episode: 1}}, Step{Text: "Non si sa quale puntata viene prima"}, Step{Text: noMore}},
	} {
		if b, a := Beside(c.season, c.episode, c.files, c.known); b != c.before || a != c.after {
			t.Errorf("%s:\n before %+v\n  after %+v", c.name, b, a)
		}
	}
}

func TestWordsOfWhatThereIsToWatch(t *testing.T) {
	h, m := time.Hour, time.Minute
	ep := WatchFile{Season: 1, First: 4, Last: 4}
	for _, c := range []struct {
		w       ToWatch
		kind    string
		words   string
		percent int
	}{
		{ToWatch{Position: 48 * m, Duration: 2 * h}, "movie", "mancano 1 h 12 min", 40},
		{ToWatch{Position: 48*m + time.Second, Duration: 2*h + 53*m}, "movie", "mancano 2 h 05 min", 27},
		{ToWatch{Position: h, Duration: 2 * h}, "movie", "manca 1 h", 50},
		{ToWatch{Position: 2 * h, Duration: 2 * h}, "movie", "manca 1 min", 100},
		{ToWatch{Position: 3 * h, Duration: 2 * h}, "movie", "manca 1 min", 100},
		{ToWatch{Position: 10 * time.Second, Duration: 2 * h}, "movie", "mancano 2 h", 1},
		{ToWatch{Position: h}, "movie", "cominciato", 0},
		{ToWatch{File: ep, Position: 30 * m, Duration: 53 * m}, "tv", "S01E04 · −23 min", 56},
		{ToWatch{File: ep, Position: h}, "tv", "S01E04 · cominciata", 0},
		{ToWatch{File: ep, Next: true}, "tv", "S01E04 · prossima", 0},
	} {
		if got := c.w.Words(c.kind); got != c.words || c.w.Percent() != c.percent {
			t.Errorf("%+v: %q %d, want %q %d", c.w, got, c.w.Percent(), c.words, c.percent)
		}
	}
}

// The line under the show in the player (message 682, 3): no title that says
// nothing, no slash without a title on each side.
func TestWatchLine(t *testing.T) {
	ep := func(season, n int, title string) store.Episode {
		return store.Episode{Season: season, Episode: n, Title: title}
	}
	known := []store.Episode{ep(1, 1, "Primo"), ep(1, 2, "Secondo"), ep(1, 3, ""), ep(1, 4, "Episodio 4"), ep(1, 5, "Episodio 4"), ep(1, 6, "  Due\n parole "),
		ep(1, 7, `«Così» & "<b>poi</b>"`), ep(1, 8, "La fine"), ep(1, 9, "La fine"), ep(2, 1, "Altra stagione")}
	for want, of := range map[string]struct {
		season   int
		episodes []int
	}{
		"S01E01 · Primo":                    {1, []int{1}},
		"S01E01-E02 · Primo / Secondo":      {1, []int{1, 2}},
		"S01E02-E03 · Secondo":              {1, []int{2, 3}},
		"S01E03-E04":                        {1, []int{3, 4}},
		"S01E03":                            {1, []int{3}},
		"S01E04":                            {1, []int{4}},
		"S01E05 · Episodio 4":               {1, []int{5}},
		"S01E06 · Due parole":               {1, []int{6}},
		`S01E07 · «Così» & "<b>poi</b>"`:    {1, []int{7}},
		"S01E08-E09 · La fine":              {1, []int{8, 9}},
		"S02E01 · Altra stagione":           {2, []int{1}},
		"S02E07":                            {2, []int{7}},
		"S01E06-E08 · Due parole / La fine": {1, []int{8, 6}},
	} {
		if got := WatchLine(of.season, of.episodes, known); got != want {
			t.Errorf("%v: %q, want %q", of, got, want)
		}
	}
}
