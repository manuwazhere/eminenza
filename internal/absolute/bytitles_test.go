package absolute

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
)

func TestByTitles(t *testing.T) {
	var known []Entry
	for i, title := range []string{"Il pilota", "La fuga", "Fly", "Le nozze", "Il re è nudo", "Serenity", "Un lungo addio", "Ritorno a casa"} {
		known = append(known, Entry{1, i + 1, []string{title}})
	}
	known = append(known, Entry{2, 1, []string{"Tutto da capo"}}, Entry{2, 2, []string{"La Serie Finta"}})
	// A file is "number title"; the result, by file, the episodes and what says
	// them: "" its number, "t" its title, "b" the files beside it, "?" nothing.
	for _, c := range []struct{ name, files, want string }{
		{"one more, from the third on", "1 Il pilota|2 La fuga|4 Fly|5 Le nozze|6 Il re è nudo|7 Serenity|8 Un lungo addio|9 Ritorno a casa",
			"1 2 3t 4t 5t 6t 7t 8t"},
		{"one more, some without a title", "1 Il pilota|2|4|5 Le nozze|6 Il re è nudo|7|8 Un lungo addio|9 Ritorno a casa",
			"1 2 3b 4t 5t 6b 7t 8t"},
		{"one more, the last without a title", "1 Il pilota|2 La fuga|4 Fly|5 Le nozze|6 Il re è nudo|7 Serenity|8 Un lungo addio|9",
			"1 2 3t 4t 5t 6t 7t 8b"},
		{"one less, a title translated in another way", "1 Il pilota|2 Fly|3 Matrimonio in vista|4 Il re è nudo|5 Serenity",
			"1 3t 4b 5t 6t"},
		{"two swapped, another without a title", "1 Il pilota|2 Fly|3 La fuga|4|5 Il re è nudo",
			"1 3t 2t 4 5"},
		{"two in one", "1 Il pilota & La fuga|2 Fly & Le nozze|3 Il re è nudo & Serenity",
			"1-2t 3-4t 5-6t"},
		{"in no order, one without a title in a whole season", "1 Serenity|2 Ritorno a casa|3 Il pilota|4|5 La fuga|6 Fly|7 Le nozze|8 Un lungo addio",
			"6t 8t 1t 5b 2t 3t 4t 7t"},
		{"all but one, and an extra", "1 Il pilota|2 La fuga|3 Le nozze|4 Fly|6 Serenity|7 Un lungo addio|8 Ritorno a casa|12 Dietro le quinte",
			"1 2 4t 3t 6 7 8 ?"},
		{"nearly the title of another", "2 Un lungo addio triste|7 La fuga", "7t 2t"},
		{"in no order, two without a title", "1 Serenity|2 Ritorno a casa|3 Il pilota|4|5 La fuga|6|7 Le nozze|8 Un lungo addio",
			"6t 8t 1t ? 2t ? 4t 7t"},
		{"the first, that may be two", "1|2 Fly|3 Le nozze|4 Il re è nudo", "? 3t 4t 5t"},
		{"another season", "1 Tutto da capo", "2x1t"},
		{"the name of the show on two", "1 La serie finta|2 Fly|3 La Serie Finta|4 Il re è nudo", "? 3t 4b 5t"},
		{"its own, cut", "1 Pilota|7 Lungo addio|4 Fly", "1 3t 7"},
		{"a number that is of none, and a title of none", "2 Fly|3 Le nozze|12 Dietro le quinte", "3t 4t ?"},
	} {
		var files []Titled
		for _, f := range strings.Split(c.files, "|") {
			n, title, _ := strings.Cut(f, " ")
			var e int
			fmt.Sscan(n, &e)
			files = append(files, Titled{Path: f, Season: 1, Episodes: []int{e}, Title: title})
		}
		var got []string
		for _, p := range ByTitles(files, known, "La Serie Finta") {
			s := fmt.Sprint(p.First)
			if p.Last > p.First {
				s += fmt.Sprintf("-%d", p.Last)
			}
			if p.Season != 1 {
				s = fmt.Sprintf("%dx%s", p.Season, s)
			}
			switch p.How {
			case ItsTitle:
				s += "t"
			case Beside:
				s += "b"
			case Nowhere:
				s = "?"
			}
			got = append(got, s)
		}
		if strings.Join(got, " ") != c.want {
			t.Errorf("%s:\n got  %s\n want %s", c.name, strings.Join(got, " "), c.want)
		}
	}
}

// The seasons of DuckTales in the production order, with one more or one less
// than TMDB, or two in a file, and a title missing here and there: no file is
// given an episode it is not, but two without a title that changed places
// between them, and no two the same.
func TestByTitlesOnDuckTales(t *testing.T) {
	orders := duckOrders(t)
	rnd := rand.New(rand.NewPCG(7, 8))
	placed, wrong, nowhere := map[string]int{}, map[string]int{}, map[string]int{}
	kinds := []string{"production", "one more", "one less", "two in one"}
	for n := range 400 {
		season, kind := ofSeason(orders[0], 1+n%4).Entries, kinds[rnd.IntN(4)]
		at := 1 + rnd.IntN(len(season)-1)
		var files []Titled
		truth := map[string][2]int{}
		for i := 0; i < len(season); i++ {
			first, last, number := i, i, i+1
			switch kind {
			case "production":
				p := ofSeason(orders[2], season[0].Season)
				number = 1 + slices.IndexFunc(p.Entries, func(e Entry) bool { return e.Episode == season[i].Episode })
			case "one more":
				if i >= at {
					number++
				}
			case "one less":
				if i == at {
					continue
				}
				if i > at {
					number--
				}
			case "two in one":
				if i+1 == len(season) {
					continue
				}
				i++
				last, number = i, 1+first/2
			}
			lang := rnd.IntN(2)
			title := season[first].Titles[lang]
			if last > first {
				title += " & " + season[last].Titles[lang]
			}
			if rnd.IntN(8) == 0 {
				title = ""
			}
			f := Titled{Path: fmt.Sprint(number), Season: season[0].Season, Episodes: []int{number}, Title: title}
			files = append(files, f)
			truth[f.Path] = [2]int{season[first].Episode, season[last].Episode}
		}
		if _, stop := Against(files, season); !stop {
			continue // the numbers are right, or nothing says that they are not
		}
		has := map[int]bool{}
		for _, p := range ByTitles(files, season) {
			if p.How == Nowhere {
				nowhere[kind]++
				continue
			}
			placed[kind]++
			if truth[p.File.Path] != [2]int{p.First, p.Last} {
				wrong[kind]++
				if p.File.Title != "" {
					t.Errorf("%s: %q is said to be %d-%d, it is %v", kind, p.File.Title, p.First, p.Last, truth[p.File.Path])
				}
			}
			for e := p.First; e <= p.Last; e++ {
				if has[e] {
					t.Errorf("%s: two files for the episode %d", kind, e)
				}
				has[e] = true
			}
		}
	}
	for _, kind := range kinds {
		t.Logf("%-10s %5d placed, %d wrong, %d nowhere", kind, placed[kind], wrong[kind], nowhere[kind])
		if kind != "production" && wrong[kind] > 0 || wrong[kind]*100 > placed[kind] || placed[kind] == 0 {
			t.Errorf("%s: %d wrong of %d", kind, wrong[kind], placed[kind])
		}
	}
}
