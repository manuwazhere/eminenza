package hls

import (
	"strconv"
	"strings"
	"time"

	"github.com/manuwazhere/eminenza/internal/player/plan"
	"github.com/manuwazhere/eminenza/internal/player/probe"
)

// Film is a film to prepare, with the decision taken for a browser.
type Film struct {
	Path string
	File probe.File
	Plan plan.Plan // Remux or Audio
	// OnlyIDR is for a browser that begins only on a full keyframe (opening.go).
	OnlyIDR bool
}

func (f Film) audio() *probe.Audio {
	for i := range f.File.Audio {
		if f.File.Audio[i].Index == f.Plan.Audio {
			return &f.File.Audio[i]
		}
	}
	return nil
}

// arguments make ffmpeg write the film from piece n on to its output. There is
// no -readrate: it goes as fast as we read, and we stop reading.
func arguments(f Film, x Index, n int) []string {
	args := []string{"-v", "error", "-nostdin", "-hide_banner",
		"-protocol_whitelist", "file,pipe", "-format_whitelist", probe.Formats}
	if n > 0 {
		// A moment before the keyframe: the sound of a piece begins a little
		// before its picture, as when the same ffmpeg made the piece before, or
		// there would be a hole of 50 milliseconds where two of them meet. The
		// fragments before the keyframe are thrown away. ffmpeg adds to -ss the
		// start time of the file.
		args = append(args, "-ss", strconv.FormatFloat(max(x.Cuts[n]-x.Zero-250*time.Millisecond, 0).Seconds(), 'f', 6, 64))
	}
	// -copyts and the two options below keep the clock of the file, so that a
	// piece has the same times whoever makes it. Without genpts the H.264 of an
	// AVI has no times at all.
	args = append(args, "-fflags", "+genpts", "-copyts", "-i", "file:"+f.Path,
		"-map", "0:"+strconv.Itoa(f.Plan.Video), "-c:v", "copy")
	if f.Plan.VideoTag != "" {
		args = append(args, "-tag:v", f.Plan.VideoTag)
	}
	head := "empty_moov"
	if a := f.audio(); a != nil {
		args = append(args, "-map", "0:"+strconv.Itoa(a.Index))
		switch {
		case f.Plan.Mode == plan.Audio:
			args = append(args, "-c:a", "aac", "-ar", "48000", "-b:a", rate(f.Plan.Layout), "-af", "aformat=channel_layouts="+f.Plan.Layout)
		case a.Codec == "aac" && f.File.Container != probe.MP4 && f.File.Container != probe.Matroska:
			args = append(args, "-c:a", "copy", "-bsf:a", "aac_adtstoasc")
		default:
			args = append(args, "-c:a", "copy")
			if a.Codec == "ac3" || a.Codec == "eac3" {
				head = "delay_moov" // their head is known only after a packet
			}
		}
	}
	return append(args, "-map_metadata", "-1", "-map_chapters", "-1", "-avoid_negative_ts", "disabled", "-use_editlist", "0",
		"-max_muxing_queue_size", "4096", "-f", "mp4",
		// Without it ffmpeg keeps in memory all that is between two keyframes.
		"-frag_duration", strconv.FormatInt(inMemory.Microseconds(), 10),
		"-movflags", strings.Join([]string{"+frag_keyframe", head, "default_base_moof", "negative_cts_offsets", "frag_discont"}, "+"), "pipe:1")
}

func rate(layout string) string {
	switch layout {
	case "mono":
		return "96k"
	case "stereo":
		return "192k"
	}
	return "384k"
}

// gigabytes is for the sentences: 1,5 GB.
func gigabytes(n int64) string {
	return strings.Replace(strconv.FormatFloat(float64(n)/(1<<30), 'f', 1, 64), ".", ",", 1) + " GB"
}
