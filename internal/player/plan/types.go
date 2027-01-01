package plan

import (
	"fmt"
	"slices"
	"strings"

	"github.com/manuwazhere/eminenza/internal/player/probe"
)

// Questions are the types the page asks its browser about for a film: Files
// with canPlayType, Pieces with MediaSource.isTypeSupported (canPlayType
// where there is no MediaSource). The answers make a Browser.
type Questions struct {
	Files  []string
	Pieces []string
}

// Ask lists the questions about a film, for every audio track, so that
// another one can be chosen without asking again.
func Ask(f probe.File) Questions {
	var q Questions
	if f.Video == nil {
		return q
	}
	add := func(l *[]string, t string) {
		if t != "" && !slices.Contains(*l, t) {
			*l = append(*l, t)
		}
	}
	add(&q.Pieces, pieceVideo(*f.Video))
	if len(f.Audio) == 0 {
		add(&q.Files, fileType(f, nil))
	}
	for i := range f.Audio {
		add(&q.Files, fileType(f, &f.Audio[i]))
		add(&q.Pieces, pieceAudio(f.Audio[i]))
	}
	return q
}

// fileType is the type of the file as it is, "" when no browser would take
// it: then it is never asked, and never direct.
func fileType(f probe.File, a *probe.Audio) string {
	kind := map[probe.Container]string{probe.MP4: "video/mp4", probe.Matroska: "video/x-matroska"}[f.Container]
	codecs := videoCodec(*f.Video)
	// Safari does not play HEVC tagged hev1, whatever it answers.
	if f.Container == probe.MP4 && f.Video.Codec == "hevc" && f.Video.Tag != "hvc1" && f.Video.Tag != "dvh1" {
		return ""
	}
	if kind == "" || codecs == "" {
		return ""
	}
	if a != nil {
		c := audioCodec(*a)
		if c == "" {
			return ""
		}
		codecs += ", " + c
	}
	return kind + `; codecs="` + codecs + `"`
}

// pieceVideo and pieceAudio are the types of the pieces, asked apart so that
// the answer says which of the two is the trouble.
func pieceVideo(v probe.Video) string {
	c := videoCodec(v)
	if c == "" {
		return ""
	}
	return `video/mp4; codecs="` + c + `"`
}

func pieceAudio(a probe.Audio) string {
	c := audioCodec(a)
	if c == "" || c == "vorbis" { // not in MP4
		return ""
	}
	return `audio/mp4; codecs="` + c + `"`
}

// videoCodec is the RFC 6381 name of a video, "" for one no browser plays
// (DivX, MPEG-2, VC-1…).
func videoCodec(v probe.Video) string {
	level := v.Level
	if d := v.DolbyVision; d != nil && d.Compatible == 0 {
		// Without Dolby Vision the colors are wrong: only who has it. The level
		// of Dolby Vision goes with size and speed; 6 is 4K at 24.
		return fmt.Sprintf("dvh1.%02d.06", d.Profile)
	}
	switch v.Codec {
	case "h264":
		// The profile as two bytes: the number and the constraints.
		profile, ok := map[string]string{
			"Constrained Baseline": "42E0", "Baseline": "4200", "Main": "4D40", "High": "6400",
			"High 10": "6E00", "High 4:2:2": "7A00", "High 4:4:4 Predictive": "F400",
		}[v.Profile]
		if !ok {
			return ""
		}
		if level < 10 || level > 62 {
			level = 41
		}
		return fmt.Sprintf("avc1.%s%02X", profile, level)
	case "hevc":
		if level <= 0 {
			level = 120
		}
		switch v.Profile {
		case "Main":
			return fmt.Sprintf("hvc1.1.6.L%d.B0", level)
		case "Main 10":
			return fmt.Sprintf("hvc1.2.4.L%d.B0", level)
		}
	case "av1":
		if v.Profile == "Main" {
			return fmt.Sprintf("av01.0.%02dM.%02d", level, max(v.Bits, 8))
		}
	case "vp9":
		switch v.Profile {
		case "Profile 0":
			return "vp09.00.41.08"
		case "Profile 2":
			return "vp09.02.41.10"
		}
	}
	return ""
}

func audioCodec(a probe.Audio) string {
	switch a.Codec {
	case "aac":
		switch a.Profile {
		case "HE-AAC":
			return "mp4a.40.5"
		case "HE-AACv2":
			return "mp4a.40.29"
		}
		return "mp4a.40.2"
	case "ac3":
		return "ac-3"
	case "eac3":
		return "ec-3"
	case "mp3", "flac", "opus", "vorbis":
		return a.Codec
	}
	return "" // DTS, TrueHD, MP2, PCM, WMA
}

func videoName(v probe.Video) string {
	name := map[string]string{
		"h264": "H.264", "hevc": "HEVC (x265)", "av1": "AV1", "vp9": "VP9", "vp8": "VP8",
		"mpeg4": "DivX/Xvid", "msmpeg4v3": "DivX", "msmpeg4v2": "DivX", "mpeg2video": "MPEG-2", "mpeg1video": "MPEG-1",
		"vc1": "VC-1", "wmv3": "WMV", "wmv2": "WMV", "wmv1": "WMV",
	}[v.Codec]
	if name == "" {
		name = strings.ToUpper(v.Codec)
	}
	if d := v.DolbyVision; d != nil && d.Compatible == 0 {
		return name + " in Dolby Vision"
	}
	if v.Bits > 8 {
		name += fmt.Sprintf(" a %d bit", v.Bits)
	}
	return name
}

// AudioName is what the releases call the sound of a track: AC3, DTS…
func AudioName(a probe.Audio) string {
	name := map[string]string{
		"ac3": "AC3", "eac3": "E-AC3", "dts": "DTS", "truehd": "TrueHD", "aac": "AAC", "mp3": "MP3", "mp2": "MP2",
		"flac": "FLAC", "opus": "Opus", "vorbis": "Vorbis", "wmav2": "WMA", "wmapro": "WMA",
	}[a.Codec]
	switch {
	case name != "":
		return name
	case strings.HasPrefix(a.Codec, "pcm_"):
		return "PCM"
	}
	return strings.ToUpper(a.Codec)
}

func containerName(c probe.Container) string {
	name := map[probe.Container]string{
		probe.Matroska: "MKV", probe.MP4: "MP4", probe.AVI: "AVI", probe.MPEGTS: "TS", probe.MPEGPS: "MPG", probe.ASF: "WMV",
	}[c]
	if name == "" {
		return strings.ToUpper(string(c))
	}
	return name
}
