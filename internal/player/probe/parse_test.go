package probe

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

// The files of testdata are what ffprobe 6.1.1 said of videos made with
// ffmpeg, not written by hand.
func load(t *testing.T, name string) File {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	f, err := Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestParseAFilmWithEverything(t *testing.T) {
	got := load(t, "mkv_h264_ac3")
	want := File{
		Container: Matroska,
		Duration:  10010 * time.Millisecond,
		Size:      17028915,
		Video: &Video{Codec: "h264", Profile: "Constrained Baseline", Level: 40, Width: 1920, Height: 1080,
			PixelFormat: "yuv420p", Bits: 8, FrameRate: 24000.0 / 1001},
		Audio: []Audio{
			{Track: Track{Index: 1, Codec: "ac3", Language: "it", LanguageFrom: FromTag, Title: "AC3 5.1", Default: true},
				Channels: 6, Layout: "5.1(side)", SampleRate: 44100, BitRate: 448000},
			{Track: Track{Index: 2, Codec: "ac3", Language: "en", LanguageFrom: FromTag},
				Channels: 2, Layout: "stereo", SampleRate: 44100, BitRate: 192000},
		},
		Subtitles: []Subtitle{
			{Track: Track{Index: 3, Codec: "subrip", Language: "it", LanguageFrom: FromTag, Title: "Forced", Default: true}, Forced: true},
			{Track: Track{Index: 4, Codec: "subrip", Language: "it", LanguageFrom: FromTag}},
		},
		Chapters: []Chapter{{0, 4 * time.Second, "Inizio"}, {4 * time.Second, 10 * time.Second, "Fine"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nvideo %+v\nwant %+v\nvideo %+v", got, got.Video, want, want.Video)
	}
}

func TestParseTheOtherContainers(t *testing.T) {
	for _, c := range []struct {
		name      string
		container Container
		codec     string
		tag       string
		bits      int
		hdr       HDR
		laced     bool
		duration  time.Duration
		audio     []string
	}{
		{"mkv_hevc_hdr10", Matroska, "hevc", "", 10, HDR10, false, 2 * time.Second, []string{"eac3", "dts", "truehd"}},
		{"mp4_h264_aac", MP4, "h264", "avc1", 8, SDR, false, 10010 * time.Millisecond, []string{"aac"}},
		{"avi_divx", AVI, "mpeg4", "DIVX", 8, SDR, false, 5041633 * time.Microsecond, []string{"mp3"}},
		{"ts_interlaced", MPEGTS, "h264", "", 8, SDR, true, 3010911 * time.Microsecond, []string{"mp2"}},
		{"vob_mpeg2", MPEGPS, "mpeg2video", "", 8, SDR, false, 3005800 * time.Microsecond, []string{"ac3"}},
	} {
		f := load(t, c.name)
		v := f.Video
		if v == nil {
			t.Errorf("%s: no video", c.name)
			continue
		}
		if f.Container != c.container || v.Codec != c.codec || v.Tag != c.tag || v.Bits != c.bits || v.HDR != c.hdr || v.Interlaced != c.laced || f.Duration != c.duration {
			t.Errorf("%s: got %s %v %+v", c.name, f.Container, f.Duration, *v)
		}
		var audio []string
		for _, a := range f.Audio {
			audio = append(audio, a.Codec)
		}
		if !reflect.DeepEqual(audio, c.audio) {
			t.Errorf("%s: audio %v, want %v", c.name, audio, c.audio)
		}
	}
}

// Written by hand after the names in the source of ffprobe: ffmpeg cannot
// make a Dolby Vision file. To be replaced with a real answer when there is
// one.
func TestParseDolbyVision(t *testing.T) {
	f, err := Parse([]byte(`{"streams":[{"index":0,"codec_name":"hevc","codec_type":"video","codec_tag_string":"dvh1","pix_fmt":"yuv420p10le",
		"side_data_list":[{"side_data_type":"DOVI configuration record","dv_version_major":1,"dv_version_minor":0,"dv_profile":5,"dv_level":6,
		"rpu_present_flag":1,"el_present_flag":0,"bl_present_flag":1,"dv_bl_signal_compatibility_id":0}]}],"format":{"format_name":"mov,mp4,m4a,3gp,3g2,mj2"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if d := f.Video.DolbyVision; d == nil || *d != (DolbyVision{Profile: 5}) || f.Video.HDR != SDR {
		t.Errorf("got %+v, %+v", f.Video, d)
	}
}

func TestDurationOfTheTracksWhenTheFileHasNone(t *testing.T) {
	for name, js := range map[string]string{
		"stream":   `{"streams":[{"codec_type":"video","duration":"60.5"},{"codec_type":"subtitle","duration":"99"}],"format":{}}`,
		"matroska": `{"streams":[{"codec_type":"audio","tags":{"DURATION":"00:01:00.500000000"}}],"format":{"duration":"N/A"}}`,
	} {
		f, err := Parse([]byte(js))
		if err != nil || f.Duration != 60500*time.Millisecond {
			t.Errorf("%s: got %v, %v", name, f.Duration, err)
		}
	}
	for _, s := range []string{"", "N/A", "NaN", "-3", "+Inf", "9e99"} {
		if d := seconds(s); d != 0 {
			t.Errorf("seconds(%q) = %v", s, d)
		}
	}
}

func TestParseRefusesWhatIsNotJSON(t *testing.T) {
	if _, err := Parse([]byte(`{"streams": [`)); err == nil {
		t.Error("no error")
	}
	if f, err := Parse([]byte(`{}`)); err != nil || f.Video != nil || f.Audio != nil {
		t.Errorf("empty answer: %+v, %v", f, err)
	}
}

func TestBitRate(t *testing.T) {
	for _, c := range []struct {
		name string
		s    stream
		want int64
	}{
		{"ffprobe", stream{BitRate: "448000", Tags: tags{"BPS": "1"}}, 448000},
		{"mkvmerge", stream{Tags: tags{"BPS": "5943210"}}, 5943210},
		{"an older mkvmerge", stream{BitRate: "N/A", Tags: tags{"BPS-eng": "640000"}}, 640000},
		{"nothing", stream{}, 0},
		{"nonsense", stream{BitRate: "-5", Tags: tags{"BPS": "x"}}, 0},
	} {
		if got := bitRate(c.s); got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
	}
	f, err := Parse([]byte(`{"streams":[{"codec_type":"video","tags":{"BPS":"5943210"}},{"codec_type":"audio","tags":{"BPS":"640000"}}],"format":{}}`))
	if err != nil || f.Video.BitRate != 5943210 || f.Audio[0].BitRate != 640000 {
		t.Errorf("got %+v, %v", f, err)
	}
}

func TestBits(t *testing.T) {
	for _, c := range []struct {
		format, raw string
		want        int
	}{
		{"yuv420p", "8", 8}, {"yuv420p10le", "", 10}, {"p010le", "", 10}, {"yuv444p12be", "", 12},
		{"nv12", "", 8}, {"", "10", 10}, {"", "", 0},
	} {
		if got := bits(c.format, c.raw); got != c.want {
			t.Errorf("bits(%q, %q) = %d, want %d", c.format, c.raw, got, c.want)
		}
	}
}
