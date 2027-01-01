package absolute

import (
	"slices"
	"strings"
)

// How is what a file is given its episodes by.
type How int

const (
	ItsNumber How = iota // its number, which is the one of its title
	ItsTitle             // its title
	Kept                 // its number, for want of better: its title says nothing, and the files beside it do not deny it
	Beside               // nothing of its own: the place that the files beside it leave
	Nowhere              // nothing says it, or no episode has its number
)

// Placed is a file with the episodes it holds, First to Last of Season (Nowhere:
// those of its number).
type Placed struct {
	File        Titled
	Season      int
	First, Last int
	How         How
}

// ByTitles are the episodes of the files of a season that is in another order
// than the one of TMDB, for a person to confirm. A title says its episode, or
// the two in a row of "A & B", wherever the number is, one that TMDB does not
// have too, and a short one ("Fly") when it is that one word for word. A file
// whose title says nothing keeps its number when the files that moved only
// changed places among themselves (Kept, to be checked: it may have changed place
// with another whose title says nothing); else its number is worth as much as those
// around it: it goes where they leave it a place, and nowhere when they do not
// say one place only.
func ByTitles(files []Titled, known []Entry, show ...string) []Placed {
	no := noTitles(files, show)
	out := make([]Placed, 0, len(files))
	for _, f := range files {
		p := Placed{File: f, Season: f.Season, First: f.Episodes[0], Last: f.Episodes[len(f.Episodes)-1], How: Nowhere}
		if is, ok := titleSays(f, known, no); ok {
			if first, last := is[0].Episode, is[len(is)-1].Episode; is[0].Season == p.Season && p.First <= first && last <= p.Last {
				p.How = ItsNumber // a double may have the title of one of the two
			} else {
				p.Season, p.First, p.Last, p.How = is[0].Season, first, last, ItsTitle
			}
		}
		out = append(out, p)
	}
	slices.SortStableFunc(out, func(a, b Placed) int { return slices.Compare(a.File.Episodes, b.File.Episodes) })
	free := func(season, first, last int) bool {
		for e := first; e <= last; e++ {
			if !slices.ContainsFunc(known, func(k Entry) bool { return k.Season == season && k.Episode == e }) ||
				slices.ContainsFunc(out, func(p Placed) bool { return p.How != Nowhere && p.Season == season && p.First <= e && e <= p.Last }) {
				return false
			}
		}
		return true
	}
	inOrder, last := true, 0 // the episodes grow with the numbers: some are more or less, none swapped
	var from, to [][2]int    // the numbers and the episodes of the files that moved
	for _, p := range out {
		if p.How == Nowhere {
			continue
		}
		inOrder, last = inOrder && p.Season == p.File.Season && p.First > last, p.Last
		if p.How == ItsTitle {
			for _, e := range p.File.Episodes {
				from = append(from, [2]int{p.File.Season, e})
			}
			for e := p.First; e <= p.Last; e++ {
				to = append(to, [2]int{p.Season, e})
			}
		}
	}
	byNumber := func(a, b [2]int) int { return slices.Compare(a[:], b[:]) }
	slices.SortFunc(from, byNumber)
	slices.SortFunc(to, byNumber)
	swapped := slices.Equal(from, to)
	moved := func(k int) (by int, ok bool) {
		if k < 0 || k >= len(out) || out[k].How == Nowhere || out[k].Season != out[k].File.Season {
			return 0, false
		}
		return out[k].First - out[k].File.Episodes[0], true
	}
	for i := 0; i < len(out); i++ {
		if out[i].How != Nowhere {
			continue
		}
		j := i // out[i:j] say nothing
		for j < len(out) && out[j].How == Nowhere {
			j++
		}
		// They have moved as much as those before and after, when these agree, or as
		// the two nearest of the only side there is; or they fill the room left.
		before, okB := moved(i - 1)
		after, okA := moved(j)
		by, sure, side, room := before, okB && okA && before == after, false, false
		switch {
		case swapped:
			by, sure = 0, true
		case okB && !okA:
			two, ok := moved(i - 2)
			sure, side = ok && two == before, true
		case okA && !okB:
			two, ok := moved(j + 1)
			by, sure, side = after, ok && two == after, true
		case okA && okB && !sure && out[j].First-out[i-1].Last-1 == j-i && !slices.ContainsFunc(out[i:j], func(p Placed) bool { return p.Last > p.First }):
			sure, room = true, true
		}
		for k := i; k < j && sure && (inOrder || by == 0 && !room); k++ {
			p := &out[k]
			if room { // one each, in order
				by = out[k-1].Last + 1 - p.First
			}
			if !free(p.Season, p.First+by, p.Last+by) || side && by != 0 && free(p.Season, p.First, p.Last) {
				continue // no place, or two
			}
			p.First, p.Last, p.How = p.First+by, p.Last+by, Beside
			if by == 0 {
				p.How = Kept
			}
		}
		i = j
	}
	// The only file left, for the only episode left.
	left, episode := -1, 0
	for i, p := range out {
		if p.How == Nowhere {
			if left >= 0 {
				return out
			}
			left = i
		}
	}
	for _, k := range known {
		if left >= 0 && k.Season == out[left].File.Season && free(k.Season, k.Episode, k.Episode) {
			if episode > 0 {
				return out
			}
			episode = k.Episode
		}
	}
	if episode > 0 && slices.ContainsFunc(known, func(k Entry) bool { return k.Season == out[left].Season && k.Episode == out[left].First }) {
		out[left].First, out[left].Last, out[left].How = episode, episode, Beside // a number of none may be an extra
	}
	return out
}

