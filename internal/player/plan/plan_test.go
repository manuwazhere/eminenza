package plan

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/player/probe"
	"github.com/manuwazhere/eminenza/internal/player/tools"
)

// load takes the real answers of ffprobe that the probe keeps.
func load(t *testing.T, name string) probe.File {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "probe", "testdata", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	f, err := probe.Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// answers makes a browser that says yes to every question with none of the
// words of no in it.
func answers(f probe.File, no ...string) Browser {
	b := Browser{Files: map[string]bool{}, Pieces: map[string]bool{}, HLS: true}
	yes := func(t string) bool {
		return !slices.ContainsFunc(no, func(w string) bool { return strings.Contains(t, w) })
	}
	q := Ask(f)
	for _, t := range q.Files {
		b.Files[t] = yes(t)
	}
	for _, t := range q.Pieces {
		b.Pieces[t] = yes(t)
	}
	return b
}

// chrome is what Chrome 159 answered on 23 December 2026 on Linux; safari is a
// guess (no MKV, but AC3 and HEVC) until it is tried on the Mac.
func chrome(f probe.File) Browser {
	return answers(f, "ac-3", "ec-3", "hvc1", "dvh1", `audio/mp4; codecs="mp3"`)
}
func safari(f probe.File) Browser { return answers(f, "matroska", "dvh1") }

func whole() tools.Abilities {
	set := func(names string) map[string]bool {
		m := map[string]bool{}
		for _, n := range strings.Fields(names) {
			m[n] = true
		}
		return m
	}
	return tools.Abilities{
		Decoders: set("ac3 eac3 dts truehd aac mp3 mp2 flac opus vorbis"),
		Encoders: set("aac"),
		Demuxers: set("matroska mov avi mpegts mpeg asf"),
		Muxers:   set("hls mp4"),
	}
}

func film(c probe.Container, v probe.Video, audio ...string) probe.File {
	f := probe.File{Container: c, Video: &v}
	for i, codec := range audio {
		f.Audio = append(f.Audio, probe.Audio{Track: probe.Track{Index: i + 1, Codec: codec}, Channels: 2, Layout: "stereo"})
	}
	return f
}

var (
	x264  = probe.Video{Codec: "h264", Profile: "High", Level: 41, Bits: 8}
	x265  = probe.Video{Codec: "hevc", Profile: "Main 10", Level: 153, Bits: 10}
	hvc1  = probe.Video{Codec: "hevc", Profile: "Main 10", Level: 153, Bits: 10, Tag: "hvc1"}
	hev1  = probe.Video{Codec: "hevc", Profile: "Main 10", Level: 153, Bits: 10, Tag: "hev1"}
	divx  = probe.Video{Codec: "mpeg4", Profile: "Advanced Simple Profile", Bits: 8}
	dolby = probe.Video{Codec: "hevc", Profile: "Main 10", Level: 153, Bits: 10, DolbyVision: &probe.DolbyVision{Profile: 5}}
	dv8   = probe.Video{Codec: "hevc", Profile: "Main 10", Level: 153, Bits: 10, DolbyVision: &probe.DolbyVision{Profile: 8, Compatible: 1}}
)

func TestDecide(t *testing.T) {
	noDTS, noHLS, noAVI := whole(), whole(), whole()
	delete(noDTS.Decoders, "dts")
	delete(noHLS.Muxers, "hls")
	delete(noAVI.Demuxers, "avi")
	for _, c := range []struct {
		name    string
		file    probe.File
		browser func(probe.File) Browser
		can     tools.Abilities
		mode    Mode
		reason  string // a piece of it
	}{
		{"MKV H.264 and AC3, Chrome", film(probe.Matroska, x264, "ac3"), chrome, whole(), Audio, "non sente l'audio AC3: si converte in AAC"},
		{"MKV H.264 and AC3, Safari", film(probe.Matroska, x264, "ac3"), safari, whole(), Remux, "non legge questo file MKV"},
		{"MKV H.264 and E-AC3, Chrome", film(probe.Matroska, x264, "eac3"), chrome, whole(), Audio, "E-AC3"},
		{"MKV H.264 and AAC, Chrome", film(probe.Matroska, x264, "aac"), chrome, whole(), Direct, "così com'è"},
		{"MKV H.264 and AAC, Safari", film(probe.Matroska, x264, "aac"), safari, whole(), Remux, "cambia solo il contenitore"},
		{"MKV with two AAC, Chrome", film(probe.Matroska, x264, "aac", "aac"), chrome, whole(), Remux, "più tracce audio"},
		{"MP4 ready", film(probe.MP4, x264, "aac"), chrome, whole(), Direct, "così com'è"},
		{"MP4 ready, no ffmpeg at all", film(probe.MP4, x264, "aac"), chrome, tools.Abilities{}, Direct, ""},
		{"MP4 without audio", film(probe.MP4, x264), chrome, whole(), Direct, ""},
		{"MKV without audio, Safari", film(probe.Matroska, x264), safari, whole(), Remux, ""},
		{"MP4 with MP3, only as a file", film(probe.MP4, x264, "mp3", "mp3"), chrome, whole(), Audio, "MP3"},
		{"DTS, Safari", film(probe.Matroska, x264, "dts"), safari, whole(), Audio, "DTS"},
		{"DTS that ffmpeg cannot read", film(probe.Matroska, x264, "dts"), chrome, noDTS, No, "non sa convertirlo"},
		{"HEVC 10 bit, Chrome without it", film(probe.Matroska, x265, "ac3"), chrome, whole(), Convert, "video HEVC (x265) a 10 bit: andrebbe convertito"},
		{"HEVC 10 bit, Safari", film(probe.Matroska, x265, "eac3"), safari, whole(), Remux, ""},
		{"HEVC in MP4, hvc1, Safari", film(probe.MP4, hvc1, "eac3"), safari, whole(), Direct, ""},
		{"HEVC in MP4, hev1, Safari", film(probe.MP4, hev1, "eac3"), safari, whole(), Remux, ""},
		{"Dolby Vision 5, Safari without it", film(probe.Matroska, dolby, "eac3"), safari, whole(), Convert, "HEVC (x265) in Dolby Vision"},
		{"Dolby Vision 8 is HDR10 too", film(probe.Matroska, dv8, "eac3"), safari, whole(), Remux, ""},
		{"DivX", film(probe.AVI, divx, "mp3"), safari, whole(), Convert, "video DivX/Xvid"},
		{"H.264 in AVI", film(probe.AVI, x264, "mp3"), safari, whole(), Remux, "file AVI"},
		{"an AVI that ffmpeg cannot read", film(probe.AVI, x264, "mp3"), safari, noAVI, No, "non sa leggere i file AVI"},
		{"an ffmpeg without HLS", film(probe.Matroska, x264, "ac3"), chrome, noHLS, No, "pagina Stato"},
		{"a browser without HLS", film(probe.Matroska, x264, "ac3"), func(f probe.File) Browser { b := chrome(f); b.HLS = false; return b }, whole(), No, "HLS"},
		{"a browser that said nothing", film(probe.MP4, x264, "aac"), func(probe.File) Browser { return Browser{} }, whole(), Convert, ""},
		{"no video", probe.File{Container: probe.MP4}, chrome, whole(), No, "non c'è un video"},

		{"real: MKV H.264, AC3 ita and eng", load(t, "mkv_h264_ac3"), chrome, whole(), Audio, "AC3"},
		{"real: MP4", load(t, "mp4_h264_aac"), chrome, whole(), Direct, ""},
		{"real: HEVC HDR10, E-AC3, DTS, TrueHD", load(t, "mkv_hevc_hdr10"), safari, whole(), Remux, ""},
		{"real: AVI", load(t, "avi_divx"), chrome, whole(), Convert, "DivX/Xvid"},
		{"real: TS of the TV", load(t, "ts_interlaced"), chrome, whole(), Audio, "MP2"},
		{"real: VOB", load(t, "vob_mpeg2"), chrome, whole(), Convert, "MPEG-2"},
	} {
		p := Decide(c.file, c.browser(c.file), c.can, PickAudio(c.file, "it"))
		if p.Mode != c.mode || !strings.Contains(p.Reason, c.reason) || p.Reason == "" {
			t.Errorf("%s: %s, %q; want %s, %q", c.name, p.Mode, p.Reason, c.mode, c.reason)
		}
		if want := p.Mode != Direct && p.Playable() && c.file.Video.Codec == "hevc"; (p.VideoTag == "hvc1") != want {
			t.Errorf("%s: tag %q", c.name, p.VideoTag)
		}
		if len(c.file.Audio) == 0 && p.Audio != -1 {
			t.Errorf("%s: audio %d", c.name, p.Audio)
		}
	}
}

// The layouts were tried in Chrome 159: the ones refused here break the
// whole film ("stream parsing failed"), not only its sound.
func TestTheLayoutOfTheAudio(t *testing.T) {
	for _, c := range []struct {
		codec    string
		channels int
		layout   string
		mode     Mode
		want     string
	}{
		{"ac3", 6, "5.1(side)", Audio, "5.1"},
		{"ac3", 2, "stereo", Audio, "stereo"},
		{"ac3", 1, "mono", Audio, "mono"},
		{"dts", 7, "6.1", Audio, "5.1"},
		{"truehd", 8, "7.1", Audio, "5.1"},
		{"aac", 6, "5.1", Remux, ""},
		{"aac", 6, "", Audio, "5.1"}, // what ffprobe says of the AAC that ffmpeg makes from an AC3
		{"aac", 6, "5.1(side)", Audio, "5.1"},
		{"flac", 6, "5.1(side)", Remux, ""},
	} {
		f := film(probe.MPEGTS, x264, c.codec)
		f.Audio[0].Channels, f.Audio[0].Layout = c.channels, c.layout
		p := Decide(f, chrome(f), whole(), 1)
		if p.Mode != c.mode || p.Layout != c.want {
			t.Errorf("%s %d %q: %s %q (%s)", c.codec, c.channels, c.layout, p.Mode, p.Layout, p.Reason)
		}
	}
}

func TestATrackThatIsNotThere(t *testing.T) {
	f := film(probe.MP4, x264, "aac")
	if p := Decide(f, chrome(f), whole(), 7); p.Mode != No {
		t.Errorf("got %+v", p)
	}
}

func TestPickAudio(t *testing.T) {
	track := func(i int, lang string, more ...string) probe.Audio {
		return probe.Audio{Track: probe.Track{Index: i, Language: lang, Default: slices.Contains(more, "default")},
			Commentary: slices.Contains(more, "commentary"), Described: slices.Contains(more, "described")}
	}
	for _, c := range []struct {
		name  string
		audio []probe.Audio
		want  int
	}{
		{"none", nil, -1},
		{"Italian after a default English", []probe.Audio{track(1, "en", "default"), track(2, "it")}, 2},
		{"the default Italian of two", []probe.Audio{track(1, "it"), track(2, "it", "default")}, 2},
		{"not the commentary", []probe.Audio{track(1, "it", "commentary", "default"), track(2, "it")}, 2},
		{"a commentary is not the Italian audio", []probe.Audio{track(1, "it", "commentary"), track(2, "en")}, 2},
		{"no Italian: the default", []probe.Audio{track(1, "fr"), track(2, "en", "default")}, 2},
		{"no Italian, no default: the first", []probe.Audio{track(1, "", "described"), track(2, "fr"), track(3, "en")}, 2},
		{"only a commentary", []probe.Audio{track(4, "en", "commentary")}, 4},
	} {
		if got := PickAudio(probe.File{Audio: c.audio}, "it"); got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
	}
}

func TestAsk(t *testing.T) {
	got := Ask(load(t, "mkv_h264_ac3"))
	if want := []string{`video/x-matroska; codecs="avc1.42E028, ac-3"`}; !slices.Equal(got.Files, want) {
		t.Errorf("files %q, want %q", got.Files, want)
	}
	if want := []string{`video/mp4; codecs="avc1.42E028"`, `audio/mp4; codecs="ac-3"`}; !slices.Equal(got.Pieces, want) {
		t.Errorf("pieces %q, want %q", got.Pieces, want)
	}
	if q := Ask(load(t, "avi_divx")); q.Files != nil || !slices.Equal(q.Pieces, []string{`audio/mp4; codecs="mp3"`}) {
		t.Errorf("an AVI: %q", q)
	}
	for _, c := range []struct {
		v    probe.Video
		want string
	}{
		{x264, "avc1.640029"},
		{probe.Video{Codec: "h264", Profile: "High 10", Level: 51}, "avc1.6E0033"},
		{probe.Video{Codec: "h264", Profile: "Main"}, "avc1.4D4029"},
		{x265, "hvc1.2.4.L153.B0"},
		{dv8, "hvc1.2.4.L153.B0"},
		{dolby, "dvh1.05.06"},
		{probe.Video{Codec: "hevc", Profile: "Rext", Level: 120}, ""},
		{probe.Video{Codec: "av1", Profile: "Main", Level: 8, Bits: 10}, "av01.0.08M.10"},
		{probe.Video{Codec: "vp9", Profile: "Profile 0"}, "vp09.00.41.08"},
		{divx, ""},
	} {
		if got := videoCodec(c.v); got != c.want {
			t.Errorf("%s %s: %q, want %q", c.v.Codec, c.v.Profile, got, c.want)
		}
	}
}
