package hls

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"math"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/manuwazhere/eminenza/internal/player/probe"
)

// Index says where a film is cut. The picture is copied, so a piece can only
// begin on a keyframe, and the playlist, which is given whole before any piece
// exists, must know where they really are.
type Index struct {
	Cuts []time.Duration // where each piece begins, by the clock of the file
	End  time.Duration   // where the last one ends
	Zero time.Duration   // the start time ffmpeg counts -ss from
	// OpenGOP is that some keyframes are followed by frames shown before them,
	// which want the frames before the keyframe: after a jump they are not
	// there. Common in Blu-rays, TV recordings and x265. A decoder may shrug or
	// stop: the one inside Chrome, without a chip, stops (even on the file as it
	// is), so only the device can tell.
	OpenGOP bool
}

// ErrNoIndex is a film whose keyframes cannot be found.
var ErrNoIndex = errors.New("no keyframes found")

// Len is the number of pieces.
func (x Index) Len() int { return len(x.Cuts) }

// Length is how long piece n is.
func (x Index) Length(n int) time.Duration {
	if n == len(x.Cuts)-1 {
		return x.End - x.Cuts[n]
	}
	return x.Cuts[n+1] - x.Cuts[n]
}

// Duration is the one of the film.
func (x Index) Duration() time.Duration { return x.End - x.Cuts[0] }

// At is the piece that holds a time of the file; the first one for a time
// before it. A few milliseconds are forgiven: containers round.
func (x Index) At(t time.Duration) int {
	n, found := slices.BinarySearch(x.Cuts, t+5*time.Millisecond)
	if found {
		return n
	}
	return max(n-1, 0)
}

// findIndex asks ffprobe for the keyframes. Most files have an index of their
// own, so it is enough to jump every few seconds and read two packets: 0.07
// seconds for one hour of MKV. A transport stream has none, and is read whole
// (5 seconds for an hour).
func findIndex(ctx context.Context, ffprobe, path string, f probe.File) (Index, error) {
	ctx, cancel := context.WithTimeout(ctx, indexTime)
	defer cancel()
	if f.Duration > 0 && f.Duration < 24*time.Hour && f.Container != probe.MPEGTS && f.Container != probe.MPEGPS {
		var at []string
		for t := time.Duration(0); t < f.Duration; t += pieceLength {
			at = append(at, strconv.FormatFloat(t.Seconds(), 'f', 3, 64)+"%+#2")
		}
		// The last one goes on to the end, to see where the picture stops. It says
		// how long: without an end ffprobe gives it the two packets of the one
		// before, and the film ended seconds too early.
		at = append(at, strconv.FormatFloat(max(f.Duration-time.Second, 0).Seconds(), 'f', 3, 64)+"%+86400")
		p, err := packets(ctx, ffprobe, path, f.Video, strings.Join(at, ","))
		if err != nil {
			return Index{}, err
		}
		if x, ok := cut(p.keys, p.end, p.zero); ok && x.longest() <= 30*time.Second {
			x.OpenGOP = p.open
			return x, nil
		}
	}
	p, err := packets(ctx, ffprobe, path, f.Video, "")
	if err != nil {
		return Index{}, err
	}
	x, ok := cut(p.keys, p.end, p.zero)
	if !ok {
		return Index{}, fmt.Errorf("index %q: %w", path, ErrNoIndex)
	}
	x.OpenGOP = p.open
	return x, nil
}

func (x Index) longest() time.Duration {
	var l time.Duration
	for n := range x.Cuts {
		l = max(l, x.Length(n))
	}
	return l
}

// found is what the packets of the video say.
type found struct {
	keys []time.Duration
	end  time.Duration
	zero time.Duration
	open bool
}

// packets runs ffprobe on the packets of the video, all of them or the ones of
// the intervals.
func packets(ctx context.Context, ffprobe, path string, v *probe.Video, intervals string) (found, error) {
	args := []string{"-v", "error", "-protocol_whitelist", "file,pipe", "-format_whitelist", probe.Formats,
		"-select_streams", strconv.Itoa(v.Index), "-show_entries", "packet=pts_time,dts_time,flags:format=start_time", "-of", "csv"}
	if intervals != "" {
		args = append(args, "-read_intervals", intervals)
	}
	cmd := exec.CommandContext(ctx, ffprobe, append(args, "-i", "file:"+path)...)
	cmd.Env = probe.Environment()
	cmd.WaitDelay = 2 * time.Second
	complaint := &tail{}
	cmd.Stderr = complaint
	out, err := cmd.StdoutPipe()
	if err != nil {
		return found{}, fmt.Errorf("index %q: %w", path, err)
	}
	if err := cmd.Start(); err != nil {
		return found{}, fmt.Errorf("index %q: %w", path, err)
	}
	var p found
	last := time.Duration(math.MinInt64)
	key := last // the packet before, if it was a keyframe
	lines := bufio.NewScanner(out)
	for lines.Scan() {
		f := strings.Split(lines.Text(), ",") // packet,1.234,1.150,K__
		switch {
		case f[0] == "format" && len(f) > 1:
			p.zero, _ = moment(f[1])
		case f[0] == "packet" && len(f) > 3:
			t, ok := moment(f[1])
			if !ok {
				t, ok = moment(f[2]) // an AVI has only these
			}
			if !ok {
				continue
			}
			last = max(last, t)
			if strings.HasPrefix(f[3], "K") {
				p.keys = append(p.keys, t)
				key = t
				continue
			}
			p.open = p.open || t < key
			key = math.MinInt64
		}
	}
	scanErr := lines.Err()
	err = cmd.Wait()
	switch {
	case ctx.Err() != nil:
		return found{}, fmt.Errorf("index %q: %w", path, ctx.Err())
	case scanErr != nil:
		return found{}, fmt.Errorf("index %q: %w", path, scanErr)
	case err != nil:
		return found{}, fmt.Errorf("index %q: %w: %s", path, err, complaint)
	}
	frame := 40 * time.Millisecond
	if v.FrameRate > 1 {
		frame = time.Duration(float64(time.Second) / v.FrameRate)
	}
	p.end = last + frame
	return p, nil
}

func moment(s string) (time.Duration, bool) {
	n, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(n) || math.Abs(n) > 1e7 {
		return 0, false
	}
	return time.Duration(math.Round(n*1e6)) * time.Microsecond, true
}

// cut chooses the keyframes to cut on: each time the one nearest to the wished
// length, and at least a second away. The end of the film counts as one, so no
// crumbs are left there.
func cut(keys []time.Duration, end, zero time.Duration) (Index, bool) {
	slices.Sort(keys)
	if len(keys) == 0 || end <= keys[0] {
		return Index{}, false
	}
	x := Index{Cuts: []time.Duration{keys[0]}, End: end, Zero: zero}
	keys = append(keys, end)
	for {
		last := x.Cuts[len(x.Cuts)-1]
		from, _ := slices.BinarySearch(keys, last+time.Second)
		left := keys[min(from, len(keys)-1):]
		wish := last + pieceLength
		i, _ := slices.BinarySearch(left, wish)
		if i == len(left) || i > 0 && wish-left[i-1] <= left[i]-wish {
			i--
		}
		if i == len(left)-1 || end-left[i] < time.Second {
			return x, true
		}
		x.Cuts = append(x.Cuts, left[i])
	}
}
