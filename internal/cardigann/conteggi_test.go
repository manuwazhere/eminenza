package cardigann

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
)

// The grabs are read as ParseUtil.CoerceInt of Prowlarr (int.Parse of
// NormalizeNumber(s, true)): the digits, the points and the commas, a value
// with no digit is 0; with a comma and a point the decimals must be zeros;
// over an int32 it fails.
func TestGrabsAsProwlarr(t *testing.T) {
	for in, want := range map[string]int{
		"1,204": 1204, "12 seeders": 12, "0": 0, "1 234": 1234, "1.234": 1234, "1,234.00": 1234,
		"---": 0, "-": 0, "": 0, "n/a": 0, "1 volta": 1, "-5": 5, "12 (3)": 123, "2147483647": 2147483647,
	} {
		if got, err := prowlarrInt(in); err != nil || got != want {
			t.Errorf("prowlarrInt(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"1,234.5", "1.2.3,4", "2147483648", "99999999999", ",5", "١٢"} {
		if n, err := prowlarrInt(in); err == nil {
			t.Errorf("prowlarrInt(%q) = %d: want an error", in, n)
		}
	}
}

// The rows whose grabs are "---", "n/a", empty or "1 volta" are kept, as
// Prowlarr keeps them (message 480: 24 rows of 25 of Il Corallo Blu were
// dropped on grabs), and since message 483 so are the seeders and the
// leechers ("n/d" seeders: 0, as Prowlarr reads them). A count that still
// fails (grabs over an int32, a cell that is not there) is not known and the
// row stays (message 518), and the trace says the shape of the value: digits
// as 9, letters as a.
func TestCountsThatAreNotNumbersKeepTheRow(t *testing.T) {
	srv, _ := fakeSite(t, map[string]string{"/cerca/": "conteggi.html"})
	e, err := New(loadDef(t, "conteggi.yml"), Options{BaseURL: srv.URL, Now: func() time.Time { return testNow }})
	if err != nil {
		t.Fatal(err)
	}
	tr := &Trace{}
	rs, err := e.Search(WithTrace(context.Background(), tr), Query{Keywords: "film"})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := titles(rs), []string{"Film Uno 2024 1080p iTA", "Film Due 2023 720p ITA", "Film Tre 2022 2160p iTA", "Film Quattro 2021 1080p iTA", "Film Cinque 2020 1080p iTA", "Film Sei 2019 1080p iTA", "Film Sette 2018 1080p iTA"}; !slices.Equal(got, want) {
		t.Fatalf("titles = %q, want %q", got, want)
	}
	if r := rs[4]; r.Grabs != nil || r.NoSeeders {
		t.Errorf("%s: grabs %v, seeders unknown %v; want only the grabs unknown", r.Title, r.Grabs, r.NoSeeders)
	}
	if r := rs[6]; r.Seeders != 0 || !r.NoSeeders {
		t.Errorf("%s: %d seeders, unknown %v; want unknown", r.Title, r.Seeders, r.NoSeeders)
	}
	whole := []indexer.Release{rs[0], rs[1], rs[2], rs[3], rs[5]}
	for i, w := range []struct{ grabs, seeders, leechers int }{{0, 12, 3}, {0, 1204, 0}, {0, 5, 0}, {1, 7, 1234}, {4, 0, 1}} {
		r := whole[i]
		if r.Grabs == nil || *r.Grabs != w.grabs || r.Seeders != w.seeders || r.Leechers == nil || *r.Leechers != w.leechers {
			t.Errorf("%s: grabs %v seeders %d leechers %v, want %+v", r.Title, r.Grabs, r.Seeders, r.Leechers, w)
		}
	}
	if got, want := tr.String(), `; rows 7 kept 7 unread grabs=1 leechers=1 seeders=1 shapes grabs="99999999999" leechers=(no value) seeders=(no value)`; !strings.HasSuffix(got, want) {
		t.Errorf("trace %q, want the suffix %q", got, want)
	}
}

// The seeders and the leechers are read as Prowlarr reads them (message 483):
// CoerceInt, and 5 000 000 or more is 0 (Prowlarr #6558).
func TestPeerCountAsProwlarr(t *testing.T) {
	for in, want := range map[string]int{
		"12": 12, "1,204": 1204, "1.204": 1204, "5 seed": 5, "-": 0, "---": 0, "": 0, "n/d": 0,
		"4999999": 4999999, "5000000": 0, "5.000.000": 0, "2147483647": 0,
	} {
		if got, err := peerCount(in); err != nil || got != want {
			t.Errorf("peerCount(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"2147483648", "1,234.5"} {
		if n, err := peerCount(in); err == nil {
			t.Errorf("peerCount(%q) = %d: want an error", in, n)
		}
	}
}

// The shape of a value keeps no letter and no digit, and at most 24
// characters.
func TestShapeOfAValue(t *testing.T) {
	for in, want := range map[string]string{
		"---": `"---"`, "1 volta": `"9 aaaaa"`, "": `""`, "N/D": `"a/a"`, "è 3°": `"a 9°"`,
		"Passkey: 0a1b2c3d4e5f6a7b8c9d0e1f": `"aaaaaaa: 9a9a9a9a9a9a9a9…"`, `a"b`: `"a\"a"`,
	} {
		if got := Shape(in); got != want {
			t.Errorf("Shape(%q) = %s, want %s", in, got, want)
		}
	}
}
