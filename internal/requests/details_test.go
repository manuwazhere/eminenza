package requests

import (
	"testing"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/search"
)

// The rows a search saves keep the page of each release on its indexer:
// the accepted, the rejected and the ones the filters left out.
func TestFoundRowsKeepThePageOfTheIndexer(t *testing.T) {
	p, err := scoring.Load("", 1)
	if err != nil {
		t.Fatal(err)
	}
	rel := func(title, hash, details string) indexer.Release {
		return indexer.Release{Indexer: "Alfa", Title: title, InfoHash: hash, Size: 2 << 30, Seeders: 9, Details: details}
	}
	rels := []indexer.Release{
		rel("Heat.1995.iTALiAN.1080p.WEB-DL.x264-OK", "1111111111111111111111111111111111111111", "https://alfa.example/torrent/1/"),
		rel("Heat.1995.1080p.WEB-DL.ENG.x264-ENG", "2222222222222222222222222222222222222222", "https://alfa.example/torrent/2/"),
		rel("Ronin.1998.iTALiAN.1080p.WEB-DL.x264-ALTRO", "3333333333333333333333333333333333333333", "http://lime.example/3.html"),
		rel("Heat.1995.iTALiAN.720p.WEB-DL.x264-NO", "4444444444444444444444444444444444444444", ""),
	}
	rep := search.Evaluate(rels, []string{"Heat"}, "en", indexer.Query{Year: 1995}, p, search.Options{})
	rows := foundOf(1, 0, 0, rep)
	want := map[string]string{}
	for _, r := range rels {
		want[r.Title] = r.Details
	}
	status := map[string]bool{}
	for _, f := range rows {
		status[f.Status] = true
		if f.Details != want[f.Title] {
			t.Errorf("%s (%s): link %q, want %q", f.Title, f.Status, f.Details, want[f.Title])
		}
	}
	if len(rows) != len(rels) || len(status) != 3 {
		t.Errorf("rows %+v: want the four, accepted, rejected and filtered", rows)
	}
}
