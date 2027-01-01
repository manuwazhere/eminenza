package scoring

import (
	"slices"
	"testing"
)

// The order for a title marked 2160p: 2160p within the limit, 2160p over it from
// the lightest, then the four tiers of message 652.
func TestTheOrderOfATitleMarked2160(t *testing.T) {
	p := defaultProfileT(t)
	gib := func(n float64) int64 { return int64(n * (1 << 30)) }
	names := []Candidate{
		{ID: "1080", Name: "Film.2020.ITA.1080p.WEB-DL.x264-A", Size: gib(8), Seeders: 90},
		{ID: "720", Name: "Film.2020.ITA.720p.WEB-DL.x264-A", Size: gib(3), Seeders: 90},
		{ID: "1080over", Name: "Film.2020.ITA.1080p.WEB-DL.x264-B", Size: gib(14), Seeders: 90},
		{ID: "2160heavy", Name: "Film.2020.ITA.2160p.BluRay.x265-A", Size: gib(60), Seeders: 90},
		{ID: "2160light", Name: "Film.2020.ITA.2160p.WEB-DL.x265-A", Size: gib(30), Seeders: 9},
		{ID: "2160", Name: "Film.2020.ITA.2160p.WEB-DL.x265-B", Size: gib(18), Seeders: 9},
	}
	for _, c := range []struct {
		prefer int
		want   []string
	}{
		{0, []string{"2160", "1080", "2160heavy", "2160light", "1080over", "720"}},
		{2160, []string{"2160", "2160light", "2160heavy", "1080", "1080over", "720"}},
	} {
		var got []string
		for _, d := range p.RankTarget(names, Target{Original: "en", Minutes: 120, Prefer: c.prefer}) {
			got = append(got, d.ID)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("prefer %d: %v, want %v", c.prefer, got, c.want)
		}
	}
}

func TestQualities(t *testing.T) {
	for s, want := range map[string]int{"": 0, "auto": 0, "1080p": 1080, "2160p": 2160} {
		if q, err := ParseQuality(s); err != nil || q != want {
			t.Errorf("%q: %d, %v", s, q, err)
		}
	}
	if _, err := ParseQuality("720p"); err == nil {
		t.Error("720p accepted")
	}
	if PreferOf(Quality1080) != 0 || PreferOf(Quality2160) != 2160 {
		t.Error("only 2160p goes before the limit")
	}
	for want, note := range map[string]string{
		"2160p: per questa serie il massimo è 1080p": OverMaxNote(2160, 1080, true, true),
		"2160p: per questo film il massimo è 1080p":  OverMaxNote(2160, 1080, false, true),
		"2160p: per le serie il massimo è 1080p":     OverMaxNote(2160, 1080, true, false),
	} {
		if note != want {
			t.Errorf("%q, want %q", note, want)
		}
	}
}
