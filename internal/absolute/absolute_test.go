package absolute

import (
	"bufio"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/release"
)

// Real data of DuckTales (TMDB 720): the 100 files of one pack numbered
// across the seasons and the JSON of TMDB.

func readJSON(t *testing.T, name string, v any) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
}

func duckFiles(t *testing.T) []File {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", "ducktales_files.txt"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []File
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		p := line[:strings.LastIndexByte(line, ' ')]
		n, title, ok := release.AbsoluteNumber(path.Base(p))
		if !ok {
			t.Fatalf("not an absolute name: %q", p)
		}
		out = append(out, File{Path: p, Number: n, Title: title})
	}
	if len(out) != 100 {
		t.Fatalf("%d files, want 100", len(out))
	}
	return out
}

// duckSeasons is the regular order of the four seasons, Italian and English titles.
func duckSeasons(t *testing.T) (Order, map[[2]int][]string) {
	t.Helper()
	titles := map[[2]int][]string{}
	o := Order{Name: "Stagioni"}
	for s := 1; s <= 4; s++ {
		var it, en struct {
			Episodes []struct {
				Number int    `json:"episode_number"`
				Name   string `json:"name"`
			} `json:"episodes"`
		}
		readJSON(t, fmt.Sprintf("season-%d-it.json", s), &it)
		readJSON(t, fmt.Sprintf("season-%d-en.json", s), &en)
		for i, e := range it.Episodes {
			ts := []string{e.Name, en.Episodes[i].Name}
			titles[[2]int{s, e.Number}] = ts
			o.Entries = append(o.Entries, Entry{Season: s, Episode: e.Number, Titles: ts})
		}
	}
	return o, titles
}

func duckGroup(t *testing.T, name string, titles map[[2]int][]string) Order {
	t.Helper()
	var g struct {
		Name   string `json:"name"`
		Groups []struct {
			Order    int `json:"order"`
			Episodes []struct {
				Season int `json:"season_number"`
				Number int `json:"episode_number"`
				Order  int `json:"order"`
			} `json:"episodes"`
		} `json:"groups"`
	}
	readJSON(t, name, &g)
	o := Order{Name: g.Name}
	for _, gr := range g.Groups { // already in order in these files
		for _, e := range gr.Episodes {
			o.Entries = append(o.Entries, Entry{Season: e.Season, Episode: e.Number, Titles: titles[[2]int{e.Season, e.Number}]})
		}
	}
	return o
}

func duckOrders(t *testing.T) []Order {
	seasons, titles := duckSeasons(t)
	return []Order{seasons, duckGroup(t, "group-joined.json", titles), duckGroup(t, "group-production.json", titles)}
}

func row(t *testing.T, r Result, n int) Row {
	t.Helper()
	for _, x := range r.Rows {
		if x.File.Number == n {
			return x
		}
	}
	t.Fatalf("no row for file %d", n)
	return Row{}
}

// The whole pack: 100 files on 101 episodes, 051 holds S01E51 and S01E52,
// everything after moves by one, and it is automatic ("Joined Order" is the
// order of the seasons, so it is the same matching, not a second one).
func TestDuckTales(t *testing.T) {
	files := duckFiles(t)
	if ok, bad := Numbers(files); !ok {
		t.Fatalf("Numbers: bad %d", bad)
	}
	p := Match(files, duckOrders(t))
	if !p.Auto || p.Reason != "" || !p.Best.Fits || p.Best.Order != "Stagioni" {
		t.Fatalf("plan: auto %v, reason %q, fits %v, order %q", p.Auto, p.Reason, p.Best.Fits, p.Best.Order)
	}
	for _, c := range []struct{ n, season, first, last int }{
		{1, 1, 1, 1}, {50, 1, 50, 50}, {51, 1, 51, 52}, {52, 1, 53, 53}, {65, 1, 66, 66},
		{66, 2, 1, 1}, {75, 2, 10, 10}, {76, 3, 1, 1}, {93, 3, 18, 18}, {94, 4, 1, 1}, {100, 4, 7, 7},
	} {
		r := row(t, p.Best, c.n)
		if r.Season != c.season || r.First != c.first || r.Last != c.last || r.Status != OK {
			t.Errorf("file %03d = S%02dE%02d-E%02d %s, want S%02dE%02d-E%02d ok", c.n, r.Season, r.First, r.Last, r.Status, c.season, c.first, c.last)
		}
	}
	if r := row(t, p.Best, 51); len(r.Titles) != 2 || r.Titles[0] != "Lo specchio magico" || r.Titles[1] != "I Bassotti in fuorigioco" {
		t.Errorf("titles of 051 = %q", r.Titles)
	}
	if p.Best.OKRows() != 100 {
		t.Errorf("ok rows = %d, want 100", p.Best.OKRows())
	}
}

