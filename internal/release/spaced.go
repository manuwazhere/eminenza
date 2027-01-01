package release

import (
	"regexp"
	"strconv"
	"unicode"
	"unicode/utf8"
)

var (
	// "S01 04", "S1.4": the season 1 and the episode 4, or the seasons 1 to 4.
	reSpacedSeasons = regexp.MustCompile(`(?i)(?:^|[^\pL\pN])S(\d{1,2})[\pZ\s._]+(\d{1,2})`)
	// The signs that a name is of several seasons (message 606, 3): the words of
	// a whole series, and two years, the first and the last ("2016 2022",
	// "2016-2022"). COMPLETA alone is not one: it can be of a season.
	reWholeSeries = regexp.MustCompile(`(?i)(?:^|[^\pL\pN])(?:FULL_SERIES|COMPLETE_SERIES|SERIE_(?:TV_)?COMPLETA|TUTTE_LE_STAGIONI|STAGIONI_COMPLETE)(?:$|[^\pL\pN])`)
	reTwoYears    = regexp.MustCompile(`[\pL\pN][^\pL\pN]+((?:19|20)\d{2})(?:[\pZ\s._]+|-)((?:19|20)\d{2})(?:$|[^\pL\pN])`)
	reWordSpace   = regexp.MustCompile(`[\pZ\s._-]+`)
)

// saysSeveralSeasons reports whether a name says, in a way other than the
// numbers of its seasons, that it holds several. Two years that begin the name
// are its title ("1923 2022").
func saysSeveralSeasons(name string) bool {
	if reWholeSeries.MatchString(reWordSpace.ReplaceAllString(name, "_")) {
		return true
	}
	for _, m := range reTwoYears.FindAllStringSubmatch(name, -1) {
		if m[1] < m[2] {
			return true
		}
	}
	return false
}

// SpacedSeasons reads "S01 04", without a dash, as the seasons first to last:
// only in a name that says it holds several (saysSeveralSeasons), and never
// when an episode, a count, a part or the audio follows ("S01 04 E05", "S01 04
// di 10", "S01 5 1"). "S01 02" is read without any sign (seasonRun). The signs
// can be in the name of the site and not in the one the filters of a
// definition leave, so internal/cardigann asks it of the first.
func SpacedSeasons(name string) (first, last int, ok bool) {
	first, last, _, ok = spacedSeasons(name)
	return first, last, ok
}

// spacedSeasons is SpacedSeasons, with the offset of the last season.
func spacedSeasons(name string) (first, last, at int, ok bool) {
	ms := reSpacedSeasons.FindAllStringSubmatchIndex(name, -1)
	if len(ms) != 1 {
		return 0, 0, 0, false // none, or which one is the range is not known
	}
	m := ms[0]
	first, _ = strconv.Atoi(name[m[2]:m[3]])
	last, _ = strconv.Atoi(name[m[4]:m[5]])
	if first < 1 || last <= first+1 || last > maxSeason || !endsSeasons(name[m[5]:]) || !saysSeveralSeasons(name) {
		return 0, 0, 0, false
	}
	return first, last, m[4], true
}

// endsSeasons reports whether a range of seasons can end right before rest.
func endsSeasons(rest string) bool {
	if r, n := utf8.DecodeRuneInString(rest); n > 0 && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
		return false // "04E05", "04di10", "1080p"
	}
	toks := tokenize(rest)
	if len(toks) == 0 {
		return true
	}
	u := toks[0].upper
	switch {
	case reNumber.MatchString(u), reRangeEnd.MatchString(u), reBareEpisode.MatchString(u), reEpisode.MatchString(u), reSeason.MatchString(u),
		reCrossFormat.MatchString(u), isEpisodeWord(u), partWords[u], reGluedPart.MatchString(u):
		return false
	}
	return u != "DI" && u != "OF" && u != "SU"
}
