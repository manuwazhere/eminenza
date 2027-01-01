// Package subs turns SRT and ASS subtitles, as they are found around, into
// the WebVTT that browsers show. It is pure: bytes in, bytes out.
//
// Of ASS it keeps the words, italic, bold and underline, and whether a line
// is at the top or in the middle: not the fonts, the colors, the exact places
// and the drawings.
package subs

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// ErrNoSubtitles is a file with no line that can be read as a subtitle.
var ErrNoSubtitles = errors.New("no subtitles in the file")

// Cue is a line of the film with its time.
type Cue struct {
	Start, End time.Duration
	Place      Place
	Text       string // WebVTT: <i>, <b>, <u>, the rest escaped; lines split by \n, none empty
}

// Place is where a cue goes, up and down.
type Place int

const (
	Bottom Place = iota
	Middle
	Top
)

// ToVTT converts a subtitle file, whatever it is: the kind is told by the
// content, because the names lie.
func ToVTT(data []byte) ([]byte, error) {
	text := decode(data)
	if strings.HasPrefix(text, "WEBVTT") {
		return []byte(text), nil
	}
	cues := Parse(data)
	if len(cues) == 0 {
		return nil, ErrNoSubtitles
	}
	return Format(cues), nil
}

// Parse reads the cues of an SRT or ASS file, in the order of time.
func Parse(data []byte) []Cue {
	text := decode(data)
	var cues []Cue
	if isASS(text) {
		cues = parseASS(text)
	} else {
		cues = parseSRT(text)
	}
	for i := range cues {
		if c := &cues[i]; c.End <= c.Start { // a wrong end: better two seconds than nothing
			c.End = c.Start + 2*time.Second
		}
	}
	slices.SortStableFunc(cues, func(a, b Cue) int { return cmp.Compare(a.Start, b.Start) })
	return merge(cues)
}

// merge joins the copies of a cue: the layers of ASS (the same words twice,
// one is the shadow) and the effects made frame by frame.
func merge(cues []Cue) []Cue {
	type key struct {
		text  string
		place Place
	}
	last := map[key]int{}
	out := cues[:0:0]
	for _, c := range cues {
		k := key{c.Text, c.Place}
		if i, ok := last[k]; ok && c.Start <= out[i].End {
			out[i].End = max(out[i].End, c.End)
			continue
		}
		last[k] = len(out)
		out = append(out, c)
	}
	return out
}

// Format writes the WebVTT of the cues.
func Format(cues []Cue) []byte {
	var b bytes.Buffer
	b.WriteString("WEBVTT\n")
	for _, c := range cues {
		fmt.Fprintf(&b, "\n%s --> %s", stamp(c.Start), stamp(c.End))
		switch c.Place {
		case Top:
			b.WriteString(" line:0")
		case Middle:
			b.WriteString(" line:50%")
		}
		b.WriteString("\n" + c.Text + "\n")
	}
	return b.Bytes()
}

func stamp(d time.Duration) string {
	ms := d.Milliseconds()
	return fmt.Sprintf("%02d:%02d:%02d.%03d", ms/3600000, ms/60000%60, ms/1000%60, ms%1000)
}

// tidy drops the spaces around the lines and the empty lines, which in
// WebVTT end a cue. A line of tags alone goes with the words around it.
func tidy(text string) string {
	var b strings.Builder
	words := false
	for l := range strings.SplitSeq(text, "\n") {
		if l = strings.TrimSpace(l); bare(l) != "" {
			if words {
				b.WriteByte('\n')
			}
			words = true
		}
		b.WriteString(l)
	}
	if !words {
		return ""
	}
	return b.String()
}

var tagsOnly = strings.NewReplacer("<i>", "", "</i>", "", "<b>", "", "</b>", "", "<u>", "", "</u>", "", "\n", "", "\u00a0", "")

func bare(s string) string { return strings.TrimSpace(tagsOnly.Replace(s)) }

var escaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
