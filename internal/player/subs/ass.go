package subs

import (
	"regexp"
	"strings"
	"time"
)

func isASS(text string) bool {
	head := text[:min(len(text), 4096)]
	return strings.Contains(head, "[Script Info]") || strings.Contains(text, "\n[Events]") || strings.HasPrefix(text, "[Events]")
}

type style struct {
	italic, bold, underline bool
	place                   Place
}

// parseASS reads the styles and the lines "Dialogue:". Each section says the
// order of its columns in a line "Format:".
func parseASS(text string) []Cue {
	styles := map[string]style{}
	var cues []Cue
	section := ""
	var columns []string
	for line := range strings.SplitSeq(text, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section, columns = strings.ToLower(line), nil
			continue
		}
		kind, rest, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		if kind == "Format" {
			columns = strings.Split(strings.ToLower(strings.ReplaceAll(rest, " ", "")), ",")
			continue
		}
		if kind != "Style" && kind != "Dialogue" || len(columns) == 0 {
			continue
		}
		// The last column, the text, may hold commas.
		row := map[string]string{}
		for i, v := range strings.SplitN(rest, ",", len(columns)) {
			row[columns[i]] = strings.TrimSpace(v)
		}
		switch {
		case kind == "Style" && strings.HasSuffix(section, "styles]"):
			st := style{italic: on(row["italic"]), bold: on(row["bold"]), underline: on(row["underline"])}
			if section == "[v4+ styles]" {
				st.place = numpad(row["alignment"])
			} else {
				st.place = oldAlignment(row["alignment"])
			}
			styles[row["name"]] = st
		case kind == "Dialogue" && section == "[events]":
			start, ok1 := assTime(row["start"])
			end, ok2 := assTime(row["end"])
			if !ok1 || !ok2 {
				continue
			}
			c := Cue{Start: start, End: end}
			// A "*" before the name is of the old SSA.
			c.Text, c.Place = assText(row["text"], styles[strings.TrimPrefix(row["style"], "*")])
			if c.Text != "" {
				cues = append(cues, c)
			}
		}
	}
	return cues
}

// on reads the flags of the styles: -1 (or 1) is yes.
func on(s string) bool { return s != "" && s != "0" }

// oldAlignment reads the numbers of SSA: 1-3 bottom, 5-7 top, 9-11 middle.
func oldAlignment(s string) Place {
	switch s {
	case "5", "6", "7":
		return Top
	case "9", "10", "11":
		return Middle
	}
	return Bottom
}

var assClock = regexp.MustCompile(`^(\d{1,3}):(\d{1,2}):(\d{1,2})(?:[.,:](\d{1,3}))?$`)

func assTime(s string) (time.Duration, bool) {
	m := assClock.FindStringSubmatch(s)
	if m == nil {
		return 0, false
	}
	return clock(m[1], m[2], m[3], m[4]), true
}

var (
	block    = regexp.MustCompile(`\{[^{}]*\}`)
	override = regexp.MustCompile(`\\(an|a|i|b|u|p)(\d+)|\\r`)
	spaces   = strings.NewReplacer(`\N`, "\n", `\n`, " ", `\h`, "\u00a0")
)

// assText follows the {\…} of a line. Between {\p1} and {\p0} there are the
// strokes of a drawing, not words.
func assText(s string, base style) (string, Place) {
	var b strings.Builder
	now, open := base, style{}
	drawing := false
	// set closes and opens the tags so that they stay well nested: u in b in i.
	set := func(want style) {
		if want.italic == open.italic && want.bold == open.bold && want.underline == open.underline {
			return
		}
		tags := func(st style, mark string, order string) {
			for _, t := range order {
				if t == 'i' && st.italic || t == 'b' && st.bold || t == 'u' && st.underline {
					b.WriteString("<" + mark + string(t) + ">")
				}
			}
		}
		tags(open, "/", "ubi")
		tags(want, "", "ibu")
		open = want
	}
	plain := func(t string) {
		if t == "" || drawing {
			return
		}
		set(now)
		b.WriteString(escaper.Replace(spaces.Replace(t)))
	}
	at := 0
	for _, m := range block.FindAllStringIndex(s, -1) {
		plain(s[at:m[0]])
		at = m[1]
		for _, o := range override.FindAllStringSubmatch(s[m[0]:m[1]], -1) {
			switch o[1] {
			case "": // \r: back to the style
				now.italic, now.bold, now.underline = base.italic, base.bold, base.underline
			case "i":
				now.italic = o[2] != "0"
			case "b":
				now.bold = o[2] != "0" && o[2] != "400"
			case "u":
				now.underline = o[2] != "0"
			case "an":
				now.place = numpad(o[2])
			case "a":
				now.place = oldAlignment(o[2])
			case "p":
				drawing = o[2] != "0"
			}
		}
	}
	plain(s[at:])
	set(style{})
	return tidy(b.String()), now.place
}
