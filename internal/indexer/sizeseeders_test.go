package indexer

import (
	"context"
	"testing"
)

// gb is a size as Prowlarr converts one written in GiB: the bytes cut.
func gb(v float64) int64 { return int64(v * (1 << 30)) }

func TestSizeWithoutTheSeedersOfTheRow(t *testing.T) {
	for _, tt := range []struct {
		name    string
		size    int64
		seeders int
		want    int64
	}{
		{"3.2 and 193 seeders", gb(3.2193), 193, gb(3.2)},
		{"two digits", gb(2.392), 92, gb(2.3)},
		{"four digits", gb(1.91803), 1803, gb(1.9)},
		{"zero after the tenth is of the seeders", gb(4.0266), 266, gb(4.0)},
		{"the digits of another number of seeders", gb(3.2193), 58, gb(3.2193)},
		{"one digit, or a site of two decimals", gb(3.25), 5, gb(3.25)},
		{"the tenth alone", gb(3.2), 193, gb(3.2)},
		{"the tenth alone, no seeders", gb(3.2), 0, gb(3.2)},
		{"in bytes", 6555582217, 16, 6555582217},
		// LagoTorrents, in the saved searches: two decimals really written.
		{"1.82 and 20 seeders", gb(1.82), 20, gb(1.82)},
		{"4.63 and 300 seeders", gb(4.63), 300, gb(4.63)},
		{"under 1 GiB", gb(700.527 / 1024), 27, gb(700.527 / 1024)},
		{"unknown", 0, 193, 0},
	} {
		if got := withoutSeeders(tt.size, tt.seeders); got != tt.want {
			t.Errorf("%s: withoutSeeders(%d, %d) = %d, want %d", tt.name, tt.size, tt.seeders, got, tt.want)
		}
	}
}

// The answer of Prowlarr goes through it.
func TestProwlarrSizeWithoutTheSeeders(t *testing.T) {
	f := &fakeProwlarr{t: t, feeds: map[string]string{"1": "search_glued.xml"}}
	rs, _, err := newClient(t, f, 1).Search(context.Background(), Query{Text: "film"})
	if err != nil || len(rs) != 2 {
		t.Fatalf("releases %+v, %v", rs, err)
	}
	want := map[string]int64{"Film.Uno.2001.iTA.1080p.WEB-DL-GRP": gb(3.2), "Film.Due.2002.iTA.1080p.WEB-DL-GRP": gb(3.2193)}
	for _, r := range rs {
		if r.Size != want[r.Title] {
			t.Errorf("%s (%d seeders): size %d, want %d", r.Title, r.Seeders, r.Size, want[r.Title])
		}
	}
}
