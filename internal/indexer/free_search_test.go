package indexer

import "testing"

// A free search (the page «Cerca torrent») is a Query with the text as its
// only title: one `t=search q=text` for each indexer, whatever the indexer
// can do with ids, and never a second query.
func TestPlanFreeSearchIsOneTextQuery(t *testing.T) {
	full := caps{
		movie: mode{true, map[string]bool{"q": true, "imdbid": true, "tmdbid": true}},
		tv:    mode{true, map[string]bool{"q": true, "season": true, "ep": true, "tvdbid": true}},
	}
	for name, c := range map[string]caps{"full": full, "none": {}} {
		got := plan(Query{Titles: []string{"ubuntu 24.04"}}, c)
		if len(got) != 1 || got[0].Encode() != "q=ubuntu+24.04&t=search" {
			t.Errorf("%s: plan = %v, want the one text search", name, got)
		}
	}
}
