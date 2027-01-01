package absolute

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
)

// worn is a title as releases write it: cut, without a word, without its
// accents, with dots, with "1a parte" for "prima parte", in capitals, or
// another one altogether.
func worn(rnd *rand.Rand, title string) string {
	switch rnd.IntN(8) {
	case 0:
		if a, b, ok := strings.Cut(title, " - "); ok {
			title = []string{a, b}[rnd.IntN(2)]
		}
	case 1:
		if w := strings.Fields(title); len(w) > 2 {
			i := rnd.IntN(len(w))
			title = strings.Join(slices.Delete(w, i, i+1), " ")
		}
	case 2:
		title = strings.NewReplacer("à", "a'", "è", "e'", "é", "e'", "ì", "i'", "ò", "o'", "ù", "u'").Replace(title)
	case 3:
		title = strings.ReplaceAll(title, " ", ".")
	case 4:
		title = strings.NewReplacer("prima parte", "1a parte", "seconda parte", "2a parte", "(1)", "parte 1", "(2)", "parte 2").Replace(title)
	case 5:
		title = strings.ToUpper(title)
	case 6:
		title = "Un titolo tutto diverso, tradotto da un altro"
	}
	return title
}

// The right numbers are never stopped, whatever the names do to the titles:
// Italian or original, with the original ones known or not, with one season
// known or the whole show, single or two in a file.
func TestTheRightNumbersAreNeverStopped(t *testing.T) {
	show := duckOrders(t)[0]
	rnd := rand.New(rand.NewPCG(3, 4))
	files := 0
	for n := range 1000 {
		season := ofSeason(show, 1+n%4).Entries
		known := slices.Clone(season)
		if rnd.IntN(2) == 0 {
			known = slices.Clone(show.Entries)
		}
		if n%2 == 0 {
			for i := range known {
				known[i].Titles = known[i].Titles[:1]
			}
		}
		var pack []Titled
		for i := 0; i < len(season); i++ {
			e, lang := season[i], rnd.IntN(2)
			f := Titled{Path: fmt.Sprint(e.Episode), Season: e.Season, Episodes: []int{e.Episode}, Title: worn(rnd, e.Titles[lang])}
			if i+1 < len(season) && rnd.IntN(6) == 0 {
				i++
				f.Episodes = append(f.Episodes, season[i].Episode)
				f.Title += " & " + worn(rnd, season[i].Titles[lang])
			}
			if rnd.IntN(4) > 0 {
				pack = append(pack, f)
			}
		}
		files += len(pack)
		if out, stop := Against(pack, known); len(out) > 0 || stop {
			t.Fatalf("season %d: %d files stopped, the first %q (%v), taken for E%02d-E%02d", 1+n%4, len(out), out[0].File.Title, out[0].File.Episodes, out[0].First, out[0].Last)
		}
	}
	t.Logf("%d files, none stopped", files)
}

