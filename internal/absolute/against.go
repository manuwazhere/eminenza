package absolute

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// Titled is a file whose name says its episodes by number (S01E05), with the
// title after them ("" when it has none).
type Titled struct {
	Path     string
	Season   int
	Episodes []int
	Title    string
}

// Contrast is a file whose title is the one of other episodes, First to Last of
// Season (one, or two in a row for "A & B").
type Contrast struct {
	File        Titled
	Season      int
	First, Last int
	Exact       bool // word for word
}

// Label is the episode the title is of: "S01E06", "S01E06-E07".
func (c Contrast) Label() string {
	if c.Last > c.First {
		return fmt.Sprintf("S%02dE%02d-E%02d", c.Season, c.First, c.Last)
	}
	return fmt.Sprintf("S%02dE%02d", c.Season, c.First)
}

// Against are the files of a download whose number and title are of two
// different episodes among the known ones, in the order of the seasons: who made
// the release followed another order (the one of the DVDs). stop reports whether
// the numbers are not to be trusted: one file is enough when its title is that of
// the other episode word for word, or when no other has a title; else two. A title
// alone never says it by being unknown, translated in another way,
// cut or misspelt: it must be that of another episode, nearly word for word and
// of no other, and have nothing of the one of its number; or word for word, with
// a word that one has not, for the parts of a story begin with the same words.
// What two files have, or is a name of the show ("S04E01 - Sex and the City", when
// TMDB calls so the S04E09), is no title.
func Against(files []Titled, known []Entry, show ...string) (out []Contrast, stop bool) {
	times := map[string]int{}
	for _, f := range files {
		times[strings.Join(words(f.Title), " ")]++
	}
	for _, name := range show {
		times[strings.Join(words(name), " ")] += 2
	}
	titled := 0
	for _, f := range files {
		mine := words(f.Title)
		if !telling(mine) || times[strings.Join(mine, " ")] > 1 {
			continue
		}
		titled++
		isOwn := func(e Entry) bool { return e.Season == f.Season && slices.Contains(f.Episodes, e.Episode) }
		own := slices.DeleteFunc(slices.Clone(known), func(e Entry) bool { return !isOwn(e) })
		if len(own) == 0 || slices.ContainsFunc(own, untitled) {
			continue // not on TMDB, or with no title there
		}
		is, exact, ok := nearlyThe(f.Title, known)
		if !ok || slices.ContainsFunc(is, isOwn) ||
			slices.ContainsFunc(own, func(e Entry) bool { return near(mine, e) && !(exact && lacks(e, mine)) }) {
			continue
		}
		out = append(out, Contrast{File: f, Season: is[0].Season, First: is[0].Episode, Last: is[len(is)-1].Episode, Exact: exact})
	}
	return out, len(out) > 1 || len(out) == 1 && (titled == 1 || out[0].Exact)
}

// telling reports whether a title can say an episode: four letters at least,
// numbers left out.
func telling(title []string) bool {
	letters := 0
	for _, w := range title {
		if w[0] < '0' || w[0] > '9' {
			letters += utf8.RuneCountInString(w)
		}
	}
	return letters >= 4
}

// near reports whether a title has something of the one of e: a word of four
// letters, or a third of its words.
func near(title []string, e Entry) bool {
	return slices.ContainsFunc(e.Titles, func(t string) bool {
		w := words(t)
		return len(w) > 0 && 3*common(title, w) >= max(len(title), len(w)) ||
			slices.ContainsFunc(w, func(x string) bool { return utf8.RuneCountInString(x) >= 4 && slices.Contains(title, x) })
	})
}

// lacks reports whether every title of e lacks a word of title.
func lacks(e Entry, title []string) bool {
	return !slices.ContainsFunc(e.Titles, func(t string) bool {
		w := words(t)
		return !slices.ContainsFunc(title, func(x string) bool { return !slices.Contains(w, x) })
	})
}

// nearlyThe is the episode with nearly this title, three words of four at least
// (exact: all of them), or the two in a row of "A & B": ok is false when there
// is none, or another is as like it.
func nearlyThe(title string, known []Entry) (best []Entry, exact, ok bool) {
	mine, two := words(title), strings.ContainsAny(title, "&+")
	num, den := 3, 4
	try := func(is []Entry, titles ...[]string) {
		c, m := 0, 1
		for _, w := range titles {
			if n, d := common(mine, w), max(len(mine), len(w)); telling(w) && n*m > c*d {
				c, m = n, d
			}
		}
		switch {
		case c*den < num*m || c == 0:
		case c*den == num*m && ok:
			best = nil // two alike
		default:
			num, den, best, ok = c, m, is, true
		}
	}
	for i, e := range known {
		var titles [][]string
		for _, t := range e.Titles {
			titles = append(titles, words(t))
		}
		try(known[i:i+1], titles...)
		if !two || i+1 == len(known) || known[i+1].Season != e.Season || known[i+1].Episode != e.Episode+1 {
			continue
		}
		titles = nil
		for k, t := range e.Titles {
			if next := known[i+1].Titles; k < len(next) && t != "" && next[k] != "" {
				titles = append(titles, append(words(t), words(next[k])...))
			}
		}
		try(known[i:i+2], titles...)
	}
	return best, num == den, ok && best != nil
}
