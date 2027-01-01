// Package titles builds the names a movie or show is searched by and checks
// whether a release title is one of them.
package titles

import (
	"slices"
	"strings"
	"unicode"

	"github.com/manuwazhere/eminenza/internal/release"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// Names returns the names d is known by, most useful first and without
// duplicates: the Italian title, the original title, the English title,
// romanized alternatives, then Italian, US and British alternatives. Names in
// non-Latin scripts are dropped, since trackers do not index them.
func Names(d tmdb.Details) []string {
	candidates := []string{d.Title, d.OriginalTitle, d.EnglishTitle}
	for _, a := range d.AlternativeTitles {
		if isRomanized(a.Type) {
			candidates = append(candidates, a.Title)
		}
	}
	for _, country := range []string{"IT", "US", "GB"} {
		for _, a := range d.AlternativeTitles {
			if a.Country == country {
				candidates = append(candidates, a.Title)
			}
		}
	}

	var names []string
	seen := map[string]bool{}
	for _, c := range candidates {
		c = strings.TrimSpace(c)
		k := Key(c)
		if k == "" || seen[k] || !latin(c) {
			continue
		}
		seen[k] = true
		names = append(names, c)
	}
	return names
}

// Queries returns the search texts for names, without duplicates. The year,
// when wanted, is added by the indexer client.
func Queries(names []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, n := range names {
		q := QueryText(n)
		if q == "" {
			continue
		}
		if !seen[q] {
			seen[q] = true
			out = append(out, q)
		}
	}
	return out
}

// Matches reports whether the parsed release is one of names. When year is
// not 0, a release year more than one year away rejects the match; releases
// without a year are accepted.
func Matches(info release.Info, names []string, year int) bool {
	if year > 0 && info.Year > 0 && (info.Year < year-1 || info.Year > year+1) {
		return false
	}
	keys := map[string]bool{}
	for _, n := range names {
		keys[Key(n)] = true
	}
	for _, t := range append([]string{info.Title}, info.AltTitles...) {
		if k := Key(t); k != "" && keys[k] {
			return true
		}
	}
	return false
}

// ContainsName reports whether one of names appears, as whole words in the
// same order, anywhere in text (a release name): "Der Name Der Rose 1986
// ... Il Nome Della Rosa" contains "Il nome della rosa". Case, accents and
// punctuation are ignored.
func ContainsName(text string, names []string) bool {
	hay := words(text)
	for _, n := range names {
		needle := words(n)
		if len(needle) == 0 || len(needle) > len(hay) {
			continue
		}
		for i := 0; i+len(needle) <= len(hay); i++ {
			if slices.Equal(hay[i:i+len(needle)], needle) {
				return true
			}
		}
	}
	return false
}

// words splits s into lower-case words without accents; "&" is "and".
func words(s string) []string {
	s = strings.ReplaceAll(Fold(s), "&", " and ")
	return strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

// Key returns the comparison form of a title: lower case, without accents,
// with "&" spelled "and" and nothing but letters and digits, so that
// "L'uomo", "L.Uomo" and "LUomo" are the same title.
func Key(s string) string {
	var b strings.Builder
	for _, r := range Fold(s) {
		switch {
		case r == '&':
			b.WriteString("and")
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
		}
	}
	return b.String()
}

// QueryText returns s as search text: lower case, without accents and
// punctuation. An English possessive keeps its "s" ("Schindler's" becomes
// "schindlers"); other apostrophes separate words ("L'uomo" becomes "l uomo").
func QueryText(s string) string {
	rs := []rune(Fold(s))
	var b strings.Builder
	for i, r := range rs {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
		case isApostrophe(r) && i+1 < len(rs) && rs[i+1] == 's' && (i+2 == len(rs) || !unicode.IsLetter(rs[i+2])):
			// possessive: drop the apostrophe, keep the s
		default:
			b.WriteByte(' ')
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

func isApostrophe(r rune) bool { return r == '\'' || r == '’' || r == '`' }

// latin reports whether every letter of s is in the Latin script.
func latin(s string) bool {
	for _, r := range s {
		if unicode.IsLetter(r) && !unicode.Is(unicode.Latin, r) {
			return false
		}
	}
	return true
}

var folds = map[rune]string{
	'ß': "ss", 'æ': "ae", 'œ': "oe", 'ø': "o", 'ł': "l", 'đ': "d", 'þ': "th", 'ð': "d", 'ı': "i",
}

// Fold lowers s and strips the accents of Latin letters.
func Fold(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if f, ok := folds[r]; ok {
			b.WriteString(f)
			continue
		}
		b.WriteRune(baseLetter(r))
	}
	return b.String()
}

// accented lists accented letters by base letter.
var accented = map[rune]string{
	'a': "àáâãäåāăą",
	'c': "çćĉċč",
	'd': "ď",
	'e': "èéêëēĕėęě",
	'g': "ĝğġģ",
	'h': "ĥ",
	'i': "ìíîïĩīĭį",
	'j': "ĵ",
	'k': "ķ",
	'l': "ĺļľŀ",
	'n': "ñńņňŉ",
	'o': "òóôõöōŏő",
	'r': "ŕŗř",
	's': "śŝşš",
	't': "ţťŧ",
	'u': "ùúûüũūŭůűų",
	'w': "ŵ",
	'y': "ýÿŷ",
	'z': "źżž",
}

var bases = func() map[rune]rune {
	m := map[rune]rune{}
	for base, letters := range accented {
		for _, r := range letters {
			m[r] = base
		}
	}
	return m
}()

func baseLetter(r rune) rune {
	if b, ok := bases[r]; ok {
		return b
	}
	return r
}

// isRomanized reports whether a TMDB alternative title type names a
// romanization: "Romaji", "Romanized", "Romanization", "Romaja"...
func isRomanized(typ string) bool { return strings.HasPrefix(strings.ToLower(typ), "roma") }
