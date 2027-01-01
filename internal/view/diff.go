package view

import (
	"fmt"
	"strings"
)

// DiffLine is a line of a diff as the page shows it.
type DiffLine struct {
	Op   string // " " same, "-" only in the old text, "+" only in the new one, "…" lines left out
	Old  int    // its number in the old text (0 when not there)
	New  int    // its number in the new text (0 when not there)
	Text string
}

// diffContext is how many equal lines a diff keeps around a change.
const diffContext = 3

// maxDiffCells bounds the table of the longest common subsequence: past
// it the middle of the two texts is shown as all removed and all added.
const maxDiffCells = 4_000_000

// TextDiff compares two texts line by line: the lines equal at the start
// and at the end are set aside, the middle is compared with the longest
// common subsequence, and the equal lines far from a change are left out
// («…» with how many).
func TextDiff(oldText, newText string) []DiffLine {
	a, b := splitLines(oldText), splitLines(newText)
	pre := 0
	for pre < len(a) && pre < len(b) && a[pre] == b[pre] {
		pre++
	}
	suf := 0
	for suf < len(a)-pre && suf < len(b)-pre && a[len(a)-1-suf] == b[len(b)-1-suf] {
		suf++
	}
	var all []DiffLine
	for i := 0; i < pre; i++ {
		all = append(all, DiffLine{Op: " ", Old: i + 1, New: i + 1, Text: a[i]})
	}
	all = append(all, middle(a[pre:len(a)-suf], b[pre:len(b)-suf], pre)...)
	for i := 0; i < suf; i++ {
		oi, ni := len(a)-suf+i, len(b)-suf+i
		all = append(all, DiffLine{Op: " ", Old: oi + 1, New: ni + 1, Text: a[oi]})
	}
	return fold(all)
}

func splitLines(s string) []string {
	s = strings.TrimSuffix(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

// middle is the diff of the lines that differ, numbered from off.
func middle(a, b []string, off int) []DiffLine {
	var out []DiffLine
	if len(a)*len(b) > maxDiffCells {
		for i, l := range a {
			out = append(out, DiffLine{Op: "-", Old: off + i + 1, Text: l})
		}
		for j, l := range b {
			out = append(out, DiffLine{Op: "+", New: off + j + 1, Text: l})
		}
		return out
	}
	// lcs[i][j] is the length of the longest common subsequence of a[i:] and b[j:].
	w := len(b) + 1
	lcs := make([]int, (len(a)+1)*w)
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				lcs[i*w+j] = lcs[(i+1)*w+j+1] + 1
			} else {
				lcs[i*w+j] = max(lcs[(i+1)*w+j], lcs[i*w+j+1])
			}
		}
	}
	i, j := 0, 0
	for i < len(a) || j < len(b) {
		switch {
		case i < len(a) && j < len(b) && a[i] == b[j]:
			out = append(out, DiffLine{Op: " ", Old: off + i + 1, New: off + j + 1, Text: a[i]})
			i, j = i+1, j+1
		case j < len(b) && (i == len(a) || lcs[i*w+j+1] > lcs[(i+1)*w+j]):
			out = append(out, DiffLine{Op: "+", New: off + j + 1, Text: b[j]})
			j++
		default:
			out = append(out, DiffLine{Op: "-", Old: off + i + 1, Text: a[i]})
			i++
		}
	}
	return out
}

// fold leaves out the equal lines farther than diffContext from a change.
func fold(all []DiffLine) []DiffLine {
	keep := make([]bool, len(all))
	for i, l := range all {
		if l.Op == " " {
			continue
		}
		for k := max(0, i-diffContext); k <= min(len(all)-1, i+diffContext); k++ {
			keep[k] = true
		}
	}
	var out []DiffLine
	for i := 0; i < len(all); {
		if keep[i] {
			out = append(out, all[i])
			i++
			continue
		}
		j := i
		for j < len(all) && !keep[j] {
			j++
		}
		n := j - i
		out = append(out, DiffLine{Op: "…", Text: fmt.Sprintf("%d %s uguali", n, Plural(n, "riga", "righe"))})
		i = j
	}
	return out
}
