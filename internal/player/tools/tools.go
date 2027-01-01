// Package tools finds ffmpeg and ffprobe, which are programs of the system
// and not part of Eminenza, asks them what they can do, and says in Italian
// what will not work without the rest. With the player switched off nobody
// calls it.
package tools

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/manuwazhere/eminenza/internal/player/probe"
)

// Config is what the settings say: the path of a program, or of the folder
// that holds it. Empty = look for it.
type Config struct {
	FFmpeg  string
	FFprobe string
	// Never are the folders no program is run from (Inside).
	Never []string
}

// Report is what was found, once for the life of the process or until the
// settings change.
type Report struct {
	FFmpeg  Program
	FFprobe Program
	Can     Abilities // of FFmpeg
	Notes   []Note    // for the Stato page, the worst first
}

// Program is one that was found and runs; the zero value is one that was not.
type Program struct {
	Path    string
	Version string // "6.1.1-3ubuntu5"
}

// Found reports whether there is a program.
func (p Program) Found() bool { return p.Path != "" }

// Note is a sentence for the Stato page.
type Note struct {
	Off  bool // the player cannot work at all
	Text string
}

// knownDirs are the places a service may not have in its PATH: the ffmpeg of
// Jellyfin, and Homebrew on the Mac.
var knownDirs = []string{"/usr/lib/jellyfin-ffmpeg", "/usr/local/bin", "/opt/homebrew/bin", "/usr/bin"}

// timeout is for one question to one program; they answer in 0.1 seconds.
const timeout = 10 * time.Second

// Find looks for the two programs: the settings first, then the PATH, then
// the known places. A path of the settings that does not work is told, and
// the search goes on. The error is only the one of ctx.
func Find(ctx context.Context, cfg Config) (Report, error) {
	return find(ctx, cfg, knownDirs)
}

func find(ctx context.Context, cfg Config, dirs []string) (Report, error) {
	var r Report
	var notes []Note
	r.FFmpeg, notes = locate(ctx, "ffmpeg", cfg.FFmpeg, "", dirs, cfg.Never)
	r.Notes = append(r.Notes, notes...)
	// The ffprobe beside the chosen ffmpeg is the one of the same version.
	r.FFprobe, notes = locate(ctx, "ffprobe", cfg.FFprobe, r.FFmpeg.Path, dirs, cfg.Never)
	r.Notes = append(r.Notes, notes...)
	if r.FFmpeg.Found() {
		can, err := ask(ctx, r.FFmpeg.Path)
		if err != nil && ctx.Err() == nil {
			r.Notes = append(r.Notes, Note{Text: fmt.Sprintf("ffmpeg non dice che cosa sa fare (%s): si potranno vedere solo i film che il browser legge da solo.", reason(err))})
		}
		r.Can = can
		if err == nil {
			r.Notes = append(r.Notes, can.missing()...)
		}
	}
	if err := ctx.Err(); err != nil {
		return Report{}, fmt.Errorf("look for ffmpeg: %w", err)
	}
	r.Notes = append(r.absent(), r.Notes...)
	return r, nil
}

// absent is the sentence for the programs that are not there.
func (r Report) absent() []Note {
	const install = "Si installa con il sistema (Debian e Ubuntu: «apt install ffmpeg»; Mac: «brew install ffmpeg»)."
	switch {
	case !r.FFmpeg.Found() && !r.FFprobe.Found():
		return []Note{{Off: true, Text: "ffmpeg non trovato: il player resta spento, il resto di Eminenza funziona come sempre. " + install}}
	case !r.FFprobe.Found():
		return []Note{{Off: true, Text: "ffprobe non trovato: senza, Eminenza non sa che cosa c'è nei film e il player resta spento. Di solito arriva insieme a ffmpeg. " + install}}
	case !r.FFmpeg.Found():
		return []Note{{Text: "ffmpeg non trovato: si potranno vedere solo i film che il browser legge da solo. " + install}}
	}
	return nil
}

// locate returns the first candidate that runs. beside is the path of the
// other program, "" for none.
func locate(ctx context.Context, name, configured, beside string, dirs, never []string) (Program, []Note) {
	var complaint error
	if configured != "" {
		path := configured
		if info, err := os.Stat(path); err == nil && info.IsDir() {
			path = filepath.Join(path, name)
		}
		p, err := try(ctx, name, path, never)
		if err == nil {
			return p, nil
		}
		complaint = err
	}
	var paths []string
	if beside != "" {
		paths = append(paths, filepath.Join(filepath.Dir(beside), name))
	}
	paths = append(paths, name) // the PATH
	for _, d := range dirs {
		paths = append(paths, filepath.Join(d, name))
	}
	var found Program
	for _, path := range paths {
		if p, err := try(ctx, name, path, never); err == nil {
			found = p
			break
		}
	}
	if complaint == nil {
		return found, nil
	}
	text := fmt.Sprintf("Il percorso di %s nelle Impostazioni non funziona (%s: %s)", name, configured, reason(complaint))
	if found.Found() {
		text += ": uso " + found.Path
	}
	return found, []Note{{Text: text + "."}}
}

