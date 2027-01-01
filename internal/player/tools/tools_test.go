package tools

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/player/probe"
)

// testdata holds what two real versions print: 6.1.1 (Ubuntu) and 9.0.2, which
// lists the formats in another way.
func saved(t *testing.T, version, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", version, name+".txt"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func abilities(t *testing.T, version string) Abilities {
	t.Helper()
	return Abilities{
		Decoders: codecs(saved(t, version, "decoders")),
		Encoders: codecs(saved(t, version, "encoders")),
		Demuxers: formats(saved(t, version, "demuxers")),
		Muxers:   formats(saved(t, version, "muxers")),
	}
}

func TestAWholeFFmpegMissesNothing(t *testing.T) {
	for _, version := range []string{"6.1.1", "9.0.2"} {
		a := abilities(t, version)
		if n := a.missing(); n != nil {
			t.Errorf("%s: %v", version, n)
		}
		for _, c := range []probe.Container{probe.Matroska, probe.MP4, probe.AVI, probe.MPEGTS, probe.MPEGPS, probe.ASF} {
			if !a.Reads(c) {
				t.Errorf("%s does not read %s", version, c)
			}
		}
		if !a.ToAAC("dts") || a.ToAAC("dca") || a.ToAAC("nothing") {
			t.Errorf("%s: the decoders are not by codec", version)
		}
		if a.ToText("hdmv_pgs_subtitle") {
			t.Errorf("%s: a picture is not text", version)
		}
		for _, set := range []map[string]bool{a.Decoders, a.Encoders, a.Demuxers, a.Muxers} {
			if set["="] || set["D"] || set["d"] || set["------"] || set["formats:"] {
				t.Errorf("%s: the legend was read as an ability", version)
			}
		}
	}
	if !formats(saved(t, "9.0.2", "demuxers"))["lavfi"] {
		t.Error("9.0.2: a device is not read")
	}
}

// Every format ffprobe may open is one we speak of, and the other way round.
func TestContainersAreTheOnesOfTheProbe(t *testing.T) {
	var ids []string
	for _, c := range containers {
		ids = append(ids, c.id)
	}
	if got := strings.Join(ids, ","); got != probe.Formats {
		t.Errorf("%s, the probe has %s", got, probe.Formats)
	}
}

func TestWhatIsMissingIsSaidInItalian(t *testing.T) {
	for _, c := range []struct {
		name   string
		remove func(a Abilities)
		want   []string
	}{
		{"dts", func(a Abilities) { delete(a.Decoders, "dts") },
			[]string{"Manca il decoder DTS: i film che hanno solo audio DTS non si potranno vedere."}},
		{"three", func(a Abilities) { delete(a.Decoders, "dts"); delete(a.Decoders, "ac3"); delete(a.Decoders, "eac3") },
			[]string{"Mancano i decoder AC3, E-AC3 e DTS: i film che hanno solo audio AC3, E-AC3 o DTS non si potranno vedere."}},
		{"aac", func(a Abilities) { delete(a.Encoders, "aac"); delete(a.Decoders, "dts") },
			[]string{"Manca l'encoder AAC: i film con un audio che il browser non sente (AC3, E-AC3, DTS) non si potranno vedere."}},
		{"hls", func(a Abilities) { delete(a.Muxers, "hls"); delete(a.Decoders, "dts") },
			[]string{"Questo ffmpeg non sa preparare i film per il browser (mancano i formati HLS e MP4): si potranno vedere solo quelli che il browser legge da solo."}},
		{"mkv and ass", func(a Abilities) { delete(a.Demuxers, "matroska"); delete(a.Muxers, "ass") },
			[]string{"Questo ffmpeg non sa leggere i file MKV: quei film si potranno vedere solo se il browser li legge da solo.",
				"I sottotitoli ASS dentro i film non si potranno mostrare: a questo ffmpeg manca quello che serve."}},
	} {
		a := abilities(t, "6.1.1")
		c.remove(a)
		var got []string
		for _, n := range a.missing() {
			if n.Off {
				t.Errorf("%s: turns the player off", c.name)
			}
			got = append(got, n.Text)
		}
		if strings.Join(got, "\n") != strings.Join(c.want, "\n") {
			t.Errorf("%s: got\n%s\nwant\n%s", c.name, strings.Join(got, "\n"), strings.Join(c.want, "\n"))
		}
	}
}

// program writes a script that answers as ffmpeg or ffprobe do.
func program(t *testing.T, dir, name, version string) string {
	t.Helper()
	data, err := filepath.Abs(filepath.Join("testdata", "6.1.1"))
	if err != nil {
		t.Fatal(err)
	}
	return script(t, dir, name, `for last; do :; done
case "$last" in
-version) echo "`+name+` version `+version+` Copyright (c)";;
*) cat "`+data+`/${last#-}.txt";;
esac`)
}

