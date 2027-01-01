package subs

import (
	"strings"
	"syscall"
	"testing"
	"time"
)

// worked is the processor time of this process: the clock would also measure
// the other tests that run beside this one.
func worked(t *testing.T) time.Duration {
	t.Helper()
	var u syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &u); err != nil {
		t.Fatal(err)
	}
	return time.Duration(u.Utime.Nano() + u.Stime.Nano())
}

// Subtitles come from strangers: a megabyte may not take long.
func TestNoInputIsSlow(t *testing.T) {
	const srt, n = "1\n00:00:01,000 --> 00:00:02,000\n", slowSize
	ass := assHead + "Dialogue: 0,0:00:01.00,0:00:02.50,Alto,,0,0,0,,"
	for name, in := range map[string]string{
		"open braces":      srt + strings.Repeat("{", n),
		"open tags":        srt + strings.Repeat("<", n),
		"font without end": srt + strings.Repeat("<font ", n/6),
		"lines of tags":    srt + strings.Repeat("<i>\n", n/4),
		"tags and words":   srt + strings.Repeat("<i>a\n", n/5),
		"empty lines":      srt + strings.Repeat("\n", n),
		"numbers":          srt + strings.Repeat("1\n", n/2),
		"spaces":           strings.Repeat(" ", n) + "1:2:3 -->",
		"digits":           strings.Repeat("1", n),
		"arrows":           strings.Repeat("0:0:1 --> 0:0:2\na\n", n/18),
		"ASS braces":       ass + strings.Repeat("{", n),
		"ASS switches":     ass + strings.Repeat(`{\i1}a{\i0}b`, n/12),
		"ASS overrides":    ass + "{" + strings.Repeat(`\i1`, n/3) + "}a",
		"ASS lines":        ass + strings.Repeat(`{\i1}\N`, n/7) + "a",
		"ASS formats":      assHead + strings.Repeat("Format: a,b,c\n", n/14),
		"ASS columns":      assHead + "Format: " + strings.Repeat("a,", n/2) + "Text\nDialogue: a\nDialogue: b\n",
		"bad bytes":        srt + strings.Repeat("\xe9", n),
	} {
		start := worked(t)
		Format(Parse([]byte(in)))
		if d := worked(t) - start; d > 2*time.Second {
			t.Errorf("%s: %v", name, d)
		} else {
			t.Logf("%s: %v", name, d.Round(time.Millisecond))
		}
	}
}
