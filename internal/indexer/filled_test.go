package indexer

import "testing"

// A copy that lacks a field takes it from another of the same torrent: the
// one with the most seeders without a size must not hide the size known.
func TestMergeFillsWhatACopyLacks(t *testing.T) {
	h := "00112233445566778899aabbccddeeff00112233"
	a := Release{Indexer: "A", Title: "Film", InfoHash: h, Seeders: 9, NoCategory: true}
	b := Release{Indexer: "B", Title: "Film", InfoHash: h, Size: 5, NoSeeders: true, Categories: []int{2000}}
	for _, rs := range [][]Release{{a, b}, {b, a}} {
		got := Dedup(rs)
		if len(got) != 1 || got[0].Size != 5 || got[0].Seeders != 9 || got[0].NoSeeders || got[0].NoCategory || len(got[0].Categories) != 1 {
			t.Errorf("merged = %+v", got)
		}
	}
	a.Seeders, a.NoSeeders = 0, true
	if got := Dedup([]Release{a, b}); !got[0].NoSeeders {
		t.Errorf("no copy has the seeders, want them unknown: %+v", got)
	}
}
