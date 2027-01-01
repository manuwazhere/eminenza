// Package absolute matches the files of a pack in absolute numbering
// (DuckTales 001 … 100, no seasons in the names) to the seasons and episodes
// of TMDB. It is pure: the orders of TMDB (the regular one of the seasons
// and the episode groups) come in, rows with an outcome come out, and the
// caller decides what to do with them (deviation 12).
//
// What the real data of DuckTales (TMDB 720, December 2026) say, and the
// rules are made on: 100 files for 101 TMDB episodes; "Joined Order" has
// 101 entries in the very order of the seasons (a group refers to episodes
// that exist and leaves none out here); file 051 holds two stories, «Lo
// specchio magico & I Bassotti in fuorigioco», which are S01E51 and S01E52.
// So a file covers the next entry of the order, or the next two when its
// title holds both of their titles (separated by & or +) and they are
// consecutive episodes of the same season: that is what makes 100 files
// end exactly on 101 entries.
package absolute

import (
	"slices"
	"strings"
	"unicode"

	"github.com/manuwazhere/eminenza/internal/titles"
)

// File is a file of the pack: its number in the absolute numbering and the
// title after it ("" when the name has none).
type File struct {
	Path   string
	Number int
	Title  string
}

// Entry is an episode of TMDB in an order, with its titles (Italian first,
// then the original ones; empty titles are ignored).
type Entry struct {
	Season  int
	Episode int
	Titles  []string
}

// Order is one way TMDB orders the episodes: "Stagioni" (the regular one)
// or an episode group, already reduced to the seasons of the pack.
type Order struct {
	Name    string
	Entries []Entry
}

// Status is the outcome of a row.
type Status string

const (
	OK       Status = "ok"       // the title of the file is the one of its episode(s)
	NoTitle  Status = "notitle"  // the name has no title: matched by position only
	Unsaid   Status = "unsaid"   // by its number, which its title does not say (ByTitles)
	Mismatch Status = "mismatch" // the title is another one: matched by position only
	Missing  Status = "missing"  // no entry left for the file
)

// Row is a file with the season and episodes First..Last it holds.
type Row struct {
	File        File
	Season      int
	First, Last int
	Titles      []string // the Italian title of each episode, First..Last
	Status      Status
}

// Result is the matching of the files to one order. Fits: every file has
// its episodes and every entry of the order is in a file.
type Result struct {
	Order    string
	Rows     []Row
	Fits     bool
	Leftover int // entries of the order no file holds
}

// OKRows counts the rows whose title matched.
func (r Result) OKRows() int {
	n := 0
	for _, row := range r.Rows {
		if row.Status == OK {
			n++
		}
	}
	return n
}

// Plan is the matching of the files against every order.
type Plan struct {
	// Best is the result to show: the fitting one with the most rows that
	// match (the first order wins a tie), or the best of the others.
	Best Result
	// Auto: the plan can be applied without asking. Every row of Best is
	// OK and no other order fits with a different matching that also
	// matches every title.
	Auto bool
	// Reason says why it is not automatic, in Italian ("" when Auto).
	Reason string
	// Part: the files are some of the episodes only, known by their titles
	// (byTitle). The entries left over are not an error: they are missing.
	Part bool
}

// Numbers reports whether the files are numbered 1..N without gaps or
// doubles, and the first number that breaks it.
func Numbers(files []File) (ok bool, bad int) {
	seen := map[int]bool{}
	for _, f := range files {
		if f.Number < 1 || f.Number > len(files) || seen[f.Number] {
			return false, f.Number
		}
		seen[f.Number] = true
	}
	return true, 0
}

