package requests

import (
	"testing"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/search"
	"github.com/manuwazhere/eminenza/internal/store"
)

func maxProfile(t *testing.T) *scoring.Profile {
	t.Helper()
	p, err := scoring.Load("", 1)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// Above the maximum a release is refused, with its score, after the others; one
// already refused keeps its reason, and a name with no resolution is not above.
func TestTheSearchHoldsToTheMaximum(t *testing.T) {
	t.Parallel()
	rel := func(title string) indexer.Release {
		return indexer.Release{Title: title, GUID: title, Size: 3 << 30, Seeders: 5, Categories: []int{5000}}
	}
	rels := []indexer.Release{rel("Serie.S01.2160p.WEB-DL.x265.ITA-A"), rel("Serie.S01.1080p.WEB-DL.x265.ITA-B"), rel("Serie.S01.2160p.WEB-DL.x265.FRENCH-C")}
	codes := func(most int) (out string) {
		p := maxProfile(t)
		for _, d := range search.Evaluate(rels, []string{"Serie"}, "en", indexer.Query{TV: true, Season: 1}, p, search.Options{MaxResolution: most, SeasonEpisodes: 3}).Decisions {
			out += d.Name[len(d.Name)-1:] + ":" + d.RejectCode() + " "
			if d.RejectCode() == scoring.CodeOverMax && (d.RejectNote() != "2160p: per le serie il massimo è 1080p" || d.Score <= 0) {
				t.Errorf("%s: %q, score %d", d.Name, d.RejectNote(), d.Score)
			}
		}
		return out
	}
	if got := codes(2160); got != "A: B: C:score_non_ita " {
		t.Errorf("2160p: %s", got)
	}
	if got := codes(1080); got != "B: A:over_max C:score_non_ita " {
		t.Errorf("1080p: %s", got)
	}
}

// A saved list of before the change is read with the maximum of now, and the
// list of the caller does not change.
func TestASavedListHasTheMaximumOfNow(t *testing.T) {
	t.Parallel()
	found := []store.FoundRelease{{Title: "Film.2020.2160p.ITA", Status: store.FoundAccepted}, {Title: "Film.2020.ITA", Status: store.FoundAccepted},
		{Title: "Film.2020.2160p.FRENCH", Status: store.FoundRejected, Reason: "altro"}}
	got := OverMax(found, 1080, store.Request{Kind: "movie"})
	if got[0].Status != store.FoundRejected || got[0].Reason != "2160p: per i film il massimo è 1080p" || got[0].ReasonCode != scoring.CodeOverMax ||
		got[1].Status != store.FoundAccepted || got[2].Reason != "altro" {
		t.Errorf("got %+v", got)
	}
	if found[0].Status != store.FoundAccepted {
		t.Error("the list of the caller changed")
	}
}

// What there is keeps its value whatever the maximum: a 2160p download is still
// accepted by the profile of today, so nothing smaller takes its place.
func TestWhatThereIsDoesNotKnowTheMaximum(t *testing.T) {
	t.Parallel()
	for _, title := range []string{"Serie.S01E02.2160p.WEB-DL.x265.ITA-A", "Serie.S01.2160p.WEB-DL.x265.ITA-A"} {
		if d := decideToday(maxProfile(t), scoring.Target{Episodes: 3}, store.Grab{Title: title, Size: 3 << 30}); !d.Accepted() {
			t.Errorf("%s: %s", title, d.RejectReason())
		}
	}
}
