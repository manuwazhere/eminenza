package web

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/manuwazhere/eminenza/internal/player/probe"
)

// An ffmpeg that the disk stops in the middle of the film ends with 0, and only
// its complaints say so: that half of the subtitles is not given nor kept, and
// all of them are there when the disk reads well again. What else it complains
// about throws nothing away (message 670, 2).
func TestHalfOfTheSubtitles(t *testing.T) {
	for _, p := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(p); err != nil {
			t.Skip("no " + p)
		}
	}
	dir := t.TempDir()
	srt, path, bad, wrapper := filepath.Join(dir, "s.srt"), filepath.Join(dir, "film.mkv"), filepath.Join(dir, "bad"), filepath.Join(dir, "ffmpeg")
	var b strings.Builder
	for i := 1; i < 60; i++ {
		fmt.Fprintf(&b, "%d\n00:00:%02d,000 --> 00:00:%02d,900\nRiga %d\n\n", i, i, i, i)
	}
	write := func(name, text string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(name, []byte(text), mode); err != nil {
			t.Fatal(err)
		}
	}
	write(srt, b.String(), 0o600)
	if out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc2=s=160x90:r=25:d=60", "-i", srt, "-map", "0", "-map", "1",
		"-c:v", "libx264", "-preset", "ultrafast", "-c:s", "srt", path).CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg: %v: %s", err, out)
	}
	f, err := probe.Prober{Path: "ffprobe"}.File(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		says string
		half bool
	}{
		{"[in#0/matroska,webm @ 0x55d0c0] Error during demuxing: Input/output error", true},
		{"file:film.mkv: Input/output error", true}, // before ffmpeg 6
		{"[srt @ 0x55d0c0] Application provided invalid, non monotonically increasing dts to muxer in stream 0: 9000 >= 9000", false},
		{"[matroska,webm @ 0x55d0c0] Element at 0x5f2 ending at 0x9a1 exceeds containing master element ending at 0x99b", false},
	} {
		part := ""
		if c.half {
			part = "-t 30"
		}
		write(bad, "", 0o600)
		write(wrapper, fmt.Sprintf("#!/bin/sh\n[ -e '%s' ] || exec ffmpeg \"$@\"\nffmpeg %s \"$@\"\necho '%s' >&2\n", bad, part, c.says), 0o755)
		var wg sync.WaitGroup
		x := &extractor{ffmpeg: wrapper, ctx: t.Context(), wg: &wg, films: map[fileKey]*extraction{}}
		key := fileKey{path, info.Size(), info.ModTime()}
		out, err := x.vtt(t.Context(), key, f, f.Subtitles[0].Index)
		wg.Wait()
		if n := strings.Count(string(out), "Riga "); c.half && err == nil {
			t.Errorf("%s: %d subtitles of 59 are given as if they were all", c.says, n)
		} else if !c.half && (err != nil || n != 59) {
			t.Errorf("%s: %d subtitles of 59, %v", c.says, n, err)
		}
		if err := os.Remove(bad); err != nil {
			t.Fatal(err)
		}
		out, err = x.vtt(t.Context(), key, f, f.Subtitles[0].Index)
		wg.Wait()
		if n := strings.Count(string(out), "Riga "); err != nil || n != 59 {
			t.Errorf("%s: %d subtitles of 59 when the disk reads well, %v", c.says, n, err)
		}
	}
}
