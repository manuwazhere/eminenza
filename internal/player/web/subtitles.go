package web

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/manuwazhere/eminenza/internal/player/hls"
	"github.com/manuwazhere/eminenza/internal/player/probe"
	"github.com/manuwazhere/eminenza/internal/player/subs"
)

const (
	maxSubtitle    = 20 << 20
	extractionTime = 10 * time.Minute // a whole film read from a slow disk
	keptFilms      = 20
)

// extractor takes the subtitles out of the films. They are spread in the whole
// file, so ffmpeg has to read it to its end (2 seconds for an hour on a fast
// disk, much more on a slow one): all the ones made of text are taken in one
// go, once, and kept.
type extractor struct {
	ffmpeg string
	ctx    context.Context
	wg     *sync.WaitGroup

	mu    sync.Mutex
	films map[fileKey]*extraction
	order []fileKey
}

type extraction struct {
	done chan struct{}
	text map[int][]byte
	err  error
}

// vtt waits for the subtitle of a stream, as WebVTT.
func (x *extractor) vtt(ctx context.Context, key fileKey, f probe.File, index int) ([]byte, error) {
	e, err := x.start(key, f)
	if err != nil {
		return nil, err
	}
	select {
	case <-e.done:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if e.err != nil {
		return nil, e.err
	}
	out, err := subs.ToVTT(e.text[index])
	if err != nil {
		return nil, fmt.Errorf("subtitle %d of %q: %w", index, key.path, err)
	}
	return out, nil
}

func (x *extractor) start(key fileKey, f probe.File) (*extraction, error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if e, ok := x.films[key]; ok {
		return e, nil
	}
	if err := x.ctx.Err(); err != nil {
		return nil, hls.ErrClosed
	}
	if len(x.order) >= keptFilms {
		delete(x.films, x.order[0])
		x.order = x.order[1:]
	}
	e := &extraction{done: make(chan struct{})}
	x.films[key] = e
	x.order = append(x.order, key)
	x.wg.Go(func() {
		defer close(e.done)
		ctx, cancel := context.WithTimeout(x.ctx, extractionTime)
		defer cancel()
		if e.text, e.err = extract(ctx, x.ffmpeg, key.path, f); e.err != nil { // the next request tries again
			x.mu.Lock()
			defer x.mu.Unlock()
			if x.films[key] == e {
				delete(x.films, key)
				x.order = slices.DeleteFunc(x.order, func(k fileKey) bool { return k == key })
			}
		}
	})
	return e, nil
}

// extract runs ffmpeg with a pipe for each subtitle.
func extract(ctx context.Context, ffmpeg, path string, f probe.File) (map[int][]byte, error) {
	args := []string{"-v", "error", "-nostdin", "-hide_banner", "-protocol_whitelist", "file,pipe", "-format_whitelist", probe.Formats, "-i", "file:" + path}
	var indexes []int
	for _, s := range f.Subtitles {
		if !s.Text() {
			continue
		}
		codec, format := "copy", "srt"
		switch s.Codec {
		case "ass", "ssa":
			format = "ass"
		case "webvtt":
			format = "webvtt"
		case "mov_text", "text":
			codec = "srt"
		}
		args = append(args, "-map", "0:"+strconv.Itoa(s.Index), "-c:s", codec, "-f", format, "pipe:"+strconv.Itoa(3+len(indexes)))
		indexes = append(indexes, s.Index)
	}
	if len(indexes) == 0 {
		return nil, fmt.Errorf("extract from %q: %w", path, subs.ErrNoSubtitles)
	}
	cmd := exec.CommandContext(ctx, ffmpeg, args...)
	cmd.Env = probe.Environment()
	cmd.WaitDelay = 2 * time.Second
	complaints := &half{}
	cmd.Stderr = complaints
	var readers, writers []*os.File
	closeAll := func(l []*os.File) {
		for _, p := range l {
			_ = p.Close()
		}
	}
	for range indexes {
		r, w, err := os.Pipe()
		if err != nil {
			closeAll(readers)
			closeAll(writers)
			return nil, fmt.Errorf("extract from %q: %w", path, err)
		}
		readers, writers = append(readers, r), append(writers, w)
	}
	cmd.ExtraFiles = writers
	err := cmd.Start()
	closeAll(writers) // ffmpeg has its own: when it ends, so do the readers
	if err != nil {
		closeAll(readers)
		return nil, fmt.Errorf("extract from %q: %w", path, err)
	}
	_ = hls.FirstToGo(cmd.Process.Pid)
	text := make([][]byte, len(indexes))
	errs := make([]error, len(indexes)+1)
	var wg sync.WaitGroup
	for i, r := range readers {
		wg.Go(func() {
			defer r.Close()
			b, err := io.ReadAll(io.LimitReader(r, maxSubtitle+1))
			if err == nil && len(b) > maxSubtitle {
				err = fmt.Errorf("subtitle %d is over %d bytes", indexes[i], maxSubtitle)
			}
			text[i], errs[i] = b, err
		})
	}
	wg.Wait()
	errs[len(indexes)] = cmd.Wait()
	if errs[len(indexes)] == nil && complaints.said != "" {
		errs[len(indexes)] = errors.New(complaints.said)
	}
	if err := errors.Join(errs...); err != nil {
		return nil, fmt.Errorf("extract from %q: %w", path, err)
	}
	out := map[int][]byte{}
	for i, n := range indexes {
		out[n] = text[i]
	}
	return out, nil
}

// half hears in what ffmpeg complains about that the disk did not give the film
// to its end: the subtitles taken are only a part, and its code is 0 all the
// same. Its other complaints are about what the film has inside, would be the
// same the next time, and throw nothing away.
type half struct {
	line []byte
	said string // the line that says it, empty when there is none
}

func (h *half) Write(p []byte) (int, error) {
	for _, c := range p {
		if c != '\n' {
			if len(h.line) < 4<<10 {
				h.line = append(h.line, c)
			}
			continue
		}
		if s := string(h.line); strings.HasSuffix(s, "Input/output error") {
			h.said = s
		}
		h.line = h.line[:0]
	}
	return len(p), nil
}

// beside reads a subtitle that is a file of its own.
func beside(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("subtitle: %w", err)
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxSubtitle))
	if err != nil {
		return nil, fmt.Errorf("subtitle: %w", err)
	}
	out, err := subs.ToVTT(b)
	if err != nil {
		return nil, fmt.Errorf("subtitle %q: %w", path, err)
	}
	return out, nil
}
