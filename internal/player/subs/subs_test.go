package subs

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"unicode/utf16"
	"unicode/utf8"
)

func vtt(t *testing.T, in string) string {
	t.Helper()
	out, err := ToVTT([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimPrefix(string(out), "WEBVTT\n")
}

func TestSRT(t *testing.T) {
	for _, c := range []struct{ name, in, want string }{
		{"plain", "1\n00:00:01,000 --> 00:00:03,500\nCiao.\nCome stai?\n\n2\n01:02:03,004 --> 01:02:05,000\nBene.\n",
			"\n00:00:01.000 --> 00:00:03.500\nCiao.\nCome stai?\n\n01:02:03.004 --> 01:02:05.000\nBene.\n"},
		{"Windows line ends and the mark", "\uFEFF1\r\n00:00:01,000 --> 00:00:02,000\r\nCiao\r\n\r\n", "\n00:00:01.000 --> 00:00:02.000\nCiao\n"},
		{"no numbers, dots, one digit", "0:0:1.5 --> 0:0:2.25\nCiao", "\n00:00:01.500 --> 00:00:02.250\nCiao\n"},
		{"no empty line between two", "1\n00:00:01,000 --> 00:00:02,000\nUno\n2\n00:00:03,000 --> 00:00:04,000\nDue",
			"\n00:00:01.000 --> 00:00:02.000\nUno\n\n00:00:03.000 --> 00:00:04.000\nDue\n"},
		{"an empty line inside one", "1\n00:00:01,000 --> 00:00:02,000\nUno\n\ndue\n", "\n00:00:01.000 --> 00:00:02.000\nUno\ndue\n"},
		{"a number that is a line", "1\n00:00:01,000 --> 00:00:02,000\nNel\n1984\n\n2\n00:00:03,000 --> 00:00:04,000\nSì",
			"\n00:00:01.000 --> 00:00:02.000\nNel\n1984\n\n00:00:03.000 --> 00:00:04.000\nSì\n"},
		{"tags", "1\n00:00:01,000 --> 00:00:02,000\n<I>Uno</I> <font color=\"#fff\">due</font> <b>tre\n", "\n00:00:01.000 --> 00:00:02.000\n<i>Uno</i> due <b>tre\n"},
		{"characters that are not tags", "1\n00:00:01,000 --> 00:00:02,000\n2 < 3 & 4 > 1, <3 e <Rai>, a --> b, &amp; &quot;\n",
			"\n00:00:01.000 --> 00:00:02.000\n2 &lt; 3 &amp; 4 &gt; 1, &lt;3 e &lt;Rai&gt;, a --&gt; b, &amp; \"\n"},
		{"tags on lines of their own", "1\n00:00:01,000 --> 00:00:02,000\n<i>\nUno\ndue\n</i>\n", "\n00:00:01.000 --> 00:00:02.000\n<i>Uno\ndue</i>\n"},
		{"at the top", "1\n00:00:01,000 --> 00:00:02,000 X1:0 X2:9\n{\\an8}Cartello {ride}\n", "\n00:00:01.000 --> 00:00:02.000 line:0\nCartello {ride}\n"},
		{"an end before the start", "1\n00:00:05,000 --> 00:00:04,000\nUno\n", "\n00:00:05.000 --> 00:00:07.000\nUno\n"},
		{"empty ones", "1\n00:00:01,000 --> 00:00:02,000\n\n2\n00:00:03,000 --> 00:00:04,000\n<i> </i>\n\n3\n00:00:05,000 --> 00:00:06,000\nSì\n", "\n00:00:05.000 --> 00:00:06.000\nSì\n"},
		{"out of order", "1\n00:00:05,000 --> 00:00:06,000\nB\n\n2\n00:00:01,000 --> 00:00:02,000\nA\n", "\n00:00:01.000 --> 00:00:02.000\nA\n\n00:00:05.000 --> 00:00:06.000\nB\n"},
	} {
		if got := vtt(t, c.in); got != c.want {
			t.Errorf("%s: got\n%q\nwant\n%q", c.name, got, c.want)
		}
	}
}

func TestEncodings(t *testing.T) {
	const text = "1\n00:00:01,000 --> 00:00:02,000\nPerché? È così… “già” – 5 €\n"
	want := "\n00:00:01.000 --> 00:00:02.000\nPerché? È così… “già” – 5 €\n"
	old := strings.NewReplacer("é", "\xe9", "È", "\xc8", "ì", "\xec", "…", "\x85", "“", "\x93", "à", "\xe0", "”", "\x94", "–", "\x96", "€", "\x80").Replace(text)
	little, big := []byte{0xFF, 0xFE}, []byte{0xFE, 0xFF}
	for _, u := range utf16.Encode([]rune(text)) {
		little, big = append(little, byte(u), byte(u>>8)), append(big, byte(u>>8), byte(u))
	}
	for name, in := range map[string]string{
		"UTF-8": text, "Windows-1252": old, "UTF-16 LE": string(little), "UTF-16 BE": string(big),
		"both in one file": strings.Replace(text, "é", "\xe9", 1),
	} {
		if got := vtt(t, in); got != want {
			t.Errorf("%s: got %q", name, got)
		}
	}
}

const assHead = `[Script Info]
ScriptType: v4.00+

[V4+ Styles]
Format: Name, Fontname, Bold, Italic, Underline, Alignment
Style: Default,Arial,0,0,0,2
Style: Alto,Arial,0,-1,0,8

[Events]
Format: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text
`

func TestASS(t *testing.T) {
	line := func(style, text string) string {
		return "Dialogue: 0,0:00:01.00,0:00:02.50," + style + ",,0,0,0,," + text + "\n"
	}
	const at = "\n00:00:01.000 --> 00:00:02.500"
	for _, c := range []struct{ name, in, want string }{
		{"words with commas, and two lines", line("Default", `Ciao, come stai?\NBene, grazie`), at + "\nCiao, come stai?\nBene, grazie\n"},
		{"italic and back", line("Default", `{\i1}Ciao{\i0}, tu{\fs20\c&HFF00&}!`), at + "\n<i>Ciao</i>, tu!\n"},
		{"well nested", line("Default", `{\i1}a{\b1}b{\i0}c`), at + "\n<i>a</i><i><b>b</b></i><b>c</b>\n"},
		{"the style is italic and at the top", line("Alto", `Cartello {\i0}qui`), at + " line:0\n<i>Cartello </i>qui\n"},
		{"back to the style", line("Alto", `{\i0}a{\r}b`), at + " line:0\na<i>b</i>\n"},
		{"in the middle", line("Default", `{\an5}a`), at + " line:50%\na\n"},
		{"a place, and spaces", line("Default", `{\pos(10,20)}a\hb\nc`), at + "\na\u00a0b c\n"},
		{"escaped", line("Default", `a < b & c`), at + "\na &lt; b &amp; c\n"},
		{"a drawing is not words", line("Default", `{\p1}m 0 0 l 100 0{\p0}`) + line("Default", "Sì"), at + "\nSì\n"},
		{"comments", "Comment: 0,0:00:01.00,0:00:02.00,Default,,0,0,0,,nota\n" + line("Default", "Sì"), at + "\nSì\n"},
		{"two layers, one cue", line("Default", "Sì") + line("Default", "Sì"), at + "\nSì\n"},
		{"frame by frame", line("Default", "Sì") + "Dialogue: 0,0:00:02.50,0:00:04.00,Default,,0,0,0,,{\\fs9}Sì\n", "\n00:00:01.000 --> 00:00:04.000\nSì\n"},
		{"a style that is not there", line("Nessuno", "Sì"), at + "\nSì\n"},
	} {
		if got := vtt(t, assHead+c.in); got != c.want {
			t.Errorf("%s: got\n%q\nwant\n%q", c.name, got, c.want)
		}
	}
	ssa := "[Script Info]\n[V4 Styles]\nFormat: Name, Alignment\nStyle: Default,6\n[Events]\nFormat: Marked, Start, End, Style, Text\nDialogue: Marked=0,0:00:01.00,0:00:02.50,*Default,Sì\n"
	if got := vtt(t, ssa); got != at+" line:0\nSì\n" {
		t.Errorf("SSA: got %q", got)
	}
}

func TestWhatIsNotASubtitle(t *testing.T) {
	for _, in := range []string{"", "ciao", "{100}{200}MicroDVD", "\x00\x01\x02", "[Script Info]\n", assHead} {
		if out, err := ToVTT([]byte(in)); !errors.Is(err, ErrNoSubtitles) {
			t.Errorf("%q: %q, %v", in, out, err)
		}
	}
	if out, err := ToVTT([]byte("WEBVTT\r\n\r\n00:01.000 --> 00:02.000\r\nSì\r\n")); err != nil || string(out) != "WEBVTT\n\n00:01.000 --> 00:02.000\nSì\n" {
		t.Errorf("a WebVTT: %q, %v", out, err)
	}
}

// Whatever comes in, what goes out is a WebVTT whose cues hold no empty line
// and no line of times of their own.
func FuzzToVTT(f *testing.F) {
	f.Add([]byte("1\n00:00:01,000 --> 00:00:03,500\n<i>Ciao</i> {\\an8}\n\n2\n1:2:3,4 --> 1:2:5\n<b>\n"))
	f.Add([]byte(assHead + "Dialogue: 0,0:00:01.00,0:00:02.50,Alto,,0,0,0,,{\\i1}a{\\b1}b\\N\\N{\\p1}c\n"))
	f.Add([]byte("\xff\xfe1\x000\x00"))
	arrow := regexp.MustCompile(`(?m)^\d{2,}:\d\d:\d\d\.\d{3} --> \d{2,}:\d\d:\d\d\.\d{3}(?: line:0| line:50%)?$`)
	f.Fuzz(func(t *testing.T, in []byte) {
		if bytes.HasPrefix(in, []byte("WEBVTT")) || strings.HasPrefix(decode(in), "WEBVTT") {
			return
		}
		cues := Parse(in)
		out := Format(cues)
		if !utf8.Valid(out) {
			t.Fatalf("not UTF-8: %q", out)
		}
		if n := strings.Count(string(out), "-->"); n != len(cues) || len(arrow.FindAll(out, -1)) != n {
			t.Fatalf("%d cues, %d arrows: %q", len(cues), n, out)
		}
		blocks := strings.Split(strings.TrimSuffix(string(out), "\n"), "\n\n")
		if len(cues) > 0 && len(blocks) != len(cues)+1 {
			t.Fatalf("%d cues in %d blocks: %q", len(cues), len(blocks), out)
		}
		for i, c := range cues {
			if c.End <= c.Start || i > 0 && c.Start < cues[i-1].Start {
				t.Fatalf("times: %+v", cues)
			}
		}
	})
}

// What ffmpeg takes out of a film goes in here: the words and the times must
// be the ones of the file that went into the film.
func TestThroughARealFilm(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("no ffmpeg here")
	}
	dir := t.TempDir()
	run := func(args ...string) []byte {
		t.Helper()
		cmd := exec.Command(ffmpeg, append([]string{"-v", "error"}, args...)...)
		cmd.Stderr = os.Stderr
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("ffmpeg %q: %v", args, err)
		}
		return out
	}
	srt, ass, film := filepath.Join(dir, "a.srt"), filepath.Join(dir, "a.ass"), filepath.Join(dir, "a.mkv")
	const lines = "1\n00:00:01,000 --> 00:00:01,500\n<i>Perché</i> no?\n\n2\n00:00:02,120 --> 00:00:02,900\nSì, “certo”\ndavvero\n"
	const styled = assHead + "Dialogue: 0,0:00:01.00,0:00:01.50,Alto,,0,0,0,,Perché, no?\n"
	for path, text := range map[string]string{srt: lines, ass: styled} {
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run("-f", "lavfi", "-i", "testsrc2=s=160x90:r=25:d=3", "-i", srt, "-i", ass, "-map", "0", "-map", "1", "-map", "2", "-c:v", "mpeg4", "-c:s", "copy", film)
	for i, c := range []struct{ format, want string }{{"srt", lines}, {"ass", styled}} {
		out := run("-i", film, "-map", []string{"0:1", "0:2"}[i], "-c:s", "copy", "-f", c.format, "-")
		if got, want := vtt(t, string(out)), vtt(t, c.want); got != want {
			t.Errorf("%s: got\n%s\nwant\n%s", c.format, got, want)
		}
	}
}