// Match matches files (numbered 1..N, see Numbers) to every order and says
// which result to use.
func Match(files []File, orders []Order) Plan {
	fs := slices.Clone(files)
	slices.SortFunc(fs, func(a, b File) int { return a.Number - b.Number })
	var results []Result
	for _, o := range orders {
		results = append(results, align(fs, o))
	}
	if len(results) == 0 {
		return Plan{Reason: "TMDB non ha un ordine delle puntate per queste stagioni"}
	}
	best := -1
	for i, r := range results {
		if best < 0 || better(r, results[best]) {
			best = i
		}
	}
	p := Plan{Best: results[best]}
	if !p.Best.Fits || p.Best.OKRows() < len(p.Best.Rows) {
		if part, ok := matchPart(fs, orders); ok {
			return part
		}
	}
	switch {
	case !p.Best.Fits:
		p.Reason = "il numero dei file non torna con le puntate di TMDB"
	case p.Best.OKRows() < len(p.Best.Rows):
		p.Reason = "alcune righe non hanno un titolo che corrisponde"
	default:
		for i, r := range results {
			if i != best && r.Fits && r.OKRows() == len(r.Rows) && !sameMatching(r, p.Best) {
				p.Reason = "due ordini di TMDB tornano tutti e due (" + p.Best.Order + ", " + r.Order + ")"
				return p
			}
		}
		p.Auto = true
	}
	return p
}

func better(a, b Result) bool {
	if a.Fits != b.Fits {
		return a.Fits
	}
	return a.OKRows() > b.OKRows()
}

func sameMatching(a, b Result) bool {
	if len(a.Rows) != len(b.Rows) {
		return false
	}
	for i := range a.Rows {
		x, y := a.Rows[i], b.Rows[i]
		if x.Season != y.Season || x.First != y.First || x.Last != y.Last {
			return false
		}
	}
	return true
}

// align walks the files in order along the entries of o: a file takes the
// next entry, or the next two when its title is the two of them (a joined
// episode, see the package comment).
func align(files []File, o Order) Result {
	r := Result{Order: o.Name}
	j := 0
	for _, f := range files {
		if j >= len(o.Entries) {
			r.Rows = append(r.Rows, Row{File: f, Status: Missing})
			continue
		}
		e := o.Entries[j]
		if j+1 < len(o.Entries) {
			n := o.Entries[j+1]
			if n.Season == e.Season && n.Episode == e.Episode+1 && joined(f.Title, e, n) {
				r.Rows = append(r.Rows, Row{File: f, Season: e.Season, First: e.Episode, Last: n.Episode, Titles: []string{first(e), first(n)}, Status: OK})
				j += 2
				continue
			}
		}
		st := Mismatch
		switch {
		case strings.TrimSpace(f.Title) == "":
			st = NoTitle
		case matches(f.Title, e):
			st = OK
		}
		r.Rows = append(r.Rows, Row{File: f, Season: e.Season, First: e.Episode, Last: e.Episode, Titles: []string{first(e)}, Status: st})
		j++
	}
	r.Leftover = len(o.Entries) - j
	r.Fits = r.Leftover == 0 && !slices.ContainsFunc(r.Rows, func(x Row) bool { return x.Status == Missing })
	return r
}

// matchPart matches the files by their titles to every order: ok when each has
// its episode, and the orders that find them all agree.
func matchPart(files []File, orders []Order) (p Plan, ok bool) {
	for _, o := range orders {
		r, found := byTitle(files, o)
		switch {
		case !found:
		case !ok:
			p, ok = Plan{Best: r, Auto: true, Part: r.Leftover > 0}, true
		case !sameMatching(p.Best, r):
			return Plan{}, false
		}
	}
	return p, ok
}

// place is where a file may be in an order: the entry at, or two from there.
type place struct{ at, n int }

