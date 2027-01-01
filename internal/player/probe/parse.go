package probe

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// output is the part we read of the JSON of ffprobe -show_streams
// -show_format -show_chapters. ffprobe writes most numbers as strings, and
// leaves out what it does not know.
type output struct {
	Streams  []stream `json:"streams"`
	Chapters []struct {
		Start string `json:"start_time"`
		End   string `json:"end_time"`
		Tags  tags   `json:"tags"`
	} `json:"chapters"`
	Format struct {
		Name     string `json:"format_name"`
		Duration string `json:"duration"`
		Size     string `json:"size"`
	} `json:"format"`
}

type stream struct {
	Index       int            `json:"index"`
	Type        string         `json:"codec_type"`
	Codec       string         `json:"codec_name"`
	Profile     string         `json:"profile"`
	Level       int            `json:"level"`
	Tag         string         `json:"codec_tag_string"`
	Width       int            `json:"width"`
	Height      int            `json:"height"`
	PixelFormat string         `json:"pix_fmt"`
	RawBits     string         `json:"bits_per_raw_sample"`
	FrameRate   string         `json:"avg_frame_rate"`
	FieldOrder  string         `json:"field_order"`
	Transfer    string         `json:"color_transfer"`
	Channels    int            `json:"channels"`
	Layout      string         `json:"channel_layout"`
	SampleRate  string         `json:"sample_rate"`
	BitRate     string         `json:"bit_rate"`
	Duration    string         `json:"duration"`
	Disposition map[string]int `json:"disposition"`
	Tags        tags           `json:"tags"`
	SideData    []sideData     `json:"side_data_list"`
}

type sideData struct {
	Type       string `json:"side_data_type"`
	Profile    int    `json:"dv_profile"`
	Compatible int    `json:"dv_bl_signal_compatibility_id"`
}

type tags map[string]string

// get finds a tag whatever the case of its name.
func (t tags) get(name string) string {
	if v, ok := t[name]; ok {
		return v
	}
	for k, v := range t {
		if strings.EqualFold(k, name) {
			return v
		}
	}
	return ""
}

// Parse reads the JSON of ffprobe.
func Parse(data []byte) (File, error) {
	var out output
	if err := json.Unmarshal(data, &out); err != nil {
		return File{}, fmt.Errorf("read the answer of ffprobe: %w", err)
	}
	f := File{
		Container: container(out.Format.Name),
		Duration:  seconds(out.Format.Duration),
	}
	f.Size, _ = strconv.ParseInt(out.Format.Size, 10, 64)
	longest := time.Duration(0)
	doubtful := f.Container == Matroska && allEnglish(out.Streams)
	for _, s := range out.Streams {
		switch s.Type {
		case "video":
			if f.Video != nil || s.Disposition["attached_pic"] == 1 {
				continue
			}
			f.Video = video(s)
		case "audio":
			f.Audio = append(f.Audio, audio(s, doubtful))
		case "subtitle":
			f.Subtitles = append(f.Subtitles, subtitle(s, doubtful))
			continue // may end long before or after the film
		default:
			continue
		}
		longest = max(longest, seconds(s.Duration), clock(s.Tags.get("DURATION")))
	}
	if f.Duration == 0 {
		f.Duration = longest
	}
	for _, c := range out.Chapters {
		f.Chapters = append(f.Chapters, Chapter{Start: seconds(c.Start), End: seconds(c.End), Title: c.Tags.get("title")})
	}
	return f, nil
}

// allEnglish reports whether the video and every audio track say "eng": in a
// Matroska file that is also what a program that writes no language at all
// leaves behind. One track that says something else, or an explicit "und"
// (for ffprobe, no language), means the program does write them, and then an
// "eng" is a real one. The subtitles do not count.
func allEnglish(streams []stream) bool {
	for _, s := range streams {
		if (s.Type == "video" && s.Disposition["attached_pic"] == 0 || s.Type == "audio") && tagLanguage(s.Tags.get("language")) != "en" {
			return false
		}
	}
	return true
}

func container(name string) Container {
	first, _, _ := strings.Cut(name, ",")
	if first == "mov" {
		return MP4
	}
	return Container(first)
}