// noTitles is what stands after the episode and is no title of it: nothing, a
// name of the show, or what two files have.
func noTitles(files []Titled, show []string) map[string]bool {
	times := map[string]int{"": 2}
	for _, f := range files {
		times[strings.Join(words(f.Title), " ")]++
	}
	for _, name := range show {
		times[strings.Join(words(name), " ")] += 2
	}
	no := map[string]bool{}
	for text, n := range times {
		no[text] = n > 1
	}
	return no
}

// titleSays are the episode, or the two in a row, whose title a file has: its own
// first.
func titleSays(f Titled, known []Entry, no map[string]bool) (is []Entry, ok bool) {
	mine := words(f.Title)
	if no[strings.Join(mine, " ")] {
		return nil, false
	}
	isOwn := func(e Entry) bool { return e.Season == f.Season && slices.Contains(f.Episodes, e.Episode) }
	var same []Entry // word for word: a short one too
	for _, e := range known {
		if !untitled(e) && slices.ContainsFunc(e.Titles, func(t string) bool { return slices.Equal(words(t), mine) }) {
			same = append(same, e)
		}
	}
	if i := slices.IndexFunc(same, isOwn); i >= 0 {
		return same[i : i+1], true
	}
	if len(same) == 1 {
		return same, true
	}
	if len(same) > 1 || !telling(mine) {
		return nil, false
	}
	is, exact, ok := nearlyThe(f.Title, known)
	if ok && (exact || slices.ContainsFunc(is, isOwn)) {
		return is, true
	}
	if i := slices.IndexFunc(known, func(e Entry) bool { return isOwn(e) && near(mine, e) }); i >= 0 {
		return known[i : i+1], true // its own, cut or misspelt
	}
	return is, ok
}

// HasItsTitle reports whether the title of f, one of files, is the one of the
// episode of its number.
func HasItsTitle(f Titled, files []Titled, known []Entry, show ...string) bool {
	is, ok := titleSays(f, known, noTitles(files, show))
	return ok && !slices.ContainsFunc(is, func(e Entry) bool { return e.Season != f.Season || !slices.Contains(f.Episodes, e.Episode) })
}
