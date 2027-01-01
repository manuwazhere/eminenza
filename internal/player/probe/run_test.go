package probe

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fake writes a shell script to stand for ffprobe.
func fake(t *testing.T, script string) Prober {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ffprobe")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return Prober{Path: path}
}

func write(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestTheCommandIsGuarded(t *testing.T) {
	t.Setenv("TMDB_READ_TOKEN", "very-secret")
	dir := t.TempDir()
	p := fake(t, `printf '%s\n' "$@" > "`+dir+`/args"; env > "`+dir+`/env"; echo '{"format":{"format_name":"avi"}}'`)
	film := write(t, "-i concat:a|b.avi", "x")
	f, err := p.File(t.Context(), film)
	if err != nil || f.Container != AVI {
		t.Fatalf("got %+v, %v", f, err)
	}
	args, _ := os.ReadFile(filepath.Join(dir, "args"))
	for _, want := range []string{"-protocol_whitelist\nfile,pipe\n", "-format_whitelist\n" + Formats + "\n", "-i\nfile:" + film + "\n"} {
		if !strings.Contains(string(args), want) {
			t.Errorf("no %q in %q", want, args)
		}
	}
	env, err := os.ReadFile(filepath.Join(dir, "env"))
	if err != nil || strings.Contains(string(env), "very-secret") {
		t.Errorf("our environment reached ffprobe: %q, %v", env, err)
	}
}

func TestWhoIsAtFault(t *testing.T) {
	film := write(t, "film.mkv", "x")
	_, err := fake(t, "echo first >&2; echo 'moov atom not found' >&2; exit 1").File(t.Context(), film)
	if !errors.Is(err, ErrUnreadable) || !strings.Contains(err.Error(), "moov atom not found") {
		t.Errorf("a broken file: %v", err)
	}
	_, err = fake(t, "yes 0123456789").File(t.Context(), film)
	if !errors.Is(err, ErrUnreadable) {
		t.Errorf("an endless answer: %v", err)
	}
	_, err = fake(t, "exit 0").File(t.Context(), film+".not-there")
	if !errors.Is(err, fs.ErrNotExist) || errors.Is(err, ErrUnreadable) {
		t.Errorf("a missing file: %v", err)
	}
	_, err = Prober{Path: "/nowhere/ffprobe"}.File(t.Context(), film)
	if err == nil || errors.Is(err, ErrUnreadable) {
		t.Errorf("a missing ffprobe: %v", err)
	}
	_, err = fake(t, "exit 0").File(t.Context(), t.TempDir())
	if err == nil || errors.Is(err, ErrUnreadable) {
		t.Errorf("a folder: %v", err)
	}
}

func TestTimeIsLimited(t *testing.T) {
	film := write(t, "film.mkv", "x")
	p := fake(t, "exec sleep 60")
	p.Timeout = 100 * time.Millisecond
	start := time.Now()
	if _, err := p.File(t.Context(), film); !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrUnreadable) {
		t.Errorf("got %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := p.File(ctx, film); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled: got %v", err)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("took %v", d)
	}
}

// With the real programs, when they are there.
func TestRealFFprobe(t *testing.T) {
	ffprobe, err1 := exec.LookPath("ffprobe")
	ffmpeg, err2 := exec.LookPath("ffmpeg")
	if err1 != nil || err2 != nil {
		t.Skip("no ffmpeg here")
	}
	dir := t.TempDir()
	film := filepath.Join(dir, "-perché %d: no?.mkv")
	out, err := exec.Command(ffmpeg, "-v", "error", "-f", "lavfi", "-i", "testsrc2=s=320x180:r=25:d=2", "-f", "lavfi", "-i", "sine=d=2",
		"-c:v", "mpeg4", "-c:a", "ac3", "-metadata:s:a:0", "language=ita", "file:"+film).CombinedOutput()
	if err != nil {
		t.Fatalf("ffmpeg: %v: %s", err, out)
	}
	p := Prober{Path: ffprobe}
	f, err := p.File(t.Context(), film)
	if err != nil {
		t.Fatal(err)
	}
	if f.Container != Matroska || f.Video == nil || f.Video.Width != 320 || f.Speaks("it") != Yes || f.Duration.Round(100*time.Millisecond) != 2*time.Second {
		t.Errorf("got %+v", f)
	}

	// A playlist dressed as a film must not make ffprobe open its neighbor.
	if err := os.Rename(film, filepath.Join(dir, "neighbor.mkv")); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"concat.mkv": "ffconcat version 1.0\nfile neighbor.mkv\n",
		"text.mkv":   "hello",
		"empty.mkv":  "",
	} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if f, err := p.File(t.Context(), path); !errors.Is(err, ErrUnreadable) {
			t.Errorf("%s: got %+v, %v", name, f, err)
		} else {
			t.Log(err)
		}
	}
}