func video(s stream) *Video {
	v := &Video{
		Index:       s.Index,
		Codec:       s.Codec,
		Profile:     known(s.Profile),
		Level:       max(s.Level, 0), // -99 is unknown
		Tag:         codecTag(s.Tag),
		Width:       s.Width,
		Height:      s.Height,
		PixelFormat: s.PixelFormat,
		Bits:        bits(s.PixelFormat, s.RawBits),
		FrameRate:   ratio(s.FrameRate),
		BitRate:     bitRate(s),
	}
	switch s.FieldOrder {
	case "tt", "bb", "tb", "bt":
		v.Interlaced = true
	}
	switch s.Transfer {
	case "smpte2084":
		v.HDR = HDR10
	case "arib-std-b67":
		v.HDR = HLG
	}
	for _, d := range s.SideData {
		if d.Type == "DOVI configuration record" {
			v.DolbyVision = &DolbyVision{Profile: d.Profile, Compatible: d.Compatible}
		}
	}
	return v
}

func track(s stream, doubtful bool) Track {
	t := Track{
		Index:   s.Index,
		Codec:   s.Codec,
		Title:   strings.TrimSpace(s.Tags.get("title")),
		Default: s.Disposition["default"] == 1,
	}
	t.Language, t.LanguageFrom = language(s.Tags.get("language"), t.Title, doubtful)
	return t
}

func audio(s stream, doubtful bool) Audio {
	a := Audio{
		Track:    track(s, doubtful),
		Profile:  known(s.Profile),
		Channels: s.Channels,
		Layout:   known(s.Layout),
		BitRate:  bitRate(s),
	}
	a.SampleRate, _ = strconv.Atoi(s.SampleRate)
	a.Commentary = s.Disposition["comment"] == 1 || isCommentary(a.Title)
	a.Described = s.Disposition["visual_impaired"] == 1 || s.Disposition["descriptions"] == 1 || isDescribed(a.Title)
	return a
}

func subtitle(s stream, doubtful bool) Subtitle {
	sub := Subtitle{Track: track(s, doubtful)}
	sub.Forced = s.Disposition["forced"] == 1 || isForced(sub.Title)
	sub.HearingImpaired = s.Disposition["hearing_impaired"] == 1
	return sub
}

// bitRate is what ffprobe says, or the tag of the statistics that mkvmerge
// writes: "BPS", or "BPS-eng" in the older versions.
func bitRate(s stream) int64 {
	for _, text := range []string{s.BitRate, s.Tags.get("BPS"), s.Tags.get("BPS-eng")} {
		if n, err := strconv.ParseInt(text, 10, 64); err == nil && n > 0 {
			return n
		}
	}
	return 0
}

func known(s string) string {
	if s == "unknown" {
		return ""
	}
	return s
}

// codecTag drops the tag of the containers that have none, "[0][0][0][0]",
// and the numeric ones of the transport streams ("[27][0][0][0]").
func codecTag(s string) string {
	if strings.HasPrefix(s, "[") {
		return ""
	}
	return s
}

var pixelBits = regexp.MustCompile(`(\d\d)(?:le|be)$`)

// bits reads the bits per sample from the pixel format, which ffprobe always
// knows for a video it can read; bits_per_raw_sample is often missing.
func bits(pixelFormat, raw string) int {
	if m := pixelBits.FindStringSubmatch(pixelFormat); m != nil {
		n, _ := strconv.Atoi(m[1])
		return n
	}
	if pixelFormat != "" {
		return 8
	}
	n, _ := strconv.Atoi(raw)
	return n
}

// ratio reads "24000/1001"; 0 for "0/0".
func ratio(s string) float64 {
	a, b, _ := strings.Cut(s, "/")
	n, err1 := strconv.ParseFloat(a, 64)
	d, err2 := strconv.ParseFloat(b, 64)
	if err1 != nil || err2 != nil || d == 0 {
		return 0
	}
	return n / d
}

// seconds reads "10.010000"; 0 for anything that is not a sensible duration.
func seconds(s string) time.Duration {
	n, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0
	}
	return duration(n)
}

func duration(sec float64) time.Duration {
	if math.IsNaN(sec) || sec <= 0 || sec > 1e7 { // about 115 days: a broken header
		return 0
	}
	return time.Duration(math.Round(sec*1e6)) * time.Microsecond
}

// clock reads the "00:00:10.010000000" that Matroska writes for each track.
func clock(s string) time.Duration {
	p := strings.Split(s, ":")
	if len(p) != 3 {
		return 0
	}
	total := 0.0
	for _, x := range p {
		n, err := strconv.ParseFloat(x, 64)
		if err != nil {
			return 0
		}
		total = total*60 + n
	}
	return duration(total)
}