// The production order of DuckTales, numbers moved by one, two episodes that the
// release counts as one: they are stopped, and what is said of each file is
// right.
func TestNumbersOfAnotherOrderAreStopped(t *testing.T) {
	orders := duckOrders(t)
	rnd := rand.New(rand.NewPCG(5, 6))
	type file struct{ first, last, number int } // the entries of the season it holds, its number
	for _, c := range []struct {
		name string
		at   func(season []Entry, i int) file
	}{
		{"production", func(season []Entry, i int) file {
			p := ofSeason(orders[2], season[0].Season)
			return file{i, i, 1 + slices.IndexFunc(p.Entries, func(e Entry) bool { return e.Episode == season[i].Episode })}
		}},
		{"one behind", func(season []Entry, i int) file { return file{i, i, i} }},
		{"two in one", func(season []Entry, i int) file { return file{2 * i, 2*i + 1, i + 1} }},
	} {
		stopped, missed := 0, 0
		for n := range 500 {
			season := ofSeason(orders[0], 1+n%4).Entries
			known := season
			if rnd.IntN(2) == 0 {
				known = orders[0].Entries
			}
			var pack []Titled
			truth := map[string]file{}
			other := 0
			from, size := rnd.IntN(len(season)), 2+rnd.IntN(12)
			for i := from; i < from+size; i++ {
				f := c.at(season, i%len(season))
				if f.number < 1 || f.last >= len(season) || i >= len(season) {
					continue
				}
				lang := rnd.IntN(2)
				path, title := fmt.Sprint(i), season[f.first].Titles[lang]
				if f.last > f.first {
					title += " & " + season[f.last].Titles[lang]
				}
				pack = append(pack, Titled{path, season[0].Season, []int{f.number}, title})
				truth[path] = f
				if f.number < f.first+1 || f.number > f.last+1 {
					other++
				}
			}
			out, stop := Against(pack, known)
			for _, x := range out {
				f := truth[x.File.Path]
				if x.Season != season[0].Season || x.First != season[f.first].Episode || x.Last != season[f.last].Episode {
					t.Fatalf("%s: %q is said to be S%02dE%02d-E%02d, it is %v", c.name, x.File.Title, x.Season, x.First, x.Last, f)
				}
			}
			switch {
			case stop && other == 0:
				t.Fatalf("%s: stopped with the right numbers: %v", c.name, out)
			case stop:
				stopped++
			case other > 1:
				missed++
			}
		}
		t.Logf("%s: stopped %d, missed %d", c.name, stopped, missed)
		if missed*20 > stopped {
			t.Errorf("%s: %d missed, %d stopped", c.name, missed, stopped)
		}
	}
}

func TestAgainst(t *testing.T) {
	known := []Entry{
		{0, 1, []string{"Speciale di Natale"}}, {0, 2, []string{"Dietro le quinte"}},
		{1, 1, []string{"Serenity"}}, {1, 2, []string{"La fuga"}}, {1, 3, []string{"Il ritorno del re"}}, {1, 4, []string{"La fuga"}},
		{1, 5, []string{"Episodio 5"}}, {1, 6, []string{"Le nozze"}}, {1, 7, []string{"Il re è nudo"}},
		{1, 8, []string{"Il pilota"}}, {1, 9, []string{"Il pilota (seconda parte)"}},
		{1, 10, []string{"La corsa - Il traguardo"}}, {1, 11, []string{"La corsa - Il via"}},
		{2, 1, []string{"Ritorno a casa"}}, {2, 2, []string{"Titoli di coda"}}, {2, 3, []string{"La Serie Finta"}},
	}
	one := func(season, ep int, title string) Titled {
		return Titled{Path: title, Season: season, Episodes: []int{ep}, Title: title}
	}
	for _, c := range []struct {
		name  string
		files []Titled
		out   int
		stop  bool
	}{
		{"one alone, of another", []Titled{one(1, 2, "Serenity")}, 1, true},
		{"one alone, of another season", []Titled{one(2, 1, "Le nozze")}, 1, true},
		{"one alone, with the number of another season", []Titled{one(2, 1, "Serenity")}, 1, true},
		{"one that says it, one with an article only", []Titled{one(1, 2, "Serenity"), one(1, 3, "Il")}, 1, true},
		{"one alone, its own", []Titled{one(1, 1, "Serenity")}, 0, false},
		{"one alone, unknown", []Titled{one(1, 1, "Tutta un'altra storia")}, 0, false},
		{"a special, of another", []Titled{one(0, 1, "Dietro le quinte")}, 1, true},
		{"two swapped", []Titled{one(1, 1, "Le nozze"), one(1, 6, "Serenity"), one(1, 3, "Il ritorno del re")}, 2, true},
		{"one odd among others that agree", []Titled{one(1, 1, "Serenity"), one(1, 2, "Le nozze"), one(1, 3, "Il ritorno del re")}, 1, true},
		{"one odd, and not word for word", []Titled{one(1, 1, "Serenity"), one(1, 2, "Il ritorno del re Artù"), one(1, 7, "Il re è nudo")}, 1, false},
		{"two episodes with that title", []Titled{one(1, 1, "La fuga")}, 0, false},
		{"no title of its own on TMDB", []Titled{one(1, 5, "Serenity")}, 0, false},
		{"not on TMDB", []Titled{one(1, 19, "Serenity")}, 0, false},
		{"the second part, without saying so", []Titled{one(1, 9, "Il pilota")}, 0, false},
		{"the parts of a story, moved by one", []Titled{one(1, 10, "La corsa - Il via"), one(1, 11, "La corsa - Il traguardo")}, 2, true},
		{"a double with the two titles", []Titled{{"a", 1, []int{6, 7}, "Le nozze & Il re è nudo"}}, 0, false},
		{"two titles, the number of another", []Titled{one(1, 3, "Le nozze & Il re è nudo")}, 1, true},
		{"two titles, the number of the first", []Titled{one(1, 6, "Le nozze & Il re è nudo")}, 0, false},
		{"a number or an article only", []Titled{one(1, 1, "24"), one(1, 2, "Il")}, 0, false},
		{"the name of the show, one alone", []Titled{one(1, 1, "La.Serie.Finta")}, 0, false},
		{"the name of the show on one, a title on the other", []Titled{one(1, 1, "La Serie Finta"), one(1, 2, "Serenity")}, 1, true},
		{"the same text on two files", []Titled{one(1, 2, "Le nozze"), one(1, 3, "Le Nozze")}, 0, false},
		{"no titles", []Titled{one(1, 1, ""), one(1, 2, "")}, 0, false},
	} {
		if out, stop := Against(c.files, known, "La serie finta", "The Fake Show"); len(out) != c.out || stop != c.stop {
			t.Errorf("%s: %d against (%v), stop %v; want %d, %v", c.name, len(out), out, stop, c.out, c.stop)
		}
	}
}

