package view

import (
	"slices"
	"strings"
	"unicode"

	"github.com/manuwazhere/eminenza/internal/release"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// The link of a torrent added by hand to a request, from the Download
// section: the requests to choose from, the one the name of the torrent
// suggests first. Only among the requests there are: no search on TMDB.

// LinkChoice is a request to link a torrent to.
type LinkChoice struct {
	ID        int64
	Label     string // "Il nome della rosa (1986), film"
	Suggested bool
}

// LinkChoices are the requests, by title, with the one the name of the
// torrent suggests marked (none when no request or more than one fits as
// well).
func LinkChoices(name string, reqs []store.Request) []LinkChoice {
	suggested := SuggestRequest(name, reqs)
	out := make([]LinkChoice, 0, len(reqs))
	for _, r := range reqs {
		kind := "film"
		if r.Kind == string(tmdb.KindShow) {
			kind = "serie"
		}
		out = append(out, LinkChoice{ID: r.ID, Label: NameYear(r) + ", " + kind, Suggested: r.ID == suggested})
	}
	slices.SortStableFunc(out, func(a, b LinkChoice) int { return strings.Compare(foldTitle(a.Label), foldTitle(b.Label)) })
	return out
}

// SuggestRequest is the request whose title (or original title) is the
// title read from the name of the torrent, with its year when the name has
// one, and of the same kind when the name says a series; 0 when none, or
// when more than one fits as well.
func SuggestRequest(name string, reqs []store.Request) int64 {
	info := release.Parse(name)
	titles := []string{foldTitle(info.Title)}
	for _, t := range info.AltTitles {
		titles = append(titles, foldTitle(t))
	}
	var found []store.Request
	for _, r := range reqs {
		if info.TV && r.Kind != string(tmdb.KindShow) {
			continue
		}
		if info.Year != 0 && r.Year != 0 && info.Year != r.Year && !(r.Kind == string(tmdb.KindShow) && info.TV) {
			continue
		}
		if t := foldTitle(r.Title); t != "" && slices.Contains(titles, t) {
			found = append(found, r)
			continue
		}
		if t := foldTitle(r.OriginalTitle); t != "" && slices.Contains(titles, t) {
			found = append(found, r)
		}
	}
	if len(found) != 1 {
		return 0
	}
	return found[0].ID
}

var accents = strings.NewReplacer("à", "a", "á", "a", "è", "e", "é", "e", "ì", "i", "í", "i", "ò", "o", "ó", "o", "ù", "u", "ú", "u")

// foldTitle is a title to compare: lower case, without accents, letters
// and digits only, separated by single spaces.
func foldTitle(s string) string {
	s = accents.Replace(strings.ToLower(s))
	f := strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	return strings.Join(f, " ")
}
