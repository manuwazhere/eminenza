package scoring

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/manuwazhere/eminenza/internal/release"
)

func profileOf(t *testing.T, sizes string) *Profile {
	t.Helper()
	file := ""
	if sizes != "" {
		b, err := os.ReadFile("default_profile.json")
		if err != nil {
			t.Fatal(err)
		}
		file = filepath.Join(t.TempDir(), "p.json")
		if err := os.WriteFile(file, replaceSizes(t, b, sizes), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	p, err := Load(file, 1)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

// MAX_BITRATE moves the limits of the profile together: 1080p in H.264 is the
// value, the rest in proportion; the profile itself does not change.
func TestWithMaxBitrate(t *testing.T) {
	t.Parallel()
	p := profileOf(t, "")
	if got := p.MaxBitrate(); !near(got, 12) {
		t.Errorf("the profile is %v Mbit/s", got)
	}
	q := p.WithMaxBitrate(20)
	if !near(q.MaxBitrate(), 20) {
		t.Errorf("1080p = %v", q.MaxBitrate())
	}
	for _, c := range []release.Codec{release.CodecH264, release.CodecHEVC, release.CodecAV1, release.CodecLegacy, release.CodecUnknown} {
		for _, res := range []int{720, 1080, 2160} {
			if a, b := q.LimitGiB(res, c, 97)/p.LimitGiB(res, c, 97), 20/p.MaxBitrate(); !near(a, b) {
				t.Errorf("%dp %v moved by %v, want %v", res, c, a, b)
			}
		}
	}
	if q.Sizes.AnimationFactor != p.Sizes.AnimationFactor || !near(p.Sizes.GBPerHour[1080], 12/MbitPerGiBHour) || !near(p.Sizes.GBPerHour[720], 6/MbitPerGiBHour) || !near(p.Sizes.GBPerHour[2160], 37.5/MbitPerGiBHour) {
		t.Errorf("the profile changed: %+v", p.Sizes)
	}
	none := p.WithMaxBitrate(0)
	for _, res := range []int{720, 1080, 2160} {
		if l := none.LimitGiB(res, release.CodecH264, 120); l != 0 {
			t.Errorf("0: %dp has a limit, %v", res, l)
		}
	}
}

// A profile of a file: its own proportions, and its own factor of H.264; with no
// limit for 1080p there is nothing to scale from, and only 1080p takes the value.
func TestWithMaxBitrateOfAFile(t *testing.T) {
	t.Parallel()
	p := profileOf(t, `{"gbPerHour":{"480":1,"720":3,"1080":6,"2160":0},"codecFactor":{"h264":0.5,"hevc":0.4}}`)
	q := p.WithMaxBitrate(10)
	if !near(q.MaxBitrate(), 10) || !near(q.LimitGiB(1080, release.CodecH264, 60)*MbitPerGiBHour, 10) || !near(q.LimitGiB(720, release.CodecH264, 60)*MbitPerGiBHour, 5) ||
		!near(q.LimitGiB(1080, release.CodecHEVC, 60)*MbitPerGiBHour, 8) || q.LimitGiB(2160, release.CodecH264, 60) != 0 {
		t.Errorf("limits = %+v", q.Sizes)
	}
	p = profileOf(t, `{"gbPerHour":{"1080":0}}`)
	q = p.WithMaxBitrate(10)
	if p.MaxBitrate() != 0 || !near(q.MaxBitrate(), 10) || q.Sizes.GBPerHour[720] != 4 || q.Sizes.GBPerHour[2160] != 25 {
		t.Errorf("no limit for 1080p: %v, %+v", p.MaxBitrate(), q.Sizes)
	}
	if none := p.WithMaxBitrate(0); none.LimitGiB(720, release.CodecH264, 60) != 0 || none.LimitGiB(2160, release.CodecH264, 60) != 0 {
		t.Error("0 leaves a limit")
	}
}

// replaceSizes puts sizes in the place of the sizeLimits of the profile.
func replaceSizes(t *testing.T, profile []byte, sizes string) []byte {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal(profile, &m); err != nil {
		t.Fatal(err)
	}
	m["sizeLimits"] = json.RawMessage(sizes)
	out, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// The built-in profile is 12 Mbit/s for a 1080p in H.264, half for a 720p and
// 3.125 times for a 2160p (message 652, 1). A profile of a file keeps its own
// limits, and those of the code for what it does not say.
func TestTheBuiltInProfileIsTwelveMbit(t *testing.T) {
	t.Parallel()
	const gib = 1 << 30
	p := profileOf(t, "")
	for _, c := range []struct {
		name string
		size float64 // GiB, for two hours
		over bool
	}{
		{"Film.2020.1080p.WEB-DL.ITA.H264-G", 10.058, false},
		{"Film.2020.1080p.WEB-DL.ITA.H264-G", 10.059, true},
		{"Film.2020.1080p.WEB-DL.ITA.H265-G", 6.537, false},
		{"Film.2020.1080p.WEB-DL.ITA.H265-G", 6.538, true},
		{"Film.2020.1080p.WEB-DL.ITA-G", 10.058, false}, // no codec: H.264
		{"Film.2020.1080p.WEB-DL.ITA-G", 10.059, true},
		{"Film.2020.720p.WEB-DL.ITA.H264-G", 5.029, false},
		{"Film.2020.720p.WEB-DL.ITA.H264-G", 5.030, true},
		{"Film.2020.720p.WEB-DL.ITA-G", 5.029, false},
		{"Film.2020.2160p.WEB-DL.ITA.H265-G", 20.430, false},
		{"Film.2020.2160p.WEB-DL.ITA.H265-G", 20.431, true},
		{"Film.2020.2160p.WEB-DL.ITA-G", 20.430, false}, // no codec: H.265, only for a 2160p
		{"Film.2020.2160p.WEB-DL.ITA-G", 20.431, true},
		{"Film.2020.2160p.WEB-DL.ITA.H264-G", 31.432, false},
		{"Film.2020.2160p.WEB-DL.ITA.H264-G", 31.433, true},
	} {
		d := p.RankTarget([]Candidate{{Name: c.name, Size: int64(c.size * gib), Seeders: 5}}, Target{Original: "en", Minutes: 120})[0]
		if !d.Accepted() || d.OverLimit != c.over {
			t.Errorf("%s of %v GiB: over = %v (%v against %v)", c.name, c.size, d.OverLimit, d.PerUnitGiB, d.Limit)
		}
	}
	if d := p.RankTarget([]Candidate{{Name: "Film.2020.2160p.WEB-DL.ITA-G", Size: gib, Seeders: 5}}, Target{Minutes: 120})[0]; d.Info.Codec != release.CodecUnknown {
		t.Errorf("the codec shown is %v", d.Info.Codec)
	}
	if f := profileOf(t, `{"gbPerHour":{"1080":8}}`); f.Sizes.GBPerHour[1080] != 8 || f.Sizes.GBPerHour[2160] != 25 {
		t.Errorf("the profile of a file: %+v", f.Sizes)
	}
}