// A release writes the titles without the accents, or with an apostrophe for
// them (review 571, 3.13). Two titles that are the same without them say nothing.
func TestTitlesWithoutTheirAccents(t *testing.T) {
	known := []Entry{
		{Season: 1, Episode: 1, Titles: []string{"Città"}},
		{Season: 1, Episode: 2, Titles: []string{"La verità"}},
		{Season: 1, Episode: 3, Titles: []string{"La città"}},
		{Season: 1, Episode: 4, Titles: []string{"Cenere"}},
		{Season: 1, Episode: 5, Titles: []string{"Citta"}},
	}
	for _, c := range []struct {
		episode int
		title   string
		want    string // the episode it is taken for, by both
	}{
		{2, "La citta'", "S01E03"},
		{2, "La.citta", "S01E03"},
		{2, "La citta’", "S01E03"},
		{2, "LA CITTÀ", "S01E03"},
		{2, "La citta\u0300", "S01E03"},
		{3, "La citta'", ""},
		{2, "La verita'", ""},
		{4, "Citta'", ""}, // the 1 or the 5
		{4, "Città", ""},
		{5, "Citta'", ""},
	} {
		f := Titled{Path: c.title, Season: 1, Episodes: []int{c.episode}, Title: c.title}
		got := ""
		if out, stop := Against([]Titled{f}, known); stop {
			got = out[0].Label()
		}
		placed := ByTitles([]Titled{f, {Path: "x", Season: 1, Episodes: []int{9}, Title: "Altro"}}, known)[0]
		by := ""
		if placed.How == ItsTitle {
			by = Contrast{Season: placed.Season, First: placed.First, Last: placed.Last}.Label()
		}
		if got != c.want || by != c.want {
			t.Errorf("%q with the number %d: against %q, by title %q, want %q", c.title, c.episode, got, by, c.want)
		}
	}
}
