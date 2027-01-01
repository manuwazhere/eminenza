package indexer

import (
	"reflect"
	"testing"
)

func encodePlan(q Query, c caps) []string {
	var got []string
	for _, v := range plan(q, c) {
		got = append(got, v.Encode())
	}
	return got
}

// A special (season 0, episode N) is searched by text with " S00E05" and
// never by id or with the season and ep parameters (some indexers read 0 as
// absent): even an indexer that supports every parameter gets text only.
func TestPlanSpecialIsTextOnlyWithSuffix(t *testing.T) {
	full := caps{
		tv: mode{true, map[string]bool{"q": true, "season": true, "ep": true, "tvdbid": true, "imdbid": true}},
	}
	q := Query{TV: true, Titles: []string{"doctor who", "doctor who 2005"}, IMDbID: "tt0436992", TVDBID: 78804, Season: 0, Episode: 5}
	want := []string{"q=doctor+who+S00E05&t=search", "q=doctor+who+2005+S00E05&t=search"}
	if got := encodePlan(q, full); !reflect.DeepEqual(got, want) {
		t.Errorf("plan = %v, want %v", got, want)
	}
	for _, p := range plan(q, full) {
		if p.Has("season") || p.Has("ep") || p.Has("tvdbid") || p.Has("imdbid") {
			t.Errorf("a special query has id or season parameters: %v", p)
		}
	}
}

// The cap Max lowers the number of searches, never raises it.
func TestPlanSpecialMax(t *testing.T) {
	titles := []string{"t0", "t1", "t2", "t3", "t4", "t5", "t6", "t7"}
	q := Query{TV: true, Titles: titles, Season: 0, Episode: 5}
	if got := len(encodePlan(q, caps{})); got != MaxQueries {
		t.Errorf("without Max: %d searches, want %d", got, MaxQueries)
	}
	q.Max = MaxQueries - 1
	if got := len(encodePlan(q, caps{})); got != MaxQueries-1 {
		t.Errorf("with Max: %d searches, want %d", got, MaxQueries-1)
	}
	q.Max = 99
	if got := len(encodePlan(q, caps{})); got != MaxQueries {
		t.Errorf("Max above the cap: %d searches, want %d", got, MaxQueries)
	}
}

// A Text is searched as it is: one query, no suffix, no ids.
func TestPlanTextIsOneVerbatimQuery(t *testing.T) {
	full := caps{tv: mode{true, map[string]bool{"q": true, "season": true, "ep": true, "tvdbid": true}}}
	q := Query{TV: true, Titles: []string{"doctor who"}, TVDBID: 1, Season: 0, Episode: 5, Text: "  Doctor Who Il Natale  "}
	if got, want := encodePlan(q, full), []string{"q=Doctor+Who+Il+Natale&t=search"}; !reflect.DeepEqual(got, want) {
		t.Errorf("plan = %v, want %v", got, want)
	}
}

// Season 0 without an episode keeps its old meaning (every season): no
// suffix, as before.
func TestPlanSeasonZeroWithoutEpisodeUnchanged(t *testing.T) {
	q := Query{TV: true, Titles: []string{"heat"}}
	if got, want := encodePlan(q, caps{}), []string{"q=heat&t=search"}; !reflect.DeepEqual(got, want) {
		t.Errorf("plan = %v, want %v", got, want)
	}
}
