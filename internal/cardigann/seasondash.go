package cardigann

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/manuwazhere/eminenza/internal/release"
)

// A range of seasons as a site writes it: S01-04, S01-S04, S01 - S04,
// Stagioni 1-4, Seasons 1-4. Not «S01 - 04», which can be the episode 4.
var reSeasonDash = regexp.MustCompile(`(?i)(?:^|[^\pL\pN])(?:S|Stagion[ei]\s*|Seasons?\s*)(\d{1,2})(?:-S?|\s+-\s+S)(\d{1,2})`)

// keepSeasonDash gives val, the title after the filters of the definition,
// the dash of a range of seasons that raw, the title of the site, has and the
// filters turned into a space: «S01 04» alone is ambiguous, and is read as the
// season 1. Only when val has that range with a space, once: nothing is
// guessed from val (message 603, 2). A site that writes «S01 04» itself, in a
// title that says it is of several seasons, gets the dash too: the filters can
// take those words away («Serie completa»), and release.Parse would not see
// them (message 606, 3).
func keepSeasonDash(raw, val string) string {
	for _, m := range reSeasonDash.FindAllStringSubmatchIndex(raw, -1) {
		first, _ := strconv.Atoi(raw[m[2]:m[3]])
		last, _ := strconv.Atoi(raw[m[4]:m[5]])
		if first < 1 || last <= first || !endsRange(raw[m[4]:m[5]], raw[m[5]:]) {
			continue
		}
		val, _ = dashSeasons(val, first, last, "", "")
	}
	if first, last, ok := release.SpacedSeasons(raw); ok {
		out, done := dashSeasons(val, first, last, "", "")
		if done && !slices.Contains(release.Parse(out).Seasons, last) {
			// The last word after a dash is the group, for release.Parse; not
			// in brackets.
			out, _ = dashSeasons(val, first, last, "[", "]")
		}
		val = out
	}
	return val
}

// dashSeasons writes the range of seasons that val has with a space, once,
// with a dash, between open and end; done is false when val is left as it
// is.
func dashSeasons(val string, first, last int, open, end string) (out string, done bool) {
	re := regexp.MustCompile(`(?i)(?:^|[^\pL\pN])(S0*` + strconv.Itoa(first) + `)([\s._]+)(S?0*` + strconv.Itoa(last) + `)`)
	var at [][]int
	for _, f := range re.FindAllStringSubmatchIndex(val, -1) {
		if r, _ := utf8.DecodeRuneInString(val[f[1]:]); f[1] == len(val) || !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			at = append(at, f)
		}
	}
	if len(at) != 1 {
		return val, false
	}
	f := at[0]
	return val[:f[2]] + open + val[f[2]:f[3]] + "-" + val[f[6]:f[7]] + end + val[f[7]:], true
}

// endsRange tells whether a range ends with the number last, rest being what
// follows it: not «S01-04E05», «S01-04-05», «S01-04/10» nor «S01-5.1», where
// the number is of an episode, of a count, of the audio.
func endsRange(last, rest string) bool {
	r, n := utf8.DecodeRuneInString(rest)
	if n == 0 {
		return true
	}
	digits := len(rest[n:]) - len(strings.TrimLeft(rest[n:], "0123456789"))
	switch {
	case unicode.IsLetter(r) || unicode.IsDigit(r):
		return false
	case r == '-' || r == '/':
		return digits == 0
	case r == '.' || r == ',':
		return len(last) > 1 || digits != 1
	}
	return true
}