func script(t *testing.T, dir, name, body string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestWhereTheyAreLookedFor(t *testing.T) {
	root := t.TempDir()
	inPath, known, mine, half, empty := filepath.Join(root, "path"), filepath.Join(root, "known"), filepath.Join(root, "mine"), filepath.Join(root, "half"), filepath.Join(root, "empty")
	for dir, version := range map[string]string{inPath: "1-path", known: "2-known", mine: "3-mine"} {
		program(t, dir, "ffmpeg", version)
		program(t, dir, "ffprobe", version)
	}
	program(t, half, "ffmpeg", "4-half")
	broken := script(t, filepath.Join(root, "broken"), "ffmpeg", "exit 127")
	other := script(t, filepath.Join(root, "other"), "ffmpeg", "echo avconv version 11")
	for _, c := range []struct {
		name            string
		cfg             Config
		path            string
		known           []string
		ffmpeg, ffprobe string
		notes           []string // a piece of each
		off             bool
	}{
		{"the PATH before the known places", Config{}, inPath, []string{known}, "1-path", "1-path", nil, false},
		{"the known places", Config{}, empty, []string{empty, known}, "2-known", "2-known", nil, false},
		{"the settings, and the ffprobe beside", Config{FFmpeg: filepath.Join(mine, "ffmpeg")}, inPath, []string{known}, "3-mine", "3-mine", nil, false},
		{"a folder in the settings", Config{FFmpeg: mine}, inPath, nil, "3-mine", "3-mine", nil, false},
		{"no ffprobe beside", Config{FFmpeg: half}, inPath, nil, "4-half", "1-path", nil, false},
		{"wrong settings", Config{FFmpeg: "/nowhere/ffmpeg"}, inPath, nil, "1-path", "1-path", []string{"/nowhere/ffmpeg: non c'è): uso " + inPath + "/ffmpeg."}, false},
		{"one that does not start", Config{FFmpeg: broken}, inPath, nil, "1-path", "1-path", []string{"non parte, exit status 127): uso"}, false},
		{"another program", Config{FFmpeg: other}, inPath, nil, "1-path", "1-path", []string{"è un altro programma): uso"}, false},
		{"ffmpeg alone", Config{}, half, nil, "4-half", "", []string{"ffprobe non trovato"}, true},
		{"nothing", Config{}, empty, nil, "", "", []string{"ffmpeg non trovato: il player resta spento"}, true},
		{"nothing, and wrong settings", Config{FFmpeg: "/nowhere"}, empty, nil, "", "", []string{"ffmpeg non trovato", "(/nowhere: non c'è)."}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			// The PATH of the test has no ffmpeg of the system: only cat.
			tools := filepath.Join(t.TempDir(), "bin")
			cat, err := exec.LookPath("cat")
			if err != nil {
				t.Skip("no cat here")
			}
			if err := os.MkdirAll(tools, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(cat, filepath.Join(tools, "cat")); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", c.path+string(os.PathListSeparator)+tools)
			r, err := find(t.Context(), c.cfg, c.known)
			if err != nil {
				t.Fatal(err)
			}
			if r.FFmpeg.Version != c.ffmpeg || r.FFprobe.Version != c.ffprobe {
				t.Errorf("got %+v and %+v", r.FFmpeg, r.FFprobe)
			}
			if len(r.Notes) != len(c.notes) {
				t.Fatalf("notes: %+v", r.Notes)
			}
			for i, n := range r.Notes {
				if !strings.Contains(n.Text, c.notes[i]) {
					t.Errorf("note %q, want %q", n.Text, c.notes[i])
				}
			}
			if off := len(r.Notes) > 0 && r.Notes[0].Off; off != c.off {
				t.Errorf("off = %v, notes %v", off, r.Notes)
			}
			if r.FFmpeg.Found() && !r.Can.Segments() {
				t.Error("the abilities were not read")
			}
		})
	}
}

func TestACanceledSearch(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Find(ctx, Config{}); !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
}

func TestTheRealOne(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("no ffmpeg here")
	}
	r, err := Find(t.Context(), Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%+v %+v, %d decoders, notes %+v", r.FFmpeg, r.FFprobe, len(r.Can.Decoders), r.Notes)
	if !r.FFmpeg.Found() || len(r.Can.Decoders) == 0 {
		t.Error("nothing found")
	}
}

// A program in a folder where files chosen by others end up is not run, even
// when a link leads there: not even with -version.
func TestNothingIsRunFromTheFoldersOfOthers(t *testing.T) {
	root := t.TempDir()
	downloads, apart := filepath.Join(root, "downloads"), filepath.Join(root, "apart")
	ran := filepath.Join(root, "ran")
	bad := script(t, downloads, "ffmpeg", "touch '"+ran+"'; echo ffmpeg version 9")
	if err := os.MkdirAll(apart, 0o755); err != nil {
		t.Fatal(err)
	}
	link, linkDir, alias := filepath.Join(apart, "ffmpeg"), filepath.Join(apart, "dir"), filepath.Join(root, "alias")
	for name, to := range map[string]string{link: bad, linkDir: downloads, alias: downloads} {
		if err := os.Symlink(to, name); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", filepath.Join(root, "empty"))
	for _, never := range []string{downloads, alias} { // the folder itself may be a link
		for _, path := range []string{bad, downloads, link, linkDir, apart + "/../downloads/ffmpeg", filepath.Join(alias, "ffmpeg")} {
			r, err := find(context.Background(), Config{FFmpeg: path, Never: []string{"", never}}, []string{downloads})
			if err != nil || r.FFmpeg.Found() || !strings.Contains(r.Notes[len(r.Notes)-1].Text, "da lì non si lancia niente") {
				t.Errorf("%s with %s refused: %+v, %v", path, never, r, err)
			}
		}
		for path, want := range map[string]bool{filepath.Join(linkDir, "not", "there"): true, downloads + "-2/ffmpeg": false, "/usr/bin/ffmpeg": false, root: false} {
			if Inside(path, []string{never}) != want {
				t.Errorf("Inside(%s, %s) = %v", path, never, !want)
			}
		}
	}
	if _, err := os.Stat(ran); err == nil {
		t.Error("the program was run")
	}
}