var versionLine = regexp.MustCompile(`^(\S+) version (\S+)`)

// try runs path -version: a program that is there may still not start (a
// library missing, another processor).
func try(ctx context.Context, name, path string, never []string) (Program, error) {
	full, err := exec.LookPath(path)
	if err != nil {
		return Program{}, err
	}
	if Inside(full, never) {
		return Program{}, errNever
	}
	out, err := output(ctx, full, "-version")
	if err != nil {
		return Program{}, err
	}
	m := versionLine.FindStringSubmatch(out)
	if m == nil || m[1] != name {
		return Program{}, errOther
	}
	return Program{Path: full, Version: m[2]}, nil
}

var (
	errOther = errors.New("another program")
	errNever = errors.New("in a folder no program is run from")
)

// Inside reports whether path is one of dirs or under it, as it is written or
// where its links lead. The files of the downloads, of the library and of the
// data are chosen by others: a program there is never run (message 636).
func Inside(path string, dirs []string) bool {
	for _, dir := range dirs {
		if dir == "" {
			continue
		}
		for _, d := range []string{absolute(dir), real(dir)} {
			for _, p := range []string{absolute(path), real(path)} {
				if rel, err := filepath.Rel(d, p); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
					return true
				}
			}
		}
	}
	return false
}

func absolute(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return filepath.Clean(path)
}

// real follows the links of path, of the part of it that exists.
func real(path string) string {
	path = absolute(path)
	for rest := ""; ; {
		if p, err := filepath.EvalSymlinks(path); err == nil {
			return filepath.Join(p, rest)
		}
		up := filepath.Dir(path)
		if up == path {
			return filepath.Join(path, rest)
		}
		path, rest = up, filepath.Join(filepath.Base(path), rest)
	}
}

// reason says in Italian why a program cannot be used.
func reason(err error) string {
	var exit *exec.ExitError
	switch {
	case errors.Is(err, errOther):
		return "è un altro programma"
	case errors.Is(err, errNever):
		return "sta fra i download, nella libreria o nei dati di Eminenza, e da lì non si lancia niente"
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, exec.ErrNotFound):
		return "non c'è"
	case errors.Is(err, fs.ErrPermission):
		return "non si può eseguire"
	case errors.Is(err, context.DeadlineExceeded):
		return "non risponde"
	case errors.As(err, &exit):
		return "non parte, " + exit.Error()
	}
	return err.Error()
}

func output(ctx context.Context, path string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = probe.Environment()
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	return string(out), err
}

// Abilities are the names ffmpeg lists. Decoders and encoders are by codec,
// as ffprobe names it ("dts", not "dca").
type Abilities struct {
	Decoders map[string]bool
	Encoders map[string]bool
	Demuxers map[string]bool
	Muxers   map[string]bool
}

func ask(ctx context.Context, ffmpeg string) (Abilities, error) {
	var a Abilities
	for _, q := range []struct {
		flag string
		into *map[string]bool
		read func(string) map[string]bool
	}{
		{"-decoders", &a.Decoders, codecs},
		{"-encoders", &a.Encoders, codecs},
		{"-demuxers", &a.Demuxers, formats},
		{"-muxers", &a.Muxers, formats},
	} {
		out, err := output(ctx, ffmpeg, "-v", "error", "-hide_banner", q.flag)
		if err != nil {
			return Abilities{}, fmt.Errorf("%s: %w", q.flag, err)
		}
		*q.into = q.read(out)
	}
	return a, nil
}

var codecOf = regexp.MustCompile(`\(codec (\S+)\)$`)

// codecs reads -decoders and -encoders:
//
//	A....D dca                  DCA (DTS Coherent Acoustics) (codec dts)
//	A....D truehd               TrueHD
func codecs(list string) map[string]bool {
	set := map[string]bool{}
	for _, line := range rows(list) {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		if m := codecOf.FindStringSubmatch(line); m != nil {
			set[m[1]] = true
		} else {
			set[f[1]] = true
		}
	}
	return set
}

// formats reads -demuxers and -muxers, whose flags have two columns up to
// ffmpeg 6 and three later:
//
//	D  matroska,webm   Matroska / WebM
//	D d lavfi           Libavfilter virtual input device
func formats(list string) map[string]bool {
	set := map[string]bool{}
	for _, line := range rows(list) {
		f := strings.Fields(line)
		for len(f) > 0 && strings.Trim(f[0], "DEd") == "" {
			f = f[1:]
		}
		if len(f) == 0 {
			continue
		}
		for _, name := range strings.Split(f[0], ",") {
			set[name] = true
		}
	}
	return set
}

// rows are the lines after the legend, which ends with a line of dashes.
func rows(list string) []string {
	lines := strings.Split(strings.ReplaceAll(list, "\r", ""), "\n")
	i := slices.IndexFunc(lines, func(l string) bool {
		l = strings.TrimSpace(l)
		return l != "" && strings.Trim(l, "-") == ""
	})
	var out []string
	for _, l := range lines[i+1:] {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}