// The production order has 101 entries too, but in another order: it
// fits the count and not the titles, and it never wins.
func TestDuckTalesProductionOrderAlone(t *testing.T) {
	orders := duckOrders(t)
	p := Match(duckFiles(t), orders[2:])
	if p.Auto || p.Best.OKRows() > 20 {
		t.Errorf("production order: auto %v, %d ok rows", p.Auto, p.Best.OKRows())
	}
}

func TestMissingNumber(t *testing.T) {
	files := duckFiles(t)
	var less []File
	for _, f := range files {
		if f.Number != 37 {
			less = append(less, f)
		}
	}
	if ok, bad := Numbers(less); ok || bad != 100 {
		t.Errorf("Numbers without 037 = %v, %d; want false at 100", ok, bad)
	}
	files[3].Number = files[4].Number
	if ok, _ := Numbers(files); ok {
		t.Error("Numbers with a double = true")
	}
}

func TestADifferentTitle(t *testing.T) {
	files := duckFiles(t)
	for i := range files {
		if files[i].Number == 10 {
			files[i].Title = "Zio Paperone e il mistero del Klondike"
		}
	}
	p := Match(files, duckOrders(t))
	if p.Auto || p.Reason != "alcune righe non hanno un titolo che corrisponde" {
		t.Fatalf("plan: auto %v, reason %q", p.Auto, p.Reason)
	}
	if r := row(t, p.Best, 10); r.Status != Mismatch || r.Season != 1 || r.First != 10 {
		t.Errorf("row 010 = %+v, want S01E10 by position, mismatch", r)
	}
	if r := row(t, p.Best, 11); r.Status != OK {
		t.Errorf("row 011 = %s, want ok", r.Status)
	}
}

func TestNamesWithoutTitles(t *testing.T) {
	files := duckFiles(t)
	for i := range files {
		files[i].Title = ""
	}
	p := Match(files, duckOrders(t))
	// Without titles the joined episode cannot be seen: 100 files on 101
	// entries leave one over, and never automatic (decision 3: always a plan).
	if p.Auto || p.Best.Fits || p.Best.Leftover != 1 || p.Reason != "il numero dei file non torna con le puntate di TMDB" {
		t.Errorf("plan: auto %v, fits %v, leftover %d, reason %q", p.Auto, p.Best.Fits, p.Best.Leftover, p.Reason)
	}
	if r := row(t, p.Best, 7); r.Status != NoTitle {
		t.Errorf("row 007 = %s, want notitle", r.Status)
	}
	// Same count, no titles: fits by position, still a plan.
	two := []File{{Path: "a", Number: 1}, {Path: "b", Number: 2}}
	o := Order{Name: "Stagioni", Entries: []Entry{{1, 1, []string{"Uno"}}, {1, 2, []string{"Due"}}}}
	if p := Match(two, []Order{o}); p.Auto || !p.Best.Fits || p.Best.Rows[1].First != 2 {
		t.Errorf("same count without titles: %+v", p)
	}
}

