package indexer

import (
	"slices"
	"testing"
)

// The titles of one torrent a merge leaves out go with the one it keeps
// (message 500): one release for each title, with its links and its indexer,
// after one merge (a source alone) and after a second one (both sources).
func TestMergeKeepsTheOtherTitles(t *testing.T) {
	three, nine := 3, 9
	corallo := Release{Indexer: "Corallo", Title: "Film ITA", InfoHash: hashA, DownloadURL: "http://prowlarr.example/ita", Size: 100, Seeders: 3, Leechers: &nine}
	coralloIn := Release{Indexer: "Corallo" + EmbeddedSuffix, Title: "Film ITA", InfoHash: hashA, DownloadURL: "sigillato", Size: 90, Seeders: 2}
	leet := Release{Indexer: "Leet", Title: "Film", InfoHash: hashA, DownloadURL: "http://prowlarr.example/eng", Size: 101, Seeders: 230, Leechers: &three}
	same := Release{Indexer: "Terzo", Title: "Film ITA", InfoHash: hashA, Seeders: 1}

	once := Merge([]Release{corallo, coralloIn, leet, same}, nil)
	twice := Merge(append(Dedup([]Release{corallo, leet, same}), Dedup([]Release{coralloIn})...), nil)
	for name, got := range map[string][]Release{"one merge": once, "two merges": twice} {
		if len(got) != 1 || got[0].Title != "Film" || got[0].Indexer != "Leet" || got[0].Seeders != 230 {
			t.Fatalf("%s: kept %+v, want the title with the most seeders", name, got)
		}
		if len(got[0].Others) != 1 {
			t.Fatalf("%s: others %+v, want the other title once", name, got[0].Others)
		}
		names := got[0].Names()
		if len(names) != 2 || names[0].Title != "Film" || names[0].Others != nil {
			t.Fatalf("%s: names %+v", name, names)
		}
		o := names[1]
		if o.Title != "Film ITA" || o.Indexer != "Corallo" || o.DownloadURL != corallo.DownloadURL || o.Others != nil {
			t.Errorf("%s: other title %+v, want the one of its own indexer with its link", name, o)
		}
		if o.Seeders != 230 || o.Leechers == nil || *o.Leechers != 9 || *names[0].Leechers != 9 {
			t.Errorf("%s: counts of the other title %d, %v: want the highest of the group", name, o.Seeders, o.Leechers)
		}
		if o.Size != 90 || o.Twin == nil || o.Twin.DownloadURL != "sigillato" {
			t.Errorf("%s: size %d and twin %+v, want the ones of its integrated copy", name, o.Size, o.Twin)
		}
		also := slices.Clone(o.AlsoOn)
		slices.Sort(also)
		if !slices.Equal(also, []string{"Corallo" + EmbeddedSuffix, "Leet", "Terzo"}) {
			t.Errorf("%s: also on %q", name, also)
		}
	}
	if one := Merge([]Release{corallo, same}, nil); one[0].Others != nil || len(one[0].Names()) != 1 {
		t.Errorf("one title: others %+v", one[0].Others)
	}
}

// The path of a page is one however it is written (message 500): the same
// page of a site comes with «(2025)» from one source and «%282025%29» from
// the other.
func TestSamePageWithTheDecodedPath(t *testing.T) {
	rel := func(ix, page string) Release { return Release{Indexer: ix, Details: page} }
	a := rel("Uno", "https://uno.example/Film-(2025)-1080p-torrent-1.html")
	if !SamePage(a, rel("Uno"+EmbeddedSuffix, "https://uno.example/Film-%282025%29-1080p-torrent-1.html")) {
		t.Error("the path written with escapes is another page")
	}
	for _, page := range []string{"https://uno.example/Film-(2025)-1080p-torrent-2.html", "https://uno.example/Film-(2025)-1080p-torrent-1.html?id=1"} {
		if SamePage(a, rel("Uno", page)) {
			t.Errorf("%s is the same page", page)
		}
	}
	// A question mark written in the path is not a query.
	if SamePage(rel("Uno", "https://uno.example/a%3Fid=1"), rel("Uno", "https://uno.example/a?id=1")) {
		t.Error("a path with a question mark is a page with a query")
	}
}
