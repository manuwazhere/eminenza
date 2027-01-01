package requests

import (
	"testing"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/search"
	"github.com/manuwazhere/eminenza/internal/store"
)

// foundOf saves with each row the code of its reason: RejectCode for a
// rejected release, the code of the filter for one left out, none for an
// accepted one (message 426, B-a).
func TestFoundOfSavesTheReasonCode(t *testing.T) {
	p, err := scoring.Load("", 1)
	if err != nil {
		t.Fatal(err)
	}
	const gib = 1 << 30
	rels := []indexer.Release{
		{Title: "Show.S01E01.iTALiAN.1080p.WEB-DL.x264", InfoHash: "a", Size: gib},
		{Title: "Show.S01E01.1080p.WEB-DL.ENG.x264", InfoHash: "b", Size: gib},
		{Title: "Show.S01E01.iTALiAN.720p.HDTV.x264", InfoHash: "c", Size: gib},
		{Title: "Show.S02E03.iTALiAN.1080p.WEB-DL.x264", InfoHash: "d", Size: gib},
	}
	rep := search.Evaluate(rels, []string{"Show"}, "en", indexer.Query{TV: true, Season: 1, Episode: 1}, p, search.Options{})
	want := map[string]struct{ status, code string }{
		rels[0].Title: {store.FoundAccepted, ""},
		rels[1].Title: {store.FoundRejected, "score_non_ita"},
		rels[2].Title: {store.FoundRejected, "source"},
		rels[3].Title: {store.FoundFiltered, string(search.CodeWrongEpisode)},
	}
	got := foundOf(7, 1, 1, rep)
	if len(got) != len(want) {
		t.Fatalf("rows = %+v", got)
	}
	for _, f := range got {
		w := want[f.Title]
		if f.Status != w.status || f.ReasonCode != w.code || (w.code != "") != (f.Reason != "") {
			t.Errorf("%s: %s %q %q, want %s and code %q", f.Title, f.Status, f.Reason, f.ReasonCode, w.status, w.code)
		}
	}
}
