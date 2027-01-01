package search

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/scoring"
)

func profile(t *testing.T) *scoring.Profile {
	t.Helper()
	p, err := scoring.Load("", 1)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func reasonOf(r Report, title string) string {
	for _, u := range r.Unmatched {
		if u.Title == title {
			return u.Reason
		}
	}
	return ""
}

func acceptedTitles(r Report) []string {
	var out []string
	for _, d := range r.Decisions {
		if d.Accepted() {
			out = append(out, d.Name)
		}
	}
	return out
}

func TestSeasonSearchPartialPack(t *testing.T) {
	const gib = 1 << 30
	rels := []indexer.Release{
		{Title: "Fake.Show.S01E01-E06.ITA.1080p.WEB-DL.x264-GRP", InfoHash: "a", Size: 20 * gib},
		{Title: "Fake.Show.S01E01-E10.ITA.1080p.WEB-DL.x264-ALL", InfoHash: "b", Size: 40 * gib},
		{Title: "Fake.Show.S01.ITA.1080p.WEB-DL.x264-PCK", InfoHash: "c", Size: 40 * gib},
		{Title: "Fake.Show.S01E03.ITA.1080p.WEB-DL.x264-ONE", InfoHash: "d", Size: 4 * gib},
		{Title: "Fake.Show.S02.ITA.1080p.WEB-DL.x264-S2", InfoHash: "e", Size: 40 * gib},
	}
	q := indexer.Query{TV: true, Season: 1}
	r := Evaluate(rels, []string{"Fake Show"}, "en", q, profile(t), Options{SeasonEpisodes: 10, Runtime: 50})

	if got := reasonOf(r, rels[0].Title); got != "pacchetto parziale (6 di 10 episodi)" {
		t.Errorf("6 of 10 episodes: reason %q", got)
	}
	// Every episode written out is as good as a pack.
	got := acceptedTitles(r)
	if len(got) != 2 || !strings.Contains(strings.Join(got, " "), "ALL") || !strings.Contains(strings.Join(got, " "), "PCK") {
		t.Errorf("accepted = %v, want the E01-E10 and the S01 packs", got)
	}
	if reasonOf(r, rels[3].Title) == "" || reasonOf(r, rels[4].Title) == "" {
		t.Errorf("a single episode and another season must be filtered: %+v", r.Unmatched)
	}

	// Without the episode count the total is unknown.
	r = Evaluate(rels[:1], []string{"Fake Show"}, "en", q, profile(t), Options{})
	if got := reasonOf(r, rels[0].Title); got != "pacchetto parziale (6 di ? episodi)" {
		t.Errorf("unknown total: reason %q", got)
	}
}

// Asking for one episode, a multi-episode release holding it is fine.
func TestEpisodeSearchMultiEpisodeRelease(t *testing.T) {
	rels := []indexer.Release{{Title: "Fake.Show.S01E01E02.ITA.1080p.WEB-DL.x264-GRP", InfoHash: "a", Size: 6 << 30}}
	for _, ep := range []int{1, 2} {
		r := Evaluate(rels, []string{"Fake Show"}, "en", indexer.Query{TV: true, Season: 1, Episode: ep}, profile(t), Options{})
		if len(acceptedTitles(r)) != 1 {
			t.Errorf("episode %d: %+v", ep, r.Unmatched)
		}
	}
	r := Evaluate(rels, []string{"Fake Show"}, "en", indexer.Query{TV: true, Season: 1, Episode: 3}, profile(t), Options{})
	if len(acceptedTitles(r)) != 0 {
		t.Error("episode 3 is not in the release")
	}
}

func TestEvaluateExcludedAndSizeLimit(t *testing.T) {
	const gib = 1 << 30
	rels := []indexer.Release{
		{Title: "Heat.1995.ITA.1080p.BluRay.x264-AAA", InfoHash: "a", Size: 12 * gib, Seeders: 9},
		{Title: "Heat.1995.ITA.1080p.BluRay.x264-BBB", InfoHash: "b", Size: 30 * gib, Seeders: 99},
		{Title: "Heat.1995.ITA.1080p.BluRay.x264-CCC", InfoHash: "c", Size: 8 * gib, Seeders: 1},
	}
	// 170 minutes: 8 * 170/60 = 22.7 GiB for H.264 at 1080p.
	r := Evaluate(rels, []string{"Heat"}, "en", indexer.Query{Year: 1995}, profile(t), Options{Runtime: 170, Excluded: map[string]bool{"a": true}})
	got := acceptedTitles(r)
	if len(got) != 2 || !strings.HasSuffix(got[0], "CCC") || !strings.HasSuffix(got[1], "BBB") {
		t.Errorf("accepted = %v, want the one within the limit first, the over-limit one last, the excluded one out", got)
	}
	if !r.Decisions[1].OverLimit || r.Decisions[0].OverLimit {
		t.Errorf("limits: %+v", r.Decisions)
	}
	if r.Decisions[2].Reject != scoring.RejectedExcluded {
		t.Errorf("excluded release: %+v", r.Decisions[2])
	}
}

// A pack of several seasons is left out with its reason, whichever of its
// seasons is searched, as a season or as an episode; it is never sized
// against the episodes of one season. Packs of one season are untouched.
func TestMultiSeasonPackDiscarded(t *testing.T) {
	const gib = 1 << 30
	multi := []string{
		"Fleabag.S01 02.ITA.MULTI.1080p.BluRay.x264-MeM",
		"Fleabag.S01 S02.COMPLETE.SERIES.1080p.Bluray.x265-HiQVE",
		"Fleabag (2016) Season 1 2 S01 S02 (1080p BluRay x265 HEVC 10bit AAC 2.0 RZeroX) [QxR]",
		"Fleabag(2016-19)S01-S02.1080p.AMZN.WEB-DL.HEVC-DD+5.1-KIN",
		"Fleabag (2016) S01-2 S01-S02 (1080p BluRay x265 HEVC 10bit",
		"Fleabag.S01-S02(2016-19)1080p.AMZN.WEB-DL.HEVC-DD+5.1-KIN",
	}
	var rels []indexer.Release
	for i, title := range multi {
		rels = append(rels, indexer.Release{Title: title, InfoHash: fmt.Sprint("m", i), Size: 25 * gib})
	}
	one := indexer.Release{Title: "Fleabag.S01.ITA.1080p.BluRay.x264-ONE", InfoHash: "one", Size: 12 * gib}
	part := indexer.Release{Title: "Fleabag.S01E01-E03.ITA.1080p.BluRay.x264-PART", InfoHash: "part", Size: 6 * gib}
	ep := indexer.Release{Title: "Fleabag.S01E01.ITA.1080p.BluRay.x264-EP", InfoHash: "ep", Size: 2 * gib}
	rels = append(rels, one, part, ep)

	for _, q := range []indexer.Query{{TV: true, Season: 1}, {TV: true, Season: 2}, {TV: true, Season: 1, Episode: 1}} {
		r := Evaluate(rels, []string{"Fleabag"}, "en", q, profile(t), Options{SeasonEpisodes: 6, Runtime: 25})
		for _, title := range multi {
			reason := reasonOf(r, title)
			if !strings.HasPrefix(reason, "pacchetto di più stagioni (S01-S02)") || !strings.HasSuffix(reason, "non supportato") {
				t.Errorf("S%d E%d: %q: reason %q", q.Season, q.Episode, title, reason)
			}
		}
		for _, got := range acceptedTitles(r) {
			if slices.Contains(multi, got) {
				t.Errorf("S%d E%d: %q accepted", q.Season, q.Episode, got)
			}
		}
	}
	// The packs of one season and the episodes behave as before.
	r := Evaluate(rels, []string{"Fleabag"}, "en", indexer.Query{TV: true, Season: 1}, profile(t), Options{SeasonEpisodes: 6, Runtime: 25})
	if got := acceptedTitles(r); len(got) != 1 || got[0] != one.Title {
		t.Errorf("season search accepted %v, want only the S01 pack", got)
	}
	if reason := reasonOf(r, part.Title); reason != "pacchetto parziale (3 di 6 episodi)" {
		t.Errorf("partial pack: %q", reason)
	}
	r = Evaluate(rels, []string{"Fleabag"}, "en", indexer.Query{TV: true, Season: 1, Episode: 1}, profile(t), Options{SeasonEpisodes: 6, Runtime: 25})
	if got := acceptedTitles(r); len(got) != 3 {
		t.Errorf("episode search accepted %v, want the S01 pack, E01-E03 and E01", got)
	}
}

// Packs named with the word for the season ("Season 01", "Stagione 1", D47)
// are read as a pack of that season and accepted for it, and only for it.
func TestSeasonWordPacksAccepted(t *testing.T) {
	const gib = 1 << 30
	rels := []indexer.Release{
		{Title: "Agatha All Along Season 01 ITA ENG 1080p WEB-DL x265-GRP", InfoHash: "a", Size: 20 * gib},
		{Title: "Agatha All Along Stagione 1 ITA 1080p WEB-DL x264-GRP", InfoHash: "b", Size: 20 * gib},
		{Title: "Agatha All Along Stagione 2 ITA 1080p WEB-DL x264-GRP", InfoHash: "c", Size: 20 * gib},
	}
	r := Evaluate(rels, []string{"Agatha All Along"}, "en", indexer.Query{TV: true, Season: 1}, profile(t), Options{SeasonEpisodes: 9, Runtime: 45})
	got := acceptedTitles(r)
	if len(got) != 2 || !slices.Contains(got, rels[0].Title) || !slices.Contains(got, rels[1].Title) {
		t.Errorf("accepted = %v, want the Season 01 and the Stagione 1 packs", got)
	}
	if reason := reasonOf(r, rels[2].Title); reason != "contiene S02, cercato S01" {
		t.Errorf("Stagione 2 for season 1: reason %q", reason)
	}
}
