package scoring

import "testing"

// RejectCode gives one stable word per rejection, splitting a score with
// non-ITA from another score and a pirated source from another source; it
// is empty for an accepted release (message 426, B-a).
func TestRejectCodeOfEveryRejection(t *testing.T) {
	p := defaultProfileT(t)
	p.MinSeeders = 3
	p.AllowRemux, p.MaxRemuxGB = true, 50
	const gib = 1 << 30
	cases := []struct {
		name     string
		cand     Candidate
		excluded bool
		reject   Rejection
		code     string
	}{
		{"accepted", Candidate{Name: "Film.2020.iTALiAN.1080p.WEB-DL.x264", Seeders: 9, Size: 4 * gib}, false, NotRejected, ""},
		{"excluded", Candidate{Name: "Film.2020.iTALiAN.1080p.WEB-DL.x264", Seeders: 9, Size: 4 * gib}, true, RejectedExcluded, "excluded"},
		{"score non-ITA", Candidate{Name: "Film.2020.1080p.WEB-DL.ENG.x264", Seeders: 9, Size: 4 * gib}, false, RejectedScore, "score_non_ita"},
		{"dubbing", Candidate{Name: "Film.2020.iTALiAN.MD.1080p.WEB-DL.x264", Seeders: 9, Size: 4 * gib}, false, RejectedDubbing, "dubbing"},
		{"seeders", Candidate{Name: "Film.2020.iTALiAN.1080p.WEB-DL.x264", Seeders: 2, Size: 4 * gib}, false, RejectedSeeders, "seeders"},
		{"resolution", Candidate{Name: "Film.2020.iTALiAN.480p.WEB-DL.x264", Seeders: 9, Size: gib}, false, RejectedResolution, "resolution"},
		{"source HDTV", Candidate{Name: "Film.2020.iTALiAN.720p.HDTV.x264", Seeders: 9, Size: 2 * gib}, false, RejectedSource, "source"},
		{"source CAM", Candidate{Name: "Film.2020.iTALiAN.1080p.CAM.x264", Seeders: 9, Size: 2 * gib}, false, RejectedSource, "source_pirated"},
		{"remux size", Candidate{Name: "Film.2020.iTALiAN.2160p.UHD.BluRay.REMUX.HEVC", Seeders: 9, Size: 62 * gib}, false, RejectedRemuxSize, "remux_size"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			c.cand.ID = "id"
			tg := Target{Original: "en"}
			if c.excluded {
				tg.Excluded = map[string]bool{"id": true}
			}
			d := p.RankTarget([]Candidate{c.cand}, tg)[0]
			if d.Reject != c.reject || d.RejectCode() != c.code {
				t.Errorf("reject %d (%s), code %q; want %d and %q", d.Reject, d.RejectNote(), d.RejectCode(), c.reject, c.code)
			}
		})
	}
	// A score below the minimum without non-ITA: the minimum raised over ITA.
	p.MinScore = 500
	d := p.RankTarget([]Candidate{{ID: "id", Name: "Film.2020.iTALiAN.1080p.WEB-DL.x264", Seeders: 9, Size: 4 * gib}}, Target{Original: "en"})[0]
	if d.Reject != RejectedScore || d.RejectCode() != "score" {
		t.Errorf("reject %d (%s), code %q; want a score without non-ITA", d.Reject, d.RejectNote(), d.RejectCode())
	}
	// A quality the default profile never gives from a name alone.
	if got := (Decision{Reject: RejectedQuality, Quality: "Remux-1080p"}).RejectCode(); got != "quality" {
		t.Errorf("quality: code %q", got)
	}
	// Every rejection has a code.
	for r := RejectedExcluded; r <= RejectedRemuxSize; r++ {
		if (Decision{Reject: r}).RejectCode() == "" {
			t.Errorf("rejection %d has no code", r)
		}
	}
}