func TestTwoOrdersThatBothMatch(t *testing.T) {
	files := []File{{Path: "a", Number: 1, Title: "L'inizio"}, {Path: "b", Number: 2, Title: "La fine"}}
	a := Order{Name: "Stagioni", Entries: []Entry{{1, 1, []string{"L'inizio"}}, {1, 2, []string{"La fine"}}}}
	b := Order{Name: "DVD", Entries: []Entry{{2, 1, []string{"L'inizio"}}, {2, 2, []string{"La fine"}}}}
	p := Match(files, []Order{a, b})
	if p.Auto || !strings.Contains(p.Reason, "due ordini") || p.Best.Order != "Stagioni" {
		t.Errorf("two orders: auto %v, reason %q, best %q", p.Auto, p.Reason, p.Best.Order)
	}
	// The same matching twice is one.
	if p := Match(files, []Order{a, a}); !p.Auto {
		t.Errorf("the same order twice: %q", p.Reason)
	}
}

// Two stories joined across two seasons are no joined episode: the file
// takes only the first by position, and the count does not end.
func TestJoinedAcrossSeasons(t *testing.T) {
	files := []File{{Path: "a", Number: 1, Title: "Le nozze di Zio Paperone & Il tempo delle pietre"}}
	o := Order{Name: "Stagioni", Entries: []Entry{{1, 66, []string{"Le nozze di Zio Paperone"}}, {2, 1, []string{"Il tempo delle pietre"}}}}
	p := Match(files, []Order{o})
	if p.Auto || p.Best.Fits || p.Best.Rows[0].Last != 66 {
		t.Errorf("across seasons: %+v", p)
	}
	// Consecutive in the same season: joined.
	o.Entries[1] = Entry{1, 67, []string{"Il tempo delle pietre"}}
	if p := Match(files, []Order{o}); !p.Auto || p.Best.Rows[0].Last != 67 {
		t.Errorf("same season: %+v", p)
	}
	// Not consecutive: not joined.
	o.Entries[1] = Entry{1, 68, []string{"Il tempo delle pietre"}}
	if p := Match(files, []Order{o}); p.Auto {
		t.Errorf("not consecutive: %+v", p)
	}
}

func TestMatchesTitles(t *testing.T) {
	for _, c := range []struct {
		file, tmdb string
		want       bool
	}{
		{"Il tesoro del sole d'oro - I 3 paperi del Condor", "Il tesoro del sole d'oro - I tre paperi del Condor", true},
		{"Fuga da Acquatraz", "Fuga da Aquatraz", true},
		{"C'era una volta la Numero 1", "C'era una volta la Numero Uno", true},
		{"Il tocco magico - Prima parte", "Il tocco magico (prima parte)", true},
		{"Top Jet", "00-Jet", false},
		{"Verdure stellari", "Piume della giungla", false},
		{"", "Piume della giungla", false},
	} {
		if got := matches(c.file, Entry{Titles: []string{c.tmdb}}); got != c.want {
			t.Errorf("matches(%q, %q) = %v, want %v", c.file, c.tmdb, got, c.want)
		}
	}
}

// ofSeason is o with the entries of one season only.
func ofSeason(o Order, season int) Order {
	return Order{Name: o.Name, Entries: slices.DeleteFunc(slices.Clone(o.Entries), func(e Entry) bool { return e.Season != season })}
}

