package tools

import (
	"strings"

	"github.com/manuwazhere/eminenza/internal/player/probe"
)

// named pairs what ffmpeg calls something with what people call it.
type named struct{ id, name string }

// The audio of the films that go around, with the names of the releases.
var audioCodecs = []named{
	{"ac3", "AC3"}, {"eac3", "E-AC3"}, {"dts", "DTS"}, {"truehd", "TrueHD"}, {"aac", "AAC"},
	{"mp3", "MP3"}, {"mp2", "MP2"}, {"flac", "FLAC"}, {"opus", "Opus"}, {"vorbis", "Vorbis"},
	{"pcm_s16le", "PCM"}, {"wmav2", "WMA"},
}

// The files the import takes: the demuxer of each one is in probe.Formats.
var containers = []named{
	{"matroska", "MKV"}, {"mov", "MP4"}, {"avi", "AVI"}, {"mpegts", "TS"}, {"mpeg", "MPG"}, {"asf", "WMV"},
}

// Reads reports whether ffmpeg opens files of this kind.
func (a Abilities) Reads(c probe.Container) bool {
	if c == probe.MP4 {
		return a.Demuxers["mov"]
	}
	return a.Demuxers[string(c)]
}

// Segments reports whether ffmpeg can cut a film in the pieces a browser
// takes: HLS with fMP4.
func (a Abilities) Segments() bool { return a.Muxers["hls"] && a.Muxers["mp4"] }

// ToAAC reports whether ffmpeg can turn an audio of this codec into AAC.
func (a Abilities) ToAAC(codec string) bool { return a.Encoders["aac"] && a.Decoders[codec] }

// ToText reports whether ffmpeg can take a subtitle of this codec out of a
// film as text.
func (a Abilities) ToText(codec string) bool {
	switch codec {
	case "subrip", "srt":
		return a.Muxers["srt"]
	case "ass", "ssa":
		return a.Muxers["ass"]
	case "webvtt":
		return a.Muxers["webvtt"]
	case "mov_text", "text":
		return a.Decoders[codec] && a.Encoders["subrip"] && a.Muxers["srt"]
	}
	return false
}

// missing are the sentences for what an ffmpeg cut down to the bone (or
// without the codecs somebody holds a patent on) cannot do.
func (a Abilities) missing() []Note {
	if !a.Segments() {
		return []Note{{Text: "Questo ffmpeg non sa preparare i film per il browser (mancano i formati HLS e MP4): si potranno vedere solo quelli che il browser legge da solo."}}
	}
	var notes []Note
	if l := absent(containers, a.Demuxers); len(l) > 0 {
		notes = append(notes, Note{Text: "Questo ffmpeg non sa leggere i file " + join(l, "e") + ": quei film si potranno vedere solo se il browser li legge da solo."})
	}
	if !a.Encoders["aac"] {
		notes = append(notes, Note{Text: "Manca l'encoder AAC: i film con un audio che il browser non sente (AC3, E-AC3, DTS) non si potranno vedere."})
	} else if l := absent(audioCodecs, a.Decoders); len(l) == 1 {
		notes = append(notes, Note{Text: "Manca il decoder " + l[0] + ": i film che hanno solo audio " + l[0] + " non si potranno vedere."})
	} else if len(l) > 1 {
		notes = append(notes, Note{Text: "Mancano i decoder " + join(l, "e") + ": i film che hanno solo audio " + join(l, "o") + " non si potranno vedere."})
	}
	var subs []string
	for _, s := range []named{{"subrip", "SRT"}, {"ass", "ASS"}, {"mov_text", "dei file MP4"}} {
		if !a.ToText(s.id) {
			subs = append(subs, s.name)
		}
	}
	if len(subs) > 0 {
		notes = append(notes, Note{Text: "I sottotitoli " + join(subs, "e") + " dentro i film non si potranno mostrare: a questo ffmpeg manca quello che serve."})
	}
	return notes
}

func absent(want []named, have map[string]bool) []string {
	var out []string
	for _, n := range want {
		if !have[n.id] {
			out = append(out, n.name)
		}
	}
	return out
}

// join writes "A, B e C".
func join(l []string, and string) string {
	if len(l) < 2 {
		return strings.Join(l, "")
	}
	return strings.Join(l[:len(l)-1], ", ") + " " + and + " " + l[len(l)-1]
}
