package scoring

import (
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/release"
)

func names(ds []Decision) []string {
	out := make([]string, len(ds))
	for i, d := range ds {
		out[i] = d.Name
	}
	return out
}

func TestRankOrder(t *testing.T) {
	p := defaultProfileT(t)
	cands := []Candidate{
		{ID: "a", Name: "Film.2020.ITA.720p.BluRay.x264-GRP", Seeders: 500},
		{ID: "b", Name: "Film.2020.ITA.1080p.WEBRip.x264-GRP", Seeders: 50},
		{ID: "c", Name: "Film.2020.ITA.1080p.WEB-DL.x264-GRP", Seeders: 10},
		{ID: "d", Name: "Film.2020.ITA.1080p.WEB-DL.x264-OTHER", Seeders: 20},
		{ID: "e", Name: "Film.2020.ITA.1080p.BluRay.x264-GRP", Seeders: 1},
		{ID: "f", Name: "Film.2020.ITA.2160p.WEBRip.x265-GRP", Seeders: 2},
	}
	got := names(p.Rank(cands, "", nil))
	want := []string{
		"Film.2020.ITA.2160p.WEBRip.x265-GRP", // resolution first, even a WEBRip
		"Film.2020.ITA.1080p.BluRay.x264-GRP", // then Bluray before the web band
		"Film.2020.ITA.1080p.WEBRip.x264-GRP", // WEB-DL and WEBRip are one band: same codec, more seeders
		"Film.2020.ITA.1080p.WEB-DL.x264-OTHER",
		"Film.2020.ITA.1080p.WEB-DL.x264-GRP",
		"Film.2020.ITA.720p.BluRay.x264-GRP",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("order:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// A release without a source is in the web band of its resolution (D35):
// level with WEB-DL and WEBRip, so seeders decide, and above any 720p.
func TestRankUnknownSource(t *testing.T) {
	p := defaultProfileT(t)
	ds := p.Rank([]Candidate{
		{Name: "Film.2020.ITA.720p.BluRay.x264-GRP", Seeders: 900},
		{Name: "Film.2020.ITA.1080p.H264.AC3-UNKNOWN", Seeders: 50},
		{Name: "Film.2020.ITA.1080p.WEBRip.x264-GRP", Seeders: 10},
		{Name: "Film.2020.ITA.1080p.WEB-DL.x264-GRP", Seeders: 1},
	}, "", nil)
	want := []string{
		"Film.2020.ITA.1080p.H264.AC3-UNKNOWN", // same band as the web sources, more seeders
		"Film.2020.ITA.1080p.WEBRip.x264-GRP",
		"Film.2020.ITA.1080p.WEB-DL.x264-GRP",
		"Film.2020.ITA.720p.BluRay.x264-GRP",
	}
	if got := names(ds); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("order:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	for _, d := range ds {
		if d.UnknownSource != (d.Info.Quality.Source == 0) {
			t.Errorf("%s: UnknownSource = %v", d.Name, d.UnknownSource)
		}
	}
}

func TestRankScoreBeatsSeedersWithinQuality(t *testing.T) {
	p, err := Parse([]byte(`{
	  "qualities": ["WEBDL-1080p"],
	  "customFormats": [{"name": "atmos", "score": 5, "specifications": [
	    {"name": "a", "implementation": "ReleaseTitleSpecification", "fields": {"value": "\\bAtmos\\b"}}]}]
	}`), 0)
	if err != nil {
		t.Fatal(err)
	}
	got := names(p.Rank([]Candidate{
		{Name: "Film.2020.ITA.1080p.WEB-DL.x264-GRP", Seeders: 900},
		{Name: "Film.2020.ITA.1080p.WEB-DL.Atmos.x264-GRP", Seeders: 1},
	}, "", nil))
	if got[0] != "Film.2020.ITA.1080p.WEB-DL.Atmos.x264-GRP" {
		t.Errorf("order = %v", got)
	}
}

func TestRankRejections(t *testing.T) {
	p := defaultProfileT(t)
	tests := []struct {
		name, reject string
	}{
		{"Film.2020.1080p.BluRay.x264-GRP", "score -10000 below minimum 1"},
		{"Film.2020.SUB.ITA.1080p.BluRay.x264-GRP", "score 0 below minimum 1"},
		{"Film.2020.ITA.1080p.BluRay.REMUX.AVC-GRP", "source Remux not allowed"},
		{"Film.2020.ITA.720p.HDTV.x264-GRP", "source HDTV not allowed"},
		{"Film.2020.ITA.HDTVMux.720p.x264-GRP", "source HDTV not allowed"},
		{"Film.2020.ITA.DVDRip.x264-GRP", "source DVD not allowed"},
		{"Film.2020.ITA.1080p.HDCAM.x264-GRP", "source CAM not allowed"},
		{"Film.2020.ITA.TS.x264-GRP", "source TELESYNC not allowed"},
		{"Film.2020.ITA.TC.x264-GRP", "source TELECINE not allowed"},
		{"Film.2020.ITA.SCR.x264-GRP", "source SCREENER not allowed"},
		{"Film.2020.ITA.480p.WEB-DL.x264-GRP", "resolution SD/unknown not allowed"},
		{"Film.2020.ITA.1080p.H264.AC3-GRP", ""},                                 // unknown source: lowest 1080p
		{"Film.2020.ITA.480p.H264.AC3-GRP", "resolution SD/unknown not allowed"}, // no 480p allowed
		{"Film.2020.ITA.XviD.AC3-GRP", "resolution SD/unknown not allowed"},      // no resolution either
		{"Film.2020.iTALiAN.MD.1080p.WEB-DL.x264-GRP", "dubbed audio (MD)"},
		{"Film.2020.iTALiAN.LD.1080p.WEB-DL.x264-GRP", "dubbed audio (LD)"},
		{"Film.2020.ITA.1080p.DLMux.x264-GRP", ""},
		{"Film.2020.ITA.1080p.WEBMux.x264-GRP", ""},
		{"Film.2020.ITA.1080p.BDMux.x264-GRP", ""},
		{"Film.2020.ITA.1080p.BDRip.x264-GRP", ""},
	}
	for _, tt := range tests {
		d := p.Rank([]Candidate{{Name: tt.name}}, "", nil)[0]
		if d.RejectReason() != tt.reject || d.Accepted() != (tt.reject == "") {
			t.Errorf("%s: reject %q (accepted %v), want %q", tt.name, d.RejectReason(), d.Accepted(), tt.reject)
		}
	}
}

// A discarded release is never proposed again and the next best wins, even
// at a lower resolution.
func TestRankExcludedFallsBackToLowerResolution(t *testing.T) {
	p := defaultProfileT(t)
	cands := []Candidate{
		{ID: "hash-2160", Name: "Film.2020.ITA.2160p.WEB-DL.x265-GRP", Seeders: 100},
		{ID: "hash-1080", Name: "Film.2020.ITA.1080p.WEB-DL.x264-GRP", Seeders: 100},
		{ID: "hash-eng", Name: "Film.2020.2160p.BluRay.x265-GRP", Seeders: 999},
	}
	ds := p.Rank(cands, "", map[string]bool{"hash-2160": true})
	if !ds[0].Accepted() || ds[0].ID != "hash-1080" {
		t.Fatalf("best = %+v", ds[0])
	}
	for _, d := range ds[1:] {
		if d.Accepted() {
			t.Errorf("%s should be rejected", d.Name)
		}
	}
	if ds[1].ID != "hash-2160" || ds[1].Reject != RejectedExcluded {
		t.Errorf("excluded decision = %+v", ds[1])
	}

	// Nothing left above the minimum score: no accepted candidate.
	ds = p.Rank(cands, "", map[string]bool{"hash-2160": true, "hash-1080": true})
	for _, d := range ds {
		if d.Accepted() {
			t.Errorf("%s accepted, want none", d.Name)
		}
	}
}

func TestRankUsesOriginalLanguage(t *testing.T) {
	p := defaultProfileT(t)
	cands := []Candidate{{Name: "Gomorra.S01E01.1080p.WEB-DL.H264-GRP"}}
	if d := p.RankTarget(cands, Target{Original: "it", Italian: []string{"Gomorra"}})[0]; !d.Accepted() || d.Score != 100 {
		t.Errorf("original it: %+v", d)
	}
	if d := p.Rank(cands, "es", nil)[0]; d.Accepted() || d.Score != -10000 {
		t.Errorf("original es: %+v", d)
	}
}

func TestRankResolutionWithoutResolution(t *testing.T) {
	p := defaultProfileT(t)
	d := p.Rank([]Candidate{{Name: "Il.Nome.Della.Rosa.1986.ITA.BDRip.x264-GRP"}}, "", nil)[0]
	if d.Reject != RejectedResolution || !d.SD || d.RejectReason() != "resolution SD/unknown not allowed" {
		t.Errorf("Bluray without resolution = %+v (%s)", d, d.RejectReason())
	}
}

// With AllowSD, SD and unknown resolutions are a last resort after every
// 720p or better release, never before.
func TestRankAllowSD(t *testing.T) {
	p := defaultProfileT(t)
	p.AllowSD = true
	ds := p.Rank([]Candidate{
		{Name: "Film.2020.ITA.XviD-GRP", Seeders: 900},                 // unknown resolution and source
		{Name: "Film.2020.ITA.BDRip.x264-GRP", Seeders: 500},           // Bluray, unknown resolution
		{Name: "Film.2020.ITA.480p.WEB-DL.x264-GRP", Seeders: 400},     // 480p
		{Name: "Film.2020.ITA.576p.WEBRip.x264-GRP", Seeders: 300},     // 576p
		{Name: "Film.2020.ITA.720p.WEBRip.x264-GRP", Seeders: 1},       // worst profile quality
		{Name: "Film.2020.ITA.DVDRip.x264-GRP", Seeders: 999},          // DVD: still excluded
		{Name: "Film.2020.ITA.1080p.BluRay.REMUX.AVC-GRP", Seeders: 9}, // Remux: still excluded
	}, "", nil)
	want := []string{
		"Film.2020.ITA.720p.WEBRip.x264-GRP",
		"Film.2020.ITA.576p.WEBRip.x264-GRP",
		"Film.2020.ITA.480p.WEB-DL.x264-GRP",
		"Film.2020.ITA.BDRip.x264-GRP",
		"Film.2020.ITA.XviD-GRP",
	}
	got := names(ds)
	if strings.Join(got[:5], "\n") != strings.Join(want, "\n") {
		t.Errorf("order:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	for i, d := range ds {
		if d.Accepted() != (i < 5) || d.SD != (i >= 1 && i < 5) {
			t.Errorf("%s: accepted %v, SD %v (%s)", d.Name, d.Accepted(), d.SD, d.RejectReason())
		}
	}
	if ds[5].Reject != RejectedSource || ds[6].Reject != RejectedSource {
		t.Errorf("excluded sources: %s, %s", ds[5].RejectReason(), ds[6].RejectReason())
	}
}

func TestRankRemux(t *testing.T) {
	const gb = 1 << 30
	cands := []Candidate{
		{ID: "remux2160", Name: "Film.2020.ITA.2160p.BluRay.REMUX.HEVC-GRP", Size: 70 * gb},
		{ID: "remux1080", Name: "Film.2020.ITA.1080p.BluRay.REMUX.AVC-GRP", Size: 30 * gb},
		{ID: "remuxBig", Name: "Film.2020.ITA.1080p.BDRemux.AVC-BIG", Size: 51 * gb},
		{ID: "remuxNoSize", Name: "Film.2020.ITA.1080p.BDRemux.AVC-NOSIZE"},
		{ID: "bluray2160", Name: "Film.2020.ITA.2160p.BluRay.x265-GRP", Size: 20 * gb},
		{ID: "bluray1080", Name: "Film.2020.ITA.1080p.BluRay.x264-GRP", Size: 10 * gb},
		{ID: "webdl2160", Name: "Film.2020.ITA.2160p.WEB-DL.x265-GRP", Size: 15 * gb},
	}

	// Off by default: every Remux is an excluded source.
	p := defaultProfileT(t)
	p.MaxRemuxGB = 50
	for _, d := range p.Rank(cands, "", nil) {
		if strings.HasPrefix(d.ID, "remux") && d.Reject != RejectedSource {
			t.Errorf("%s: %s, want source not allowed", d.ID, d.RejectReason())
		}
	}

	// On: just above Bluray of the same resolution, within the size limit.
	p.AllowRemux = true
	ds := p.Rank(cands, "", nil)
	var got []string
	for _, d := range ds {
		if d.Accepted() {
			got = append(got, d.ID)
		}
	}
	want := []string{"bluray2160", "webdl2160", "remux1080", "bluray1080"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("accepted = %v, want %v (70 GiB 2160p Remux over the limit)", got, want)
	}
	reasons := map[string]string{}
	for _, d := range ds {
		reasons[d.ID] = d.RejectReason()
	}
	if reasons["remux2160"] != "remux of 70.0 GiB over the 50 GiB limit" || reasons["remuxBig"] != "remux of 51.0 GiB over the 50 GiB limit" ||
		reasons["remuxNoSize"] != "remux of unknown size" {
		t.Errorf("reasons = %v", reasons)
	}

	p.MaxRemuxGB = 100
	if d := p.Rank(cands, "", nil)[0]; d.ID != "remux2160" {
		t.Errorf("best with a 100 GiB limit = %s, want the 2160p Remux", d.ID)
	}

	// 0 means no limit, even for a Remux of unknown size.
	p.MaxRemuxGB = 0
	for _, d := range p.Rank(cands, "", nil) {
		if strings.HasPrefix(d.ID, "remux") && !d.Accepted() {
			t.Errorf("%s rejected without a Remux limit: %s", d.ID, d.RejectReason())
		}
	}
}

func TestRankMinSeeders(t *testing.T) {
	p := defaultProfileT(t)
	p.MinSeeders = 1
	ds := p.Rank([]Candidate{
		{ID: "dead", Name: "Film.2020.ITA.2160p.WEB-DL.x265-GRP", Seeders: 0},
		{ID: "few", Name: "Film.2020.ITA.1080p.WEB-DL.x264-GRP", Seeders: 1},
		{ID: "many", Name: "Film.2020.ITA.1080p.WEB-DL.x264-OTHER", Seeders: 40},
	}, "", nil)
	// Same quality and score: more seeders first; no seeders: rejected even at 2160p.
	if ds[0].ID != "many" || ds[1].ID != "few" || !ds[1].Accepted() {
		t.Errorf("order = %s, %s", ds[0].ID, ds[1].ID)
	}
	if ds[2].ID != "dead" || ds[2].Reject != RejectedSeeders || ds[2].RejectReason() != "0 seeders below minimum 1" {
		t.Errorf("dead release = %+v (%s)", ds[2], ds[2].RejectReason())
	}
}

func TestAmbiguous(t *testing.T) {
	p := defaultProfileT(t)
	tests := map[string]bool{
		"Film.2002.MULTi.1080p.BluRay.x264-GRP":     true,
		"Show.S01E01.1080p.WEB-DL.DUAL.x264-GRP":    true,
		"Film.2002.MULTi-ITA.1080p.BluRay.x264-GRP": false,
		"Film.2002.ITA.1080p.BluRay.x264-GRP":       false,
	}
	for name, want := range tests {
		if got := p.Rank([]Candidate{{Name: name}}, "", nil)[0].Ambiguous(); got != want {
			t.Errorf("%s: ambiguous = %v, want %v", name, got, want)
		}
	}
}

// Film 192 (Il nome della rosa) runs 131 minutes: at 8 GiB/h a 1080p H.264
// may take 17.5 GiB, an HEVC one 11.4.
func TestSizeLimitFilm192(t *testing.T) {
	const gib = 1 << 30
	p := eightGiBProfileT(t)
	minutes, fallback := p.Runtime(131, false)
	if minutes != 131 || fallback {
		t.Fatalf("Runtime = %d, %v", minutes, fallback)
	}
	target := Target{Original: "en", Minutes: minutes}
	names := func(ds []Decision) string { return strings.Join(namesOf(ds), "\n") }

	cands := []Candidate{
		{ID: "x264", Name: "Il.Nome.Della.Rosa.1986.ITA.1080p.BluRay.x264-GRP", Size: gibs(15.4), Seeders: 90},
		{ID: "x265", Name: "Il.Nome.Della.Rosa.1986.ITA.1080p.BluRay.x265-GRP", Size: gibs(6), Seeders: 5},
	}
	ds := p.RankTarget(cands, target)
	if ds[0].ID != "x265" || ds[0].OverLimit || ds[1].OverLimit {
		t.Errorf("both within the limit, x265 first (codec before seeders):\n%s", names(ds))
	}
	if got := ds[0].Limit; got < 11.3 || got > 11.4 {
		t.Errorf("HEVC limit = %.2f GiB, want 8*131/60*0.65 = 11.35", got)
	}
	if got := ds[1].Limit; got < 17.4 || got > 17.5 {
		t.Errorf("H.264 limit = %.2f GiB, want 17.47", got)
	}

	// An invented 14 GiB x265 is over its limit and loses to the x264.
	cands = append(cands, Candidate{ID: "big265", Name: "Il.Nome.Della.Rosa.1986.ITA.1080p.BluRay.x265-BIG", Size: gibs(14), Seeders: 500})
	ds = p.RankTarget(cands, target)
	if got := namesOf(ds); ds[2].ID != "big265" || !ds[2].Accepted() || !ds[2].OverLimit {
		t.Errorf("over-limit release must stay accepted, last:\n%v", got)
	}
}

// From 1080p up, within the limit beats the resolution; below 1080p comes after,
// also when it is within (message 652, 2).
func TestSizeLimitBeatsResolution(t *testing.T) {
	const gib = 1 << 30
	p := eightGiBProfileT(t)
	cands := []Candidate{
		{ID: "uhd", Name: "Film.2020.ITA.2160p.WEB-DL.x264-GRP", Size: 60 * gib}, // limit 25*2 = 50
		{ID: "fhd", Name: "Film.2020.ITA.1080p.WEB-DL.x264-GRP", Size: 10 * gib}, // limit 16
		{ID: "hd", Name: "Film.2020.ITA.720p.WEB-DL.x264-GRP", Size: 7 * gib},    // limit 8
	}
	ds := p.RankTarget(cands, Target{Minutes: 120})
	if got := strings.Join(namesOf(ds), " "); ds[0].ID != "fhd" || ds[1].ID != "uhd" || ds[2].ID != "hd" {
		t.Errorf("order = %s", got)
	}
	ds = p.RankTarget(cands[:1], Target{Minutes: 120})
	if !ds[0].Accepted() || !ds[0].OverLimit {
		t.Errorf("only an over-limit release: want accepted and over the limit, got %+v", ds[0])
	}
}

func TestSizeLimitCodecOrderAndSD(t *testing.T) {
	const gib = 1 << 30
	p := defaultProfileT(t)
	cands := []Candidate{
		{ID: "unknown", Name: "Film.2020.ITA.1080p.WEB-DL-GRP", Size: 4 * gib, Seeders: 100},
		{ID: "h264", Name: "Film.2020.ITA.1080p.WEB-DL.x264-GRP", Size: 4 * gib, Seeders: 50},
		{ID: "av1", Name: "Film.2020.ITA.1080p.WEB-DL.AV1-GRP", Size: 4 * gib, Seeders: 1},
		{ID: "hevc", Name: "Film.2020.ITA.1080p.WEB-DL.HEVC-GRP", Size: 4 * gib, Seeders: 2},
	}
	ds := p.RankTarget(cands, Target{Minutes: 120})
	if got := strings.Join(namesOf(ds), " "); ds[0].ID != "hevc" || ds[1].ID != "av1" || ds[2].ID != "h264" || ds[3].ID != "unknown" {
		t.Errorf("codec order = %s", got)
	}
	// Unknown codec is limited like H.264, and SD has no limit.
	if ds[3].Limit != ds[2].Limit {
		t.Errorf("unknown codec limit %.1f, H.264 %.1f", ds[3].Limit, ds[2].Limit)
	}
	sd := p.RankTarget([]Candidate{{Name: "Film.2020.ITA.DVDRip-GRP", Size: 100 * gib}}, Target{Minutes: 120})[0]
	if sd.Limit != 0 || sd.OverLimit {
		t.Errorf("SD limit = %.1f, over = %v, want none", sd.Limit, sd.OverLimit)
	}
}

// A season pack is sized per episode: the size over the number of episodes
// of the season, against the episode length.
func TestSizeLimitSeasonPack(t *testing.T) {
	const gib = 1 << 30
	p := eightGiBProfileT(t)
	cands := []Candidate{
		{ID: "pack", Name: "Show.S01.ITA.1080p.WEB-DL.x264-GRP", Size: 40 * gib},         // 4 GiB per episode, limit 8*50/60 = 6.7
		{ID: "bigpack", Name: "Show.S01.ITA.1080p.WEB-DL.x264-BIG", Size: 90 * gib},      // 9 GiB per episode
		{ID: "ep", Name: "Show.S01E01.ITA.1080p.WEB-DL.x264-GRP", Size: 5 * gib},         // 5 per episode
		{ID: "double", Name: "Show.S01E01E02.ITA.1080p.WEB-DL.x264-GRP", Size: 20 * gib}, // 10 per episode
	}
	ds := p.RankTarget(cands, Target{Minutes: 50, Episodes: 10})
	over := map[string]bool{}
	for _, d := range ds {
		over[d.ID] = d.OverLimit
	}
	if over["pack"] || !over["bigpack"] || over["ep"] || !over["double"] {
		t.Errorf("over limit = %v", over)
	}
	// A pack of a season with an unknown episode count cannot be sized.
	d := p.RankTarget(cands[:1], Target{Minutes: 50})[0]
	if d.OverLimit || d.Limit != 0 {
		t.Errorf("unknown episode count: limit %.1f, over %v", d.Limit, d.OverLimit)
	}
}

func TestRuntimeFallback(t *testing.T) {
	p := defaultProfileT(t)
	if m, fb := p.Runtime(0, false); m != 120 || !fb {
		t.Errorf("movie fallback = %d, %v", m, fb)
	}
	if m, fb := p.Runtime(0, true); m != 50 || !fb {
		t.Errorf("episode fallback = %d, %v", m, fb)
	}
	if m, fb := p.Runtime(95, true); m != 95 || fb {
		t.Errorf("known runtime = %d, %v", m, fb)
	}
}

func TestSizeLimitsProfile(t *testing.T) {
	base := `"qualities": ["Bluray-1080p"], "customFormats": []`
	p, err := Parse([]byte(`{`+base+`, "sizeLimits": {"gbPerHour": {"1080": 10, "720": 0}, "codecFactor": {"HEVC": 0.5, "legacy": 2}, "fallbackMinutes": {"movie": 100}}}`), 1)
	if err != nil {
		t.Fatal(err)
	}
	if got := p.LimitGiB(1080, release.CodecH264, 60); got != 10 {
		t.Errorf("1080p H.264 = %v, want 10", got)
	}
	if got := p.LimitGiB(1080, release.CodecHEVC, 60); got != 5 {
		t.Errorf("1080p HEVC = %v, want 5", got)
	}
	if got := p.LimitGiB(1080, release.CodecLegacy, 60); got != 20 {
		t.Errorf("1080p legacy = %v, want 20", got)
	}
	if got := p.LimitGiB(720, release.CodecH264, 60); got != 0 {
		t.Errorf("720p = %v, want no limit", got)
	}
	if got := p.LimitGiB(2160, release.CodecAV1, 60); got != 25*0.65 {
		t.Errorf("2160p AV1 = %v, want the default 16.25", got)
	}
	if m, _ := p.Runtime(0, false); m != 100 {
		t.Errorf("movie fallback = %d, want 100", m)
	}
	if m, _ := p.Runtime(0, true); m != 50 {
		t.Errorf("episode fallback = %d, want the default 50", m)
	}

	for name, bad := range map[string]string{
		"resolution": `{"gbPerHour": {"1000": 5}}`,
		"negative":   `{"gbPerHour": {"1080": -1}}`,
		"codec":      `{"codecFactor": {"vp9": 1}}`,
		"factor":     `{"codecFactor": {"hevc": 0}}`,
		"minutes":    `{"fallbackMinutes": {"movie": -5}}`,
	} {
		if _, err := Parse([]byte(`{`+base+`, "sizeLimits": `+bad+`}`), 1); err == nil {
			t.Errorf("%s: Parse succeeded, want error", name)
		}
	}
}

func namesOf(ds []Decision) []string {
	out := make([]string, len(ds))
	for i, d := range ds {
		out[i] = d.ID + " " + d.Name
	}
	return out
}

func gibs(n float64) int64 { return int64(n * (1 << 30)) }

// eightGiBProfileT is the built-in profile with the limits it had before
// message 652 (4, 8 and 25 GiB per hour), still those of a file that gives none.
func eightGiBProfileT(t *testing.T) *Profile {
	p := *defaultProfileT(t)
	p.Sizes.GBPerHour = defaultSizeLimits().GBPerHour
	return &p
}

// The built-in profile spells out the defaults of SizeLimits, but for
// animationFactor (without the key it is 1, as before message 466; the
// built-in profile has 0.5) and for the limits (message 652: 12 Mbit/s, see
// TestTheBuiltInProfileIsTwelveMbit).
func TestDefaultProfileSizeLimits(t *testing.T) {
	p := defaultProfileT(t)
	d := defaultSizeLimits()
	if d.AnimationFactor != 1 {
		t.Errorf("animationFactor without the key = %v, want 1", d.AnimationFactor)
	}
	d.AnimationFactor, d.GBPerHour = 0.5, p.Sizes.GBPerHour
	if !reflect.DeepEqual(p.Sizes, d) {
		t.Errorf("default_profile.json sizeLimits = %+v, defaults in code = %+v", p.Sizes, d)
	}
}

// Every rejection has a note in Italian for people and a reason in English
// for logs.
func TestRejectNoteInItalian(t *testing.T) {
	for _, c := range []struct {
		d       Decision
		english string
		italian string
	}{
		{Decision{Reject: RejectedExcluded}, "previously discarded", "già scartata in precedenza"},
		{Decision{Reject: RejectedScore, Score: -10000, MinScore: 1}, "score -10000 below minimum 1", "punteggio -10000 sotto il minimo 1"},
		{Decision{Reject: RejectedQuality, Quality: "DVD"}, "quality DVD not allowed", "qualità DVD non ammessa"},
		{Decision{Reject: RejectedSeeders, Seeders: 0, MinSeeders: 1}, "0 seeders below minimum 1", "0 seeder, minimo 1"},
		{Decision{Reject: RejectedResolution}, "resolution SD/unknown not allowed", "risoluzione non ammessa (SD/sconosciuta)"},
		{Decision{Reject: RejectedRemuxSize}, "remux of unknown size", "Remux di dimensione sconosciuta: impossibile verificare il tetto"},
		{Decision{Reject: RejectedRemuxSize, Size: 60 << 30, MaxRemuxGB: 50}, "remux of 60.0 GiB over the 50 GiB limit", "Remux di 60.0 GiB oltre il tetto di 50 GiB"},
	} {
		if got := c.d.RejectReason(); got != c.english {
			t.Errorf("RejectReason = %q, want %q", got, c.english)
		}
		if got := c.d.RejectNote(); got != c.italian {
			t.Errorf("RejectNote = %q, want %q", got, c.italian)
		}
	}
	if (Decision{}).RejectNote() != "" || (Decision{}).RejectReason() != "" {
		t.Error("an accepted decision has no rejection note")
	}
}

// A pack of several seasons is never sized by the episodes of one season: it
// has no unit count, so no per-episode size and no limit is applied (the
// search leaves such packs out before ranking).
func TestMultiSeasonPackIsNotSizedPerEpisode(t *testing.T) {
	p := defaultProfileT(t)
	cands := []Candidate{
		{ID: "multi", Name: "Fleabag.S01 02.ITA.MULTI.1080p.BluRay.x264-MeM", Size: gibs(25.3)},
		{ID: "one", Name: "Fleabag.S01.ITA.1080p.BluRay.x264-GRP", Size: gibs(25.3)},
	}
	for _, d := range p.RankTarget(cands, Target{Original: "en", Minutes: 25, Episodes: 6}) {
		switch d.ID {
		case "multi":
			if d.PerUnitGiB != 0 || d.OverLimit {
				t.Errorf("multi-season pack sized: %.1f GiB per unit, over limit %v", d.PerUnitGiB, d.OverLimit)
			}
		case "one":
			if d.PerUnitGiB < 4.2 || d.PerUnitGiB > 4.3 || !d.OverLimit {
				t.Errorf("one-season pack: %.2f GiB per episode, over limit %v", d.PerUnitGiB, d.OverLimit)
			}
		}
	}
}

func rankedIDs(ds []Decision) string {
	var ids []string
	for _, d := range ds {
		ids = append(ids, d.ID)
	}
	return strings.Join(ids, " ")
}

// D35, season 5: an x265 release without a source beats a WEB-DL H.264 at
// the same resolution, because the codec decides inside the web band.
func TestRankBandUnknownSourceX265BeatsWebDLH264(t *testing.T) {
	p := defaultProfileT(t)
	ds := p.Rank([]Candidate{
		{ID: "webdl", Name: "Show.S05.ITA.1080p.WEB-DL.H264-GRP", Seeders: 500},
		{ID: "unknown", Name: "Show.S05.ITA.Unknown-1080p.x265-GRP", Seeders: 5},
	}, "", nil)
	if got := rankedIDs(ds); got != "unknown webdl" {
		t.Errorf("order = %s, want unknown webdl", got)
	}
}

func TestRankBandRemuxBlurayWeb(t *testing.T) {
	p := defaultProfileT(t)
	p.AllowRemux = true
	ds := p.Rank([]Candidate{
		{ID: "web", Name: "Film.2020.ITA.1080p.WEB-DL.x265-GRP", Seeders: 900, Size: 5 << 30},
		{ID: "bluray", Name: "Film.2020.ITA.1080p.BluRay.x265-GRP", Seeders: 10, Size: 5 << 30},
		{ID: "remux", Name: "Film.2020.ITA.1080p.BluRay.REMUX.AVC-GRP", Seeders: 1, Size: 5 << 30},
	}, "", nil)
	if got := rankedIDs(ds); got != "remux bluray web" {
		t.Errorf("order = %s, want remux bluray web", got)
	}
}

// HDTV and DVD are below the web band when the profile allows them.
func TestRankBandHDTVUnderWeb(t *testing.T) {
	p, err := Parse([]byte(`{
	  "qualities": ["WEBDL-1080p", "WEBRip-1080p", "HDTV-1080p", "DVD-1080p"],
	  "customFormats": []
	}`), 0)
	if err != nil {
		t.Fatal(err)
	}
	ds := p.Rank([]Candidate{
		{ID: "dvd", Name: "Film.2020.1080p.DVDRip.x265-GRP", Seeders: 900},
		{ID: "hdtv", Name: "Film.2020.1080p.HDTV.x265-GRP", Seeders: 500},
		// x265 like the others: since message 466 the codec comes before the
		// band, and an x264 WEBRip would go after both.
		{ID: "webrip", Name: "Film.2020.1080p.WEBRip.x265-GRP", Seeders: 1},
	}, "", nil)
	if got := rankedIDs(ds); got != "webrip hdtv dvd" {
		t.Errorf("order = %s, want webrip hdtv dvd", got)
	}
}

// WEB-DL and WEBRip are one band: the codec decides first, then seeders.
func TestRankBandWebDLAndWEBRipTie(t *testing.T) {
	p := defaultProfileT(t)
	ds := p.Rank([]Candidate{
		{ID: "dl264", Name: "Film.2020.ITA.1080p.WEB-DL.x264-A", Seeders: 100},
		{ID: "rip264", Name: "Film.2020.ITA.1080p.WEBRip.x264-B", Seeders: 200},
		{ID: "rip265", Name: "Film.2020.ITA.1080p.WEBRip.x265-C", Seeders: 1},
		{ID: "dl265", Name: "Film.2020.ITA.1080p.WEB-DL.x265-D", Seeders: 2},
	}, "", nil)
	if got := rankedIDs(ds); got != "dl265 rip265 rip264 dl264" {
		t.Errorf("order = %s, want dl265 rip265 rip264 dl264", got)
	}
}

func TestRankBandResolutionBeatsBand(t *testing.T) {
	p := defaultProfileT(t)
	ds := p.Rank([]Candidate{
		{ID: "bluray1080", Name: "Film.2020.ITA.1080p.BluRay.x265-GRP", Seeders: 900},
		{ID: "webrip2160", Name: "Film.2020.ITA.2160p.WEBRip.x264-GRP", Seeders: 1},
	}, "", nil)
	if got := rankedIDs(ds); got != "webrip2160 bluray1080" {
		t.Errorf("order = %s", got)
	}
}

func TestSourceBandsProfile(t *testing.T) {
	const head = `{"qualities": ["Bluray-1080p", "WEBDL-1080p"], "customFormats": [], `
	good := head + `"sourceBands": [["bluray"], ["remux"], ["webdl", "unknown"], ["webrip"], ["hdtv", "dvd"]]}`
	p, err := Parse([]byte(good), 0)
	if err != nil {
		t.Fatal(err)
	}
	if p.bands[release.SourceBluray] != 0 || p.bands[release.SourceRemux] != 1 || p.bands[release.SourceUnknown] != 2 ||
		p.bands[release.SourceWEBDL] != 2 || p.bands[release.SourceWEBRip] != 3 || p.bands[release.SourceDVD] != 4 {
		t.Errorf("bands = %v", p.bands)
	}

	// Without the key the built-in bands apply.
	p, err = Parse([]byte(`{"qualities": ["WEBDL-1080p"], "customFormats": []}`), 0)
	if err != nil {
		t.Fatal(err)
	}
	if p.bands[release.SourceRemux] != 0 || p.bands[release.SourceBluray] != 1 || p.bands[release.SourceWEBDL] != 2 ||
		p.bands[release.SourceWEBRip] != 2 || p.bands[release.SourceUnknown] != 2 || p.bands[release.SourceHDTV] != 3 || p.bands[release.SourceDVD] != 4 {
		t.Errorf("default bands = %v", p.bands)
	}

	for name, tc := range map[string]struct{ bands, want string }{
		"missing": {`[["remux"], ["bluray"], ["webdl", "webrip"], ["hdtv"], ["dvd"]]`, `source "unknown" missing`},
		"twice":   {`[["remux"], ["bluray"], ["webdl", "webrip", "unknown"], ["hdtv", "webdl"], ["dvd"]]`, `source "webdl" listed twice`},
		"unknown": {`[["remux"], ["bluray"], ["webdl", "webrip", "unknown", "betamax"], ["hdtv"], ["dvd"]]`, `unknown source "betamax"`},
		"empty":   {`[["remux"], [], ["bluray", "webdl", "webrip", "unknown", "hdtv", "dvd"]]`, "empty group"},
	} {
		_, err := Parse([]byte(head+`"sourceBands": `+tc.bands+`}`), 0)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		}
	}
}

// D52: at equal score and resolution a release with the ITA tag in the name
// goes before one that is ITA only through the original language (here TMDB
// says "it" for a film shot in English). BDMux is read as Bluray, so both are
// in the same band and, without D52, the x265 would win on codec. Since
// message 392 the untagged release must be of the Italian title for the rule
// (the English "The Silence of the Hams ... RALBG" of the first example scores
// 0: TestUntaggedRuleNeedsTheItalianTitle).
func TestRankNameTagBeforeOriginalLanguage(t *testing.T) {
	p := defaultProfileT(t)
	tagged := "Il Silenzio Dei Prosciutti 1994 1080p BDMux x264 ITA ENG"
	untagged := "Il Silenzio Dei Prosciutti 1994 1080p BluRay x265 RALBG"
	hams := Target{Original: "it", Italian: []string{"Il silenzio dei prosciutti"}}
	if src := release.Parse(tagged).Quality.Source; src != release.SourceBluray {
		t.Fatalf("BDMux source = %v, want Bluray", src)
	}
	for _, cands := range [][]Candidate{
		{{ID: "u", Name: untagged, Seeders: 50}, {ID: "t", Name: tagged, Seeders: 1}},
		{{ID: "t", Name: tagged, Seeders: 1}, {ID: "u", Name: untagged, Seeders: 50}},
	} {
		ds := p.RankTarget(cands, hams)
		if got := names(ds); got[0] != tagged || got[1] != untagged {
			t.Errorf("order %v, want the tagged release first", got)
		}
		for _, d := range ds {
			if d.Score != 100 || d.UntaggedRule != (d.Name == untagged) {
				t.Errorf("%s: score %d, UntaggedRule %v", d.Name, d.Score, d.UntaggedRule)
			}
		}
	}
	// With another original language the untagged one is rejected, not ranked.
	ds := p.Rank([]Candidate{{Name: untagged}, {Name: tagged}}, "en", nil)
	if ds[0].Name != tagged || ds[1].Accepted() {
		t.Errorf("original en: %v", names(ds))
	}
}

// D52 sits below resolution: the original-language release still wins on a
// higher resolution.
func TestRankNameTagStepIsAfterResolution(t *testing.T) {
	p := defaultProfileT(t)
	ds := p.RankTarget([]Candidate{
		{Name: "Il Silenzio Dei Prosciutti 1994 1080p BDMux x264 ITA ENG", Seeders: 1},
		{Name: "Il Silenzio Dei Prosciutti 1994 2160p BluRay x265 RALBG", Seeders: 1},
	}, Target{Original: "it", Italian: []string{"Il silenzio dei prosciutti"}})
	if got := ds[0].Name; got != "Il Silenzio Dei Prosciutti 1994 2160p BluRay x265 RALBG" {
		t.Errorf("first = %s, want the 2160p", got)
	}
}

// Compare decides step by step in the order of RankTarget: each case differs
// from the base in one step and is better in an earlier one than the next.
func TestCompareSteps(t *testing.T) {
	base := Decision{}
	base.Score, base.resRank, base.bandRank, base.Seeders = 100, 1, 1, 10
	base.Info.Codec = release.CodecH264
	with := func(f func(d *Decision)) Decision { d := base; f(&d); return d }

	tests := []struct {
		name string
		a, b Decision
		want int // sign only
	}{
		{"tie", base, base, 0},
		{"within limit before over", base, with(func(d *Decision) { d.OverLimit = true }), -1},
		{"limit beats score", base, with(func(d *Decision) { d.Score = 200; d.OverLimit = true }), -1},
		{"higher score first", with(func(d *Decision) { d.Score = 200 }), base, -1},
		{"score beats resolution", with(func(d *Decision) { d.Score = 200; d.resRank = 5 }), base, -1},
		{"better resolution first", with(func(d *Decision) { d.resRank = 0 }), base, -1},
		{"resolution beats untagged", with(func(d *Decision) { d.resRank = 0; d.UntaggedRule = true }), base, -1},
		{"tagged ITA before untagged rule", base, with(func(d *Decision) { d.UntaggedRule = true }), -1},
		{"untagged beats band", with(func(d *Decision) { d.bandRank = 5 }), with(func(d *Decision) { d.UntaggedRule = true; d.bandRank = 0 }), -1},
		{"untagged beats codec", base, with(func(d *Decision) { d.UntaggedRule = true; d.Info.Codec = release.CodecHEVC }), -1},
		{"better band first", with(func(d *Decision) { d.bandRank = 0 }), base, -1},
		// Message 466: the codec before the source band (it was "band beats
		// codec", -1).
		{"codec beats band", with(func(d *Decision) { d.bandRank = 0; d.Info.Codec = release.CodecH264 }), with(func(d *Decision) { d.Info.Codec = release.CodecHEVC }), 1},
		{"Remux band beats codec", with(func(d *Decision) { d.bandRank = 0; d.Info.Quality.Source = release.SourceRemux }), with(func(d *Decision) { d.Info.Codec = release.CodecHEVC }), -1},
		{"two Remux go by codec", with(func(d *Decision) { d.bandRank = 0; d.Info.Quality.Source = release.SourceRemux }), with(func(d *Decision) {
			d.bandRank = 0
			d.Info.Quality.Source = release.SourceRemux
			d.Info.Codec = release.CodecHEVC
		}), 1},
		{"HEVC before H.264", with(func(d *Decision) { d.Info.Codec = release.CodecHEVC }), base, -1},
		{"AV1 level with HEVC", with(func(d *Decision) { d.Info.Codec = release.CodecAV1 }), with(func(d *Decision) { d.Info.Codec = release.CodecHEVC }), 0},
		{"codec beats seeders", base, with(func(d *Decision) { d.Info.Codec = release.CodecUnknown; d.Seeders = 999 }), -1},
		{"more seeders first", with(func(d *Decision) { d.Seeders = 11 }), base, -1},
		{"equal seeders tie", with(func(d *Decision) { d.Seeders = 10 }), base, 0},
	}
	for _, tt := range tests {
		got, rev := Compare(tt.a, tt.b), Compare(tt.b, tt.a)
		if sign(got) != tt.want {
			t.Errorf("%s: Compare(a, b) = %d, want sign %d", tt.name, got, tt.want)
		}
		if sign(rev) != -tt.want { // antisymmetry
			t.Errorf("%s: Compare(b, a) = %d, want sign %d", tt.name, rev, -tt.want)
		}
	}
}

func sign(n int) int {
	switch {
	case n < 0:
		return -1
	case n > 0:
		return 1
	}
	return 0
}

// Compare agrees with the order RankTarget produces: no accepted decision
// ranks before the one that precedes it.
func TestCompareMatchesRankTarget(t *testing.T) {
	p := defaultProfileT(t)
	cands := []Candidate{
		{ID: "a", Name: "Film.2020.ITA.720p.BluRay.x264-GRP", Seeders: 500},
		{ID: "b", Name: "Film.2020.ITA.1080p.WEBRip.x264-GRP", Seeders: 50},
		{ID: "c", Name: "Film.2020.ITA.1080p.WEB-DL.x264-GRP", Seeders: 10},
		{ID: "d", Name: "Film.2020.ITA.1080p.WEB-DL.x264-OTHER", Seeders: 20},
		{ID: "e", Name: "Film.2020.ITA.1080p.BluRay.x264-GRP", Seeders: 1},
		{ID: "f", Name: "Film.2020.ITA.2160p.WEBRip.x265-GRP", Seeders: 2},
		{ID: "g", Name: "Film.2020.ITA.1080p.BluRay.x265-GRP", Seeders: 3},
		{ID: "h", Name: "Film.2020.ENG.1080p.BluRay.x264-GRP", Seeders: 3},
	}
	ds := p.Rank(cands, "it", nil)
	for i := 1; i < len(ds); i++ {
		if !ds[i].Accepted() {
			break
		}
		if Compare(ds[i-1], ds[i]) > 0 || Compare(ds[i], ds[i-1]) < 0 {
			t.Errorf("Compare disagrees with RankTarget order at %d: %s before %s", i, ds[i-1].Name, ds[i].Name)
		}
	}
	for _, a := range ds {
		if Compare(a, a) != 0 {
			t.Errorf("Compare(%s, itself) != 0", a.Name)
		}
	}
}

// Three choices (message 466), with real names, sizes and seeders
// and the lengths of TMDB.
var (
	bluesBrothers = []Candidate{
		{ID: "bluray264", Name: "The Blues Brothers (BDrip 1080p ENG-ITA DTS) Multisub x264 blura", Size: gibs(8.0), Seeders: 21},
		{ID: "moncrew265", Name: "The Blues Brothers Extended (1980) AC3 2.0 ITA 5.1 ENG 1080p H265 sub ita.eng Sp33dy94 MONCrew", Size: gibs(3.6), Seeders: 54},
		{ID: "bluray720", Name: "The Blues Brothers 1980 720p x264 Esub BDRip Italian Hindi English GOPISAHI", Size: gibs(0.9), Seeders: 4},
	}
	mononoke = []Candidate{
		{ID: "bluray264", Name: "Princess.Mononoke.1997.1080p.BluRay.ENG.LATINO.HINDI.ITA.JAP.DDP5.1.H264-BTM", Size: gibs(16.9), Seeders: 66},
		{ID: "webrip265", Name: "Principessa Mononoke (1997) WEBRip 1080p HEVC AC3 ITA ENG SUB ITA ENG - Lullozzo", Size: gibs(2.8), Seeders: 1},
		{ID: "stress", Name: "Principessa Mononoke (1997) [BluRay.1080p.x264.AC3.ITA.Buena.Vista.ITA.Lucky.Red.FLAC.JAP.ENG.Subs.Ita.Eng] by stress.mkv", Size: gibs(22.3), Seeders: 1},
	}
	wakeUp = []Candidate{
		{ID: "nahom", Name: "Wake Up Dead Man A Knives Out Mystery 2025 4K HDR DV 2160p WEBDL Ita Eng x265 NAHOM", Size: gibs(20.9), Seeders: 173},
		{ID: "moncrew", Name: "Wake Up Dead Man A Knives Out Mystery 2025 2160p H265 HDR10 DV iTA EnG DDP Atmos Sub iTA EnG-MONCrew", Size: gibs(8.6), Seeders: 153},
		{ID: "cyber", Name: "Wake Up Dead Man Knives Out 2025 iTA ENG WEBDL 2160p HEVC HDR x265 CYBER mkv", Size: gibs(22.2), Seeders: 53},
	}
)

// Rule 1 of message 466: the codec before the source. The Blues Brothers:
// the x265 without a source (MONCrew, 3.6 GiB) before the Bluray x264
// (8.0 GiB), both within the limit; before, the Bluray band went first.
func TestRankCodecBeforeSourceBluesBrothers(t *testing.T) {
	p := defaultProfileT(t)
	ds := p.RankTarget(bluesBrothers, Target{Minutes: 133})
	if got := rankedIDs(ds); got != "moncrew265 bluray264 bluray720" {
		t.Errorf("order = %s, want moncrew265 bluray264 bluray720", got)
	}
}

// Rule 1 alone, Princess Mononoke as a title not of animation: the WEBRip
// HEVC (2.8 GiB, 1 seeder) before the Bluray H.264 (16.9 GiB, within the
// 17.9 GiB of H.264, 66 seeders).
func TestRankCodecBeforeSourceMononoke(t *testing.T) {
	p := eightGiBProfileT(t)
	ds := p.RankTarget(mononoke, Target{Minutes: 134})
	if ds[1].OverLimit || ds[1].AnimationLimit {
		t.Fatalf("without animation the Bluray is within %.1f GiB", ds[1].Limit)
	}
	if got := rankedIDs(ds); got != "webrip265 bluray264 stress" {
		t.Errorf("order = %s, want webrip265 bluray264 stress", got)
	}
}

// Rule 3 alone: the limit of Princess Mononoke, a title of animation, is
// halved after the codec factor (8 × 0.5 × 134/60 ≈ 8.9 GiB for H.264,
// × 0.65 ≈ 5.8 GiB for HEVC): the Bluray H.264 of 16.9 GiB goes over it and
// the WEBRip HEVC of 2.8 stays within. Checked on the limits, so that the
// codec step does not decide.
func TestAnimationLimitMononoke(t *testing.T) {
	p := eightGiBProfileT(t)
	ds := p.RankTarget(mononoke, Target{Minutes: 134, Animation: true})
	byID := map[string]Decision{}
	for _, d := range ds {
		byID[d.ID] = d
	}
	b, w := byID["bluray264"], byID["webrip265"]
	if !b.OverLimit || !b.AnimationLimit || math.Abs(b.Limit-8*0.5*134/60) > 0.01 {
		t.Errorf("Bluray: over %v, animation %v, limit %.2f; want over, animation, 8.93", b.OverLimit, b.AnimationLimit, b.Limit)
	}
	if w.OverLimit || !w.AnimationLimit || math.Abs(w.Limit-8*0.65*0.5*134/60) > 0.01 {
		t.Errorf("WEBRip: over %v, animation %v, limit %.2f; want within, animation, 5.81", w.OverLimit, w.AnimationLimit, w.Limit)
	}
	if got := rankedIDs(ds); got != "webrip265 bluray264 stress" {
		t.Errorf("order = %s, want webrip265 bluray264 stress", got)
	}
}

// Rule 2 of message 466: a release without a source ranks as a WEB-DL of
// its resolution. With the default bands it already did (deviation 7), so
// Wake Up Dead Man does not change: WEB-DL and the MONCrew without a source
// are both HEVC 2160p within the limit, and the seeders decide (173
// against 153).
func TestRankUnknownSourceAsWebDLWakeUp(t *testing.T) {
	p := defaultProfileT(t)
	ds := p.RankTarget(wakeUp, Target{Minutes: 144})
	if got := rankedIDs(ds); got != "nahom moncrew cyber" {
		t.Errorf("order = %s, want nahom moncrew cyber", got)
	}
	if ds[0].bandRank != ds[1].bandRank {
		t.Errorf("WEB-DL band %d, unknown source band %d: want the same", ds[0].bandRank, ds[1].bandRank)
	}
	if !ds[1].UnknownSource {
		t.Error("the MONCrew is not marked as an unknown source")
	}
}

// A title of animation without an HEVC within the limit: the H.264 within
// it goes first, and the one over it only if nothing else is left.
func TestAnimationWithoutHEVCWithinTheLimit(t *testing.T) {
	p := eightGiBProfileT(t)
	t120 := Target{Minutes: 120, Animation: true} // H.264 1080p: 8 GiB, HEVC 5.2
	ds := p.RankTarget([]Candidate{
		{ID: "hevc-over", Name: "Film.2020.ITA.1080p.WEB-DL.x265-A", Size: gibs(7), Seeders: 500},
		{ID: "h264-over", Name: "Film.2020.ITA.1080p.BluRay.x264-B", Size: gibs(12), Seeders: 900},
		{ID: "h264-within", Name: "Film.2020.ITA.1080p.WEB-DL.x264-C", Size: gibs(6), Seeders: 3},
	}, t120)
	if got := rankedIDs(ds); got != "h264-within hevc-over h264-over" {
		t.Errorf("order = %s, want h264-within hevc-over h264-over", got)
	}
	ds = p.RankTarget([]Candidate{
		{ID: "h264-over", Name: "Film.2020.ITA.1080p.BluRay.x264-B", Size: gibs(12), Seeders: 900},
	}, t120)
	if !ds[0].Accepted() || !ds[0].OverLimit {
		t.Errorf("alone, the one over the limit is accepted (%v) and over it (%v): want both", ds[0].Accepted(), ds[0].OverLimit)
	}
}

// A show of animation: the reduced limit is per episode, also for a season
// pack.
func TestAnimationLimitPerEpisode(t *testing.T) {
	p := eightGiBProfileT(t)
	tg := Target{Minutes: 24, Episodes: 10, Animation: true} // H.264 1080p: 8 × 0.4 × 0.5 = 1.6 GiB an episode
	ds := p.RankTarget([]Candidate{
		{ID: "pack", Name: "Serie.S01.ITA.1080p.WEB-DL.x264-A", Size: gibs(20), Seeders: 50},
		{ID: "ep", Name: "Serie.S01E01.ITA.1080p.WEB-DL.x264-A", Size: gibs(1.5), Seeders: 5},
	}, tg)
	byID := map[string]Decision{}
	for _, d := range ds {
		byID[d.ID] = d
	}
	if d := byID["pack"]; !d.OverLimit || math.Abs(d.PerUnitGiB-2) > 0.01 || math.Abs(d.Limit-1.6) > 0.01 {
		t.Errorf("pack: over %v, %.2f GiB an episode against %.2f; want over, 2 against 1.6", d.OverLimit, d.PerUnitGiB, d.Limit)
	}
	if d := byID["ep"]; d.OverLimit {
		t.Errorf("episode of 1.5 GiB over %.2f", d.Limit)
	}
	tg.Animation = false
	if d := p.RankTarget([]Candidate{{Name: "Serie.S01.ITA.1080p.WEB-DL.x264-A", Size: gibs(20), Seeders: 50}}, tg)[0]; d.OverLimit || d.AnimationLimit {
		t.Errorf("not animation: the pack of 2 GiB an episode is over %.2f", d.Limit)
	}
}

// A title without genres read is not of animation: the limit is the one of
// before, and without the key the factor is 1 for animation too.
func TestAnimationNoGenresAndNoKey(t *testing.T) {
	p := eightGiBProfileT(t)
	if d := p.RankTarget(mononoke[:1], Target{Minutes: 134})[0]; d.AnimationLimit || d.OverLimit {
		t.Errorf("no genres: limit %.1f, animation %v, over %v", d.Limit, d.AnimationLimit, d.OverLimit)
	}
	q, err := Parse([]byte(`{"qualities": ["Bluray-1080p"], "customFormats": [], "sizeLimits": {"gbPerHour": {"1080": 8}}}`), 0)
	if err != nil {
		t.Fatal(err)
	}
	if d := q.RankTarget(mononoke[:1], Target{Minutes: 134, Animation: true})[0]; d.AnimationLimit || d.OverLimit {
		t.Errorf("no animationFactor: limit %.1f, animation %v, over %v", d.Limit, d.AnimationLimit, d.OverLimit)
	}
	for _, bad := range []string{`0`, `-1`} {
		if _, err := Parse([]byte(`{"qualities": ["Bluray-1080p"], "customFormats": [], "sizeLimits": {"animationFactor": `+bad+`}}`), 0); err == nil {
			t.Errorf("animationFactor %s accepted", bad)
		}
	}
}

// The tiers of message 652: nothing goes below 1080p because of the weight.
// The limits are those of a movie of two hours: 10.06 GiB for a 1080p in H.264,
// 5.03 for a 720p, 20.43 for a 2160p in H.265.
func TestTiers(t *testing.T) {
	t.Parallel()
	p := *defaultProfileT(t)
	p.AllowSD = true
	const in4K, over4K = "Film.2020.ITA.2160p.WEB-DL.x265-IN", "Film.2020.ITA.2160p.WEB-DL.x265-OVER"
	const inFHD, overFHD = "Film.2020.ITA.1080p.WEB-DL.x264-IN", "Film.2020.ITA.1080p.WEB-DL.x264-OVER"
	const inHD, overHD = "Film.2020.ITA.720p.WEB-DL.x264-IN", "Film.2020.ITA.720p.WEB-DL.x264-OVER"
	const unknown = "Film.2020.ITA.WEB-DL.x264-NONE"
	size := map[string]float64{in4K: 20.43, over4K: 20.44, inFHD: 10.05, overFHD: 10.06, inHD: 4.5, overHD: 5.04, unknown: 1}
	want := []string{in4K, inFHD, over4K, overFHD, inHD, unknown, overHD}
	for i, better := range want {
		for _, worse := range want[i+1:] {
			for _, names := range [][]string{{better, worse}, {worse, better}} {
				var cands []Candidate
				for n, name := range names {
					cands = append(cands, Candidate{ID: name, Name: name, Size: gibs(size[name]), Seeders: 5 + 90*n})
				}
				ds := p.RankTarget(cands, Target{Minutes: 120})
				if ds[0].Name != better || !ds[1].Accepted() || Compare(ds[0], ds[1]) >= 0 {
					t.Errorf("%s before %s", ds[0].Name, ds[1].Name)
				}
			}
		}
	}
	// The case of the message: a 720p of 4.5 GiB against a 1080p of 12.
	if ds := p.RankTarget([]Candidate{{ID: "a", Name: inHD, Size: gibs(4.5), Seeders: 99}, {ID: "b", Name: overFHD, Size: gibs(12), Seeders: 1}}, Target{Minutes: 120}); ds[0].ID != "b" || !ds[0].OverLimit {
		t.Errorf("the 720p was chosen: %+v", ds[0])
	}
}