// Every piece of DuckTales, in a row or with files missing, with the numbers of
// the pack or its own from 1, on the whole show or on the season alone: what is
// automatic is right, episode by episode, and nearly all of it is automatic.
func TestEveryPartOfDuckTales(t *testing.T) {
	files, orders := duckFiles(t), duckOrders(t)
	slices.SortFunc(files, func(a, b File) int { return a.Number - b.Number })
	truth := map[string]Row{}
	for _, r := range Match(files, orders).Best.Rows {
		truth[r.File.Path] = r
	}
	auto, asked := 0, 0
	try := func(what string, part []File, orders []Order) {
		t.Helper()
		p := Match(part, orders)
		if !p.Auto {
			asked++
			return
		}
		auto++
		if len(p.Best.Rows) != len(part) {
			t.Fatalf("%s: %d rows for %d files", what, len(p.Best.Rows), len(part))
		}
		held := 0
		for _, r := range p.Best.Rows {
			w := truth[r.File.Path]
			if r.Season != w.Season || r.First != w.First || r.Last != w.Last {
				t.Fatalf("%s: %s = S%02dE%02d-E%02d, want S%02dE%02d-E%02d", what, r.File.Path, r.Season, r.First, r.Last, w.Season, w.First, w.Last)
			}
			held += r.Last - r.First + 1
		}
		if n := len(orders[0].Entries); p.Part != (held < n) || p.Best.Leftover != n-held {
			t.Fatalf("%s: part %v, left over %d, of %d entries %d are in the files", what, p.Part, p.Best.Leftover, n, held)
		}
	}
	renumbered := func(part []File) []File {
		part = slices.Clone(part)
		for i := range part {
			part[i].Number = i + 1
		}
		return part
	}
	rnd := rand.New(rand.NewPCG(1, 2))
	for a := 0; a < len(files); a += 1 + a%3 {
		for _, n := range []int{2, 3, 5, 8, 13, 30, 65} {
			b := a + n
			if b > len(files) {
				break
			}
			part := files[a:b]
			what := fmt.Sprintf("%03d-%03d", part[0].Number, part[len(part)-1].Number)
			try(what, part, orders)
			try(what+" from 1", renumbered(part), orders)
			if s := truth[part[0].Path].Season; s == truth[part[len(part)-1].Path].Season {
				own := []Order{ofSeason(orders[0], s), ofSeason(orders[1], s), ofSeason(orders[2], s)}
				try(what+" of its season", part, own)
				try(what+" of its season from 1", renumbered(part), own)
			}
			holes := slices.DeleteFunc(slices.Clone(part), func(File) bool { return rnd.IntN(5) == 0 })
			if len(holes) > 1 {
				try(what+" with holes", holes, orders)
			}
		}
	}
	t.Logf("automatic %d, asked %d", auto, asked)
	if asked*20 > auto {
		t.Errorf("too many are asked: %d, automatic %d", asked, auto)
	}
}

// A part is never guessed: a title that is of no episode, of two, or of an
// episode where the number cannot be.
func TestAPartIsNotGuessed(t *testing.T) {
	o := Order{Name: "Stagioni", Entries: []Entry{
		{1, 1, []string{"Il pilota"}}, {1, 2, []string{"La fuga"}}, {1, 3, []string{"Il ritorno"}}, {1, 4, []string{"La fuga"}}, {1, 5, []string{"Fine dei giochi"}},
	}}
	for _, c := range []struct {
		name  string
		files []File
		auto  bool
	}{
		{"1 and 3", []File{{"a", 1, "Il pilota"}, {"b", 3, "Il ritorno"}}, true},
		{"another title", []File{{"a", 1, "Il pilota"}, {"b", 2, "Tutta un'altra storia"}}, false},
		{"no title", []File{{"a", 1, "Il pilota"}, {"b", 2, ""}}, false},
		{"a title of two episodes, after the first", []File{{"a", 1, "Il pilota"}, {"b", 2, "La fuga"}}, true},
		{"a title of two episodes, alone", []File{{"a", 1, "La fuga"}}, false},
		{"in a row, and not on TMDB", []File{{"a", 1, "Il pilota"}, {"b", 2, "Il ritorno"}}, false},
		{"the other way round", []File{{"a", 1, "Il ritorno"}, {"b", 2, "Il pilota"}}, false},
		{"two stories, one of another season", []File{{"a", 1, "Il pilota"}, {"b", 3, "Il ritorno & Un'altra"}}, false},
	} {
		if p := Match(c.files, []Order{o}); p.Auto != c.auto || p.Part != c.auto {
			t.Errorf("%s: automatic %v, part %v (%s)", c.name, p.Auto, p.Part, p.Reason)
		}
	}
}
