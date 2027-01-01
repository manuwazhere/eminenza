package view

import (
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/tmdb"
)

func TestRequestSummary(t *testing.T) {
	t.Parallel()
	s1 := SeasonChoice{Number: 1, Aired: 8}
	s2 := SeasonChoice{Number: 2, Aired: 3, Unaired: 5}
	s3 := SeasonChoice{Number: 3, Unaired: 10}
	for _, c := range []struct {
		name          string
		chosen        []SeasonChoice
		follow, ended bool
		addable       int
		want          string
	}{
		{"none", nil, false, false, 0, "Scegli almeno una stagione."},
		{"none, following", nil, true, false, 0, "Per ora non c'è niente da chiedere: le stagioni che usciranno verranno prese in carico da sole."},
		{"none, following, a season to add", nil, true, false, 2, "Scegli le stagioni da aggiungere."},
		{"none, not following, a season to add", nil, false, false, 2, "Scegli almeno una stagione."},
		{"A", []SeasonChoice{s1}, false, true, 0, "Verranno cercati subito 8 episodi usciti della stagione 1."},
		{"A open", []SeasonChoice{s1}, false, false, 0, "Verranno cercati subito 8 episodi usciti della stagione 1. Gli episodi che usciranno dopo non verranno cercati."},
		{"unaired without follow", []SeasonChoice{s1, s2}, false, false, 0, "Verranno cercati subito 11 episodi usciti delle stagioni 1 e 2. 5 episodi non ancora usciti non verranno cercati: attiva «Segui» per averli."},
		{"B", []SeasonChoice{s1, s2}, true, false, 0, "Verranno cercati subito 11 episodi usciti delle stagioni 1 e 2. In futuro verranno cercati anche i nuovi episodi e le stagioni che usciranno."},
		{"D", []SeasonChoice{s1, s2, s3}, true, false, 0, "Verranno cercati subito 11 episodi usciti delle stagioni 1–3. In futuro verranno cercati anche i nuovi episodi e le stagioni che usciranno."},
		{"nothing aired", []SeasonChoice{s3}, true, false, 0, "Per ora non c'è niente da cercare: nessun episodio è ancora uscito. In futuro verranno cercati anche i nuovi episodi e le stagioni che usciranno."},
		{"one", []SeasonChoice{{Number: 1, Aired: 1}}, false, true, 0, "Verrà cercato subito 1 episodio uscito della stagione 1."},
		{"one unaired", []SeasonChoice{{Number: 1, Aired: 2, Unaired: 1}}, false, false, 0, "Verranno cercati subito 2 episodi usciti della stagione 1. 1 episodio non ancora uscito non verrà cercato: attiva «Segui» per averli."},
	} {
		if got := RequestSummary(c.chosen, c.follow, c.ended, c.addable); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
}

func TestSeasonChoicesAndDefault(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	past, future := now.AddDate(-1, 0, 0), now.AddDate(0, 3, 0)
	sh := tmdb.Show{Status: "Returning Series", Seasons: []tmdb.SeasonSummary{
		{Number: 0, EpisodeCount: 3, AirDate: past},
		{Number: 1, EpisodeCount: 8, AirDate: past},
		{Number: 2, EpisodeCount: 10, AirDate: now.AddDate(0, -1, 0)},
		{Number: 3, EpisodeCount: 10, AirDate: future},
		{Number: 4, EpisodeCount: 0},
	}}
	reads := 0
	got := SeasonChoices(sh, now, func(n int) (tmdb.Season, error) {
		reads++
		var eps []tmdb.Episode
		for i := 1; i <= 10; i++ {
			eps = append(eps, tmdb.Episode{Number: i, AirDate: now.AddDate(0, 0, (i-4)*7)})
		}
		return tmdb.Season{Number: n, Episodes: eps}, nil
	})
	want := []SeasonChoice{{1, 8, 0}, {2, 4, 6}, {3, 0, 10}, {4, 0, 0}}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("season %d: got %+v want %+v", i+1, got[i], want[i])
		}
	}
	if reads != 1 {
		t.Errorf("read %d seasons, want only the newest started", reads)
	}
}

func TestSeasonRangesAndLargeRequests(t *testing.T) {
	t.Parallel()
	for in, want := range map[string][]int{
		"1":             {1},
		"1 e 2":         {1, 2},
		"1–3":           {1, 2, 3},
		"1–28":          seq(1, 28),
		"1–12 e 14–20":  append(seq(1, 12), seq(14, 20)...),
		"1, 3 e 5–7":    {1, 3, 5, 6, 7},
		"2, 4 e 6":      {6, 2, 4},
		"1–3, 5, 7 e 9": {1, 2, 3, 5, 7, 9},
	} {
		if got := SeasonRanges(want); got != in {
			t.Errorf("SeasonRanges(%v) = %q, want %q", want, got, in)
		}
	}
	var big []SeasonChoice
	for n := 1; n <= 28; n++ {
		big = append(big, SeasonChoice{Number: n, Aired: 10})
	}
	got := RequestSummary(big, false, true, 0)
	if !strings.Contains(got, "delle stagioni 1–28") || !strings.Contains(got, "sono 280 episodi in tutto") {
		t.Errorf("big = %q", got)
	}
	small := RequestSummary(big[:15], false, true, 0) // exactly 150: not above the limit
	if strings.Contains(small, "Attenzione") {
		t.Errorf("150 episodes are not above the limit: %q", small)
	}
}

func seq(a, b int) []int {
	var out []int
	for i := a; i <= b; i++ {
		out = append(out, i)
	}
	return out
}
