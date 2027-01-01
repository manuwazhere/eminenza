package requests

import (
	"testing"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/search"
)

// The rows a search saves keep the leechers of each release as its indexer
// gave them (message 483): the accepted, the rejected and the ones the
// filters left out; nil when the indexer did not give them.
func TestFoundRowsKeepTheLeechers(t *testing.T) {
	p, err := scoring.Load("", 1)
	if err != nil {
		t.Fatal(err)
	}
	n := func(v int) *int { return &v }
	rel := func(title, hash string, leechers *int) indexer.Release {
		return indexer.Release{Indexer: "Alfa", Title: title, InfoHash: hash, Size: 2 << 30, Seeders: 9, Leechers: leechers}
	}
	rels := []indexer.Release{
		rel("Heat.1995.iTALiAN.1080p.WEB-DL.x264-OK", "1111111111111111111111111111111111111111", n(4)),
		rel("Heat.1995.1080p.WEB-DL.ENG.x264-ENG", "2222222222222222222222222222222222222222", n(0)),
		rel("Ronin.1998.iTALiAN.1080p.WEB-DL.x264-ALTRO", "3333333333333333333333333333333333333333", n(17)),
		rel("Heat.1995.iTALiAN.720p.WEB-DL.x264-NO", "4444444444444444444444444444444444444444", nil),
	}
	rep := search.Evaluate(rels, []string{"Heat"}, "en", indexer.Query{Year: 1995}, p, search.Options{})
	rows := foundOf(1, 0, 0, rep)
	want := map[string]*int{}
	for _, r := range rels {
		want[r.Title] = r.Leechers
	}
	status := map[string]bool{}
	for _, f := range rows {
		status[f.Status] = true
		w := want[f.Title]
		if (f.Leechers == nil) != (w == nil) || w != nil && *f.Leechers != *w {
			t.Errorf("%s (%s): leechers %v, want %v", f.Title, f.Status, f.Leechers, w)
		}
	}
	if len(rows) != len(rels) || len(status) != 3 {
		t.Errorf("rows %+v: want the four, accepted, rejected and filtered", rows)
	}
}
