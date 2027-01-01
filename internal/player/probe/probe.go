// Package probe says what is inside a video file: container, duration, video,
// audio tracks and subtitles, as ffprobe reads them. It knows nothing about
// the player: the import can ask it whether the Italian audio is really there
// and how long the film is.
//
// Parse is pure and works on the JSON of ffprobe; Prober.File runs ffprobe.
package probe

import "time"

// File is what ffprobe says of a file.
type File struct {
	Container Container
	// Duration is the one the file declares, 0 when it declares none. A file
	// cut short (a download that never ended) still declares the whole one.
	Duration  time.Duration
	Size      int64
	Video     *Video // nil without one; cover pictures do not count
	Audio     []Audio
	Subtitles []Subtitle
	Chapters  []Chapter
}

// Container is the kind of file, read from its content, never from its name.
type Container string

const (
	Matroska Container = "matroska" // MKV and WebM: ffprobe does not tell them apart
	MP4      Container = "mp4"      // MP4, M4V, MOV
	AVI      Container = "avi"
	MPEGTS   Container = "mpegts" // TS, M2TS
	MPEGPS   Container = "mpeg"   // MPG, VOB
	ASF      Container = "asf"    // WMV
)

// Video is the picture of the film.
type Video struct {
	Index       int    // of the stream in the file: what ffmpeg wants in -map 0:N
	Codec       string // as ffprobe names it: h264, hevc, av1, mpeg4, mpeg2video…
	Profile     string // "High", "Main 10"…; "" unknown
	Level       int    // as the codec writes it (H.264 41 = 4.1, HEVC 153 = 5.1); 0 unknown
	Tag         string // codec tag of the container (hvc1, hev1, XVID…); "" none
	Width       int
	Height      int
	PixelFormat string // yuv420p, yuv420p10le…
	Bits        int    // per sample; 0 unknown
	FrameRate   float64
	Interlaced  bool
	HDR         HDR
	DolbyVision *DolbyVision // nil without it
	BitRate     int64        // per second, as the file declares it; 0 unknown
}

// HDR is the transfer curve of the picture.
type HDR string

const (
	SDR   HDR = ""
	HDR10 HDR = "hdr10" // PQ; HDR10+ is told only by the frames, so it is not told apart
	HLG   HDR = "hlg"
)

// DolbyVision is the configuration of a Dolby Vision stream.
type DolbyVision struct {
	Profile int
	// Compatible is what a player without Dolby Vision sees: 0 nothing good
	// (profile 5: wrong colors), 1 HDR10, 2 SDR, 4 HLG, 6 HDR10 of a Blu-ray.
	Compatible int
}

// Track is what audio and subtitles have in common.
type Track struct {
	Index        int    // of the stream in the file: what ffmpeg wants in -map 0:N
	Codec        string // as ffprobe names it
	Language     string // ISO 639-1 ("it"), or the code of the file when it has no short one; "" unknown
	LanguageFrom LanguageSource
	Title        string
	Default      bool
}

// Audio is an audio track.
type Audio struct {
	Track
	Profile    string // "LC", "DTS-HD MA"…; "" unknown
	Channels   int
	Layout     string // "stereo", "5.1(side)"…
	SampleRate int
	BitRate    int64 // per second, as the file declares it; 0 unknown
	Commentary bool  // someone talks over the film
	Described  bool  // audio description for the blind
}

// Subtitle is a subtitle track.
type Subtitle struct {
	Track
	Forced          bool // only the lines in a foreign language
	HearingImpaired bool
}

// Text reports whether the subtitle is made of text. The others (PGS of the
// Blu-rays, VobSub of the DVDs) are pictures.
func (s Subtitle) Text() bool {
	switch s.Codec {
	case "subrip", "srt", "ass", "ssa", "webvtt", "mov_text", "text":
		return true
	}
	return false
}

// Chapter is a chapter of the film.
type Chapter struct {
	Start, End time.Duration
	Title      string
}

// Answer is a yes, a no, or a file that does not say.
type Answer int

const (
	Unsure Answer = iota
	Yes
	No
)

func (a Answer) String() string {
	switch a {
	case Yes:
		return "yes"
	case No:
		return "no"
	}
	return "unsure"
}

// Speaks reports whether the film can be heard in lang (ISO 639-1). A
// commentary or an audio description is not the film. Unsure when no track is
// in lang but one of them does not say its language, or may not say it
// (FromDefault): many old files have no language at all.
func (f File) Speaks(lang string) Answer {
	answer := No
	for _, a := range f.Audio {
		switch {
		case a.Commentary || a.Described:
		case a.LanguageFrom == FromNothing || a.LanguageFrom == FromDefault && a.Language != lang:
			answer = Unsure
		case a.Language == lang:
			return Yes
		}
	}
	return answer
}
