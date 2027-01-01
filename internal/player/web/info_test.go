package web

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/player/plan"
	"github.com/manuwazhere/eminenza/internal/player/probe"
)

func written(groups []infoGroup) string {
	var b strings.Builder
	for _, g := range groups {
		b.WriteString("[" + g.Title + "]\n")
		for _, r := range g.Rows {
			b.WriteString(r.Name + ": " + r.Text + "\n")
		}
	}
	return b.String()
}

func TestAbout(t *testing.T) {
	episode := probe.File{Container: probe.Matroska, Size: 3_150_000_000, Duration: time.Hour + 5*time.Minute + 22*time.Second,
		Video: &probe.Video{Codec: "hevc", Profile: "Main 10", Level: 120, Width: 1920, Height: 1080, Bits: 10, FrameRate: 24000.0 / 1001, BitRate: 5_943_210}}
	for _, c := range []struct {
		name string
		file string
		f    probe.File
		want string
	}{
		{"an episode", "Serie.S01E04.1080p.mkv", episode, `[File]
Nome: Serie.S01E04.1080p.mkv
Formato: Matroska · 2,93 GiB · 1:05:22
Bitrate medio: 6,4 Mbit/s
[Video]
Codec: H.265 (HEVC) Main 10, livello 4.0
Risoluzione: 1920 × 1080 · 23,976 fps
Colore: 10 bit · SDR
Bitrate: 5,9 Mbit/s
`},
		{"nothing is known", "x.avi", probe.File{Container: probe.AVI, Video: &probe.Video{Codec: "mpeg4"}}, `[File]
Nome: x.avi
Formato: AVI
[Video]
Codec: MPEG-4 (DivX/Xvid)
Colore: SDR
`},
		{"no video", "x.mkv", probe.File{Container: probe.Matroska}, "[File]\nNome: x.mkv\nFormato: Matroska\n"},
	} {
		if got := written(about(c.file, c.f)); got != c.want {
			t.Errorf("%s:\n%s\nwant\n%s", c.name, got, c.want)
		}
	}
}

func TestLevelText(t *testing.T) {
	for _, c := range []struct {
		codec string
		level int
		want  string
	}{
		{"h264", 41, "4.1"}, {"h264", 40, "4.0"}, {"h264", 9, "1b"}, {"hevc", 120, "4.0"}, {"hevc", 153, "5.1"},
		{"av1", 8, "4.0"}, {"av1", 13, "5.1"}, {"av1", 31, ""}, {"mpeg2video", 8, ""}, {"h264", 0, ""},
	} {
		if got := levelText(probe.Video{Codec: c.codec, Level: c.level}); got != c.want {
			t.Errorf("%s %d: %q, want %q", c.codec, c.level, got, c.want)
		}
	}
}

func TestColorText(t *testing.T) {
	for _, c := range []struct {
		v    probe.Video
		want string
	}{
		{probe.Video{Bits: 8}, "8 bit · SDR"},
		{probe.Video{Bits: 10, HDR: probe.HDR10}, "10 bit · HDR10"},
		{probe.Video{Bits: 10, HDR: probe.HLG}, "10 bit · HDR (HLG)"},
		{probe.Video{Bits: 10, HDR: probe.HDR10, DolbyVision: &probe.DolbyVision{Profile: 8, Compatible: 1}}, "10 bit · HDR10 · Dolby Vision (profilo 8)"},
		{probe.Video{Bits: 10, DolbyVision: &probe.DolbyVision{Profile: 5}}, "10 bit · Dolby Vision (profilo 5)"},
	} {
		if got := join(colorText(c.v)...); got != c.want {
			t.Errorf("%+v: %q, want %q", c.v, got, c.want)
		}
	}
}

func TestTheDetailsOfTheTracks(t *testing.T) {
	it := probe.Track{Codec: "aac", Language: "it", LanguageFrom: probe.FromTag}
	f := probe.File{Size: 1_000_000, Duration: 10 * time.Second} // 800 kbit/s
	for want, a := range map[string]probe.Audio{
		"Italiano · AAC 5.1 · 48 kHz · 640 kbit/s": {Track: it, Channels: 6, SampleRate: 48000, BitRate: 640000},
		"Italiano · AAC stereo · 44,1 kHz":         {Track: it, Channels: 2, SampleRate: 44100},
		"Italiano · AAC mono · 48 kHz":             {Track: it, Channels: 1, SampleRate: 48000, BitRate: 1_500_000}, // more than the whole file
		"Italiano · AAC":                           {Track: it},
	} {
		if got := audioDetail(f, a); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
	if got := subtitleDetail("it", true, false); got != "Italiano, solo le parti in altre lingue" {
		t.Errorf("forced: %q", got)
	}
	if got := subtitleDetail("en", false, true); got != "Inglese, per non udenti" {
		t.Errorf("for the deaf: %q", got)
	}
	for _, m := range []plan.Mode{plan.Direct, plan.Remux, plan.Audio} {
		if how(m) == "" {
			t.Errorf("%s: no words", m)
		}
	}
}

func TestRateText(t *testing.T) {
	for n, want := range map[int64]string{0: "", 400: "1 kbit/s", 64333: "64 kbit/s", 999_499: "999 kbit/s", 999_500: "1 Mbit/s", 6_300_000: "6,3 Mbit/s", 25_040_000: "25 Mbit/s"} {
		if got := rateText(n); got != want {
			t.Errorf("%d: %q, want %q", n, got, want)
		}
	}
}

// What the page gets, and never the folder.
func TestTheInformationOfAPage(t *testing.T) {
	s := serve(t)
	f, o, _ := s.open(t, "mp4")
	if text := written(f.Info); !strings.Contains(text, "Nome: film.mp4\n") || !strings.Contains(text, "320 × 180 · 25 fps") {
		t.Errorf("the file: %s", text)
	}
	if f.Audio[0].Detail == "" || f.Subtitles[0].Detail != "Italiano" || o.How == "" {
		t.Errorf("the tracks: %+v %+v, how: %q", f.Audio, f.Subtitles, o.How)
	}
	var raw json.RawMessage
	s.post(t, "film", url.Values{"ref": {"mp4"}}, &raw)
	if strings.Contains(string(raw), s.dir) {
		t.Errorf("a folder in %s", raw)
	}
}
