package probe

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Formats are the containers ffprobe and ffmpeg may open (-format_whitelist).
// ffmpeg goes by the content, not by the name: a "film.mkv" that holds a
// playlist (ffconcat, HLS) would make it open other files of the disk, and
// -protocol_whitelist does not stop that. These are the ones of the videos
// the import takes.
const Formats = "matroska,mov,avi,mpegts,mpeg,asf"

// ErrUnreadable is a file that ffprobe does not recognize as a video: broken,
// not finished, or something else. Trying again gives the same answer.
var ErrUnreadable = errors.New("not a readable video")

const (
	defaultTimeout = 30 * time.Second
	maxAnswer      = 8 << 20 // a normal one is 10 KB
	maxComplaint   = 16 << 10
)

// Prober runs ffprobe.
type Prober struct {
	Path    string        // of ffprobe
	Timeout time.Duration // for one file; 0 = 30 seconds
}

// File asks ffprobe what is in the file at path. The error is ErrUnreadable
// when the file is at fault; any other one (file missing, ffprobe missing,
// time over) says nothing about the content.
func (p Prober) File(ctx context.Context, path string) (File, error) {
	info, err := os.Stat(path)
	if err != nil {
		return File{}, fmt.Errorf("probe: %w", err)
	}
	if !info.Mode().IsRegular() { // a pipe would hang
		return File{}, fmt.Errorf("probe %q: not a regular file", path)
	}
	timeout := p.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, p.Path,
		"-v", "error",
		"-protocol_whitelist", "file,pipe",
		"-format_whitelist", Formats,
		"-print_format", "json",
		"-show_streams", "-show_format", "-show_chapters",
		"-i", "file:"+path) // file: so that no name is taken for an option or a protocol
	cmd.Env = Environment()
	cmd.WaitDelay = 2 * time.Second
	stdout, stderr := &limited{max: maxAnswer}, &limited{max: maxComplaint, drop: true}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	err = cmd.Run()
	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil:
		return File{}, fmt.Errorf("probe %q: %w", path, ctx.Err())
	case stdout.over:
		return File{}, fmt.Errorf("probe %q: %w: the answer of ffprobe is over %d bytes", path, ErrUnreadable, maxAnswer)
	case errors.As(err, &exit) && exit.Exited():
		return File{}, fmt.Errorf("probe %q: %w: %s", path, ErrUnreadable, strings.TrimPrefix(lastLine(stderr.buf.String()), "file:"+path+": "))
	case err != nil:
		return File{}, fmt.Errorf("probe %q: %w", path, err)
	}
	f, err := Parse(stdout.buf.Bytes())
	if err != nil {
		return File{}, fmt.Errorf("probe %q: %w", path, err)
	}
	return f, nil
}

// Environment is all that ffprobe and ffmpeg get of ours: the rest holds the keys of
// Eminenza, and the files it reads come from strangers.
func Environment() []string {
	env := []string{"LC_ALL=C"}
	for _, k := range []string{"PATH", "HOME", "TMPDIR", "LD_LIBRARY_PATH"} {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	return env
}

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		s = s[i+1:]
	}
	if s == "" {
		return "no reason given"
	}
	return s
}

var errOver = errors.New("too much output")

// limited keeps the first max bytes: after them it fails, which ends the
// program, or with drop it goes on and forgets the rest.
type limited struct {
	buf  bytes.Buffer
	max  int
	drop bool
	over bool
}

func (l *limited) Write(p []byte) (int, error) {
	if room := l.max - l.buf.Len(); len(p) > room {
		l.buf.Write(p[:room])
		l.over = true
		if !l.drop {
			return room, errOver
		}
		return len(p), nil
	}
	return l.buf.Write(p)
}
