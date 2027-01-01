package subs

import (
	"html"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// timeLine is generous: a dot for the comma, one digit for two, spaces,
// coordinates after the end.
var timeLine = regexp.MustCompile(`^\s*(?:(\d{1,3}):)?(\d{1,2}):(\d{1,2})(?:[,.:](\d{1,3}))?\s*-{1,3}>\s*(?:(\d{1,3}):)?(\d{1,2}):(\d{1,2})(?:[,.:](\d{1,3}))?(?:\s|$)`)

var number = regexp.MustCompile(`^\s*\d+\s*$`)

// parseSRT goes from a line of times to the next one, so that numbers that
// are missing or wrong, and empty lines in the middle of a cue or missing
// between two, do no harm.
func parseSRT(text string) []Cue {
	var cues []Cue
	var body []string
	open := false
	var c Cue
	closeCue := func() {
		if !open {
			return
		}
		c.Text, c.Place = srtText(strings.Join(body, "\n"))
		if c.Text != "" {
			cues = append(cues, c)
		}
	}
	for line := range strings.SplitSeq(text, "\n") {
		m := timeLine.FindStringSubmatch(line)
		if m == nil {
			body = append(body, line)
			continue
		}
		if n := len(body); n > 0 && number.MatchString(body[n-1]) {
			body = body[:n-1] // the number of this cue
		}
		closeCue()
		open, body = true, body[:0]
		c = Cue{Start: clock(m[1], m[2], m[3], m[4]), End: clock(m[5], m[6], m[7], m[8])}
	}
	closeCue()
	return cues
}

// clock reads the parts of a time; the last is a decimal fraction ("5" is
// half a second).
func clock(h, m, s, frac string) time.Duration {
	n := func(x string) time.Duration { v, _ := strconv.Atoi(x); return time.Duration(v) }
	frac = (frac + "000")[:3]
	return n(h)*time.Hour + n(m)*time.Minute + n(s)*time.Second + n(frac)*time.Millisecond
}

var (
	markup = regexp.MustCompile(`<[^<>\n]*>|\{[^{}\n]*\}`)
	simple = regexp.MustCompile(`^<\s*(/?)\s*([ibuIBU])\s*>$`)
	other  = regexp.MustCompile(`^</?\s*(?i:font|span|p|br|c|v|ruby|rt|em|strong|s|html|body)\b[^<>]*>$`)
	an     = regexp.MustCompile(`\\an([1-9])`)
)

// srtText keeps <i>, <b> and <u>, drops the other tags and the {\…} of ASS
// that many SRT carry ({\an8}: at the top), and escapes the rest: a "<" that
// opens no tag is a character.
func srtText(s string) (string, Place) {
	var b strings.Builder
	place := Bottom
	plain := func(t string) { b.WriteString(escaper.Replace(html.UnescapeString(t))) }
	at := 0
	for _, m := range markup.FindAllStringIndex(s, -1) {
		plain(s[at:m[0]])
		at = m[1]
		tag := s[m[0]:m[1]]
		switch {
		case tag[0] == '{' && strings.Contains(tag, `\`):
			if a := an.FindStringSubmatch(tag); a != nil {
				place = numpad(a[1])
			}
		case simple.MatchString(tag):
			t := simple.FindStringSubmatch(tag)
			b.WriteString("<" + t[1] + strings.ToLower(t[2]) + ">")
		case !other.MatchString(tag):
			plain(tag)
		}
	}
	plain(s[at:])
	return tidy(b.String()), place
}

// numpad reads an alignment written as the keys of a number pad.
func numpad(key string) Place {
	switch key {
	case "7", "8", "9":
		return Top
	case "4", "5", "6":
		return Middle
	}
	return Bottom
}