// byTitle matches each file to the entry of o with its title, for a release with
// some of the episodes only (001-020), or whose numbers do not begin where the
// order does (066-075, the season 2 of DuckTales). The number alone does not say
// it: after a file with two episodes it is one behind. The titles say where the
// files are, and the numbers must agree: two in a row have entries in a row, and
// for each file missing between two there are one or two entries. ok only when
// there is one way to do it.
func byTitle(files []File, o Order) (r Result, ok bool) {
	places := make([][]place, len(files))
	for i, f := range files {
		if places[i] = placesOf(f.Title, o); len(places[i]) == 0 {
			return r, false
		}
	}
	var found [][]place
	var walk func(way []place)
	walk = func(way []place) {
		i := len(way)
		if i == len(files) || len(found) > 1 {
			found = append(found, slices.Clone(way))
			return
		}
		for _, p := range places[i] {
			if i > 0 {
				missing := files[i].Number - files[i-1].Number - 1
				skipped := p.at - way[i-1].at - way[i-1].n
				if missing < 0 || skipped < missing || skipped > 2*missing {
					continue
				}
			}
			walk(append(way, p))
		}
	}
	walk(nil)
	if len(files) == 0 || len(found) != 1 {
		return r, false
	}
	r.Order, r.Leftover = o.Name, len(o.Entries)
	for i, p := range found[0] {
		e, last := o.Entries[p.at], o.Entries[p.at+p.n-1]
		titles := []string{first(e)}
		if p.n == 2 {
			titles = append(titles, first(last))
		}
		r.Rows = append(r.Rows, Row{File: files[i], Season: e.Season, First: e.Episode, Last: last.Episode, Titles: titles, Status: OK})
		r.Leftover -= p.n
	}
	r.Fits = r.Leftover == 0
	return r, true
}

// placesOf are the entries of o with a title: the most like it, for the parts of
// a story differ by a few words only ("Il tesoro del sole d'oro - Viaggio nel
// Ronguay"). "A & B" is two entries in a row, or the one called so.
func placesOf(title string, o Order) (out []place) {
	mine := words(title)
	two := strings.ContainsAny(title, "&+")
	num, den := 1, 2 // as matches: more than half of the words
	for j, e := range o.Entries {
		if two && j+1 < len(o.Entries) {
			if n := o.Entries[j+1]; n.Season == e.Season && n.Episode == e.Episode+1 && joined(title, e, n) {
				out = append(out, place{j, 2})
				continue
			}
		}
		for _, t := range e.Titles {
			w := words(t)
			if two && !slices.Equal(w, mine) {
				continue
			}
			c, m := common(mine, w), max(len(mine), len(w))
			switch {
			case m == 0 || c*den < num*m || c*den == num*m && 2*c <= m:
				continue
			case c*den > num*m:
				num, den = c, m
				out = slices.DeleteFunc(out, func(p place) bool { return p.n == 1 })
			}
			if !slices.Contains(out, place{j, 1}) {
				out = append(out, place{j, 1})
			}
		}
	}
	return out
}

func first(e Entry) string {
	for _, t := range e.Titles {
		if strings.TrimSpace(t) != "" {
			return t
		}
	}
	return ""
}

// joined reports whether title is the titles of a and b, in this order,
// separated by & or +.
func joined(title string, a, b Entry) bool {
	for _, sep := range []string{"&", "+"} {
		parts := strings.Split(title, sep)
		if len(parts) == 2 && matches(parts[0], a) && matches(parts[1], b) {
			return true
		}
	}
	return false
}

// matches reports whether title is one of the titles of e: more than half
// of the words of the longer of the two in common ("I 3 paperi del Condor"
// is «I tre paperi del Condor», "Top Jet" is not «00-Jet»).
func matches(title string, e Entry) bool {
	a := words(title)
	if len(a) == 0 {
		return false
	}
	for _, t := range e.Titles {
		b := words(t)
		if len(b) == 0 {
			continue
		}
		if 2*common(a, b) > max(len(a), len(b)) {
			return true
		}
	}
	return false
}

// words are the words of a title in lower case and without accents, as the
// releases write them: «La verità», "La verita'" and "LA VERITA" are the same.
func words(s string) []string {
	return strings.FieldsFunc(titles.Fold(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

func common(a, b []string) int {
	left := map[string]int{}
	for _, w := range b {
		left[w]++
	}
	n := 0
	for _, w := range a {
		if left[w] > 0 {
			left[w]--
			n++
		}
	}
	return n
}
